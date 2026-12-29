package ingestion

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ingestion/entity"
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/normalize"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

// Storage é o que o pipeline usa do armazenamento de originais (internal/platform/storage).
type Storage interface {
	Put(ctx context.Context, r io.Reader) (key string, sha256Hex string, size int64, err error)
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	Verify(ctx context.Context, key string) error
	Delete(ctx context.Context, key string) error
}

// Queue é o que o pipeline usa da fila durável (internal/platform/jobs).
type Queue interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID,
		payload any, idempotencyKey string) (uuid.UUID, error)
	Notify(ctx context.Context, queue string)
}

// Settings lê as configurações da instância (ops.Settings).
type Settings interface {
	Decimal(ctx context.Context, key string) (decimal.Decimal, error)
	Int(ctx context.Context, key string) (int, error)
}

// Service implementa o pipeline de ingestão.
type Service struct {
	repo     *Repository
	storage  Storage
	queue    Queue
	parser   parsed.Parser
	settings Settings
	sealer   entity.Sealer
	logger   *slog.Logger
	mailer   Mailer

	// commitHook existe para os testes forçarem falha no meio da promoção.
	commitHook func(batch int) error
}

// NewService monta o pipeline. parser é o despachante de leitores (parsers.New); settings pode
// ser nil, caso em que valem os padrões do catálogo de configurações.
func NewService(repo *Repository, store Storage, queue Queue, parser parsed.Parser, settings Settings) *Service {
	return &Service{repo: repo, storage: store, queue: queue, parser: parser, settings: settings, logger: slog.Default()}
}

func (s *Service) UseSealer(sealer entity.Sealer) *Service {
	s.sealer = sealer
	return s
}

// UploadFile é um arquivo recebido no upload.
type UploadFile struct {
	Name     string
	MimeType string
	Size     int64
	Open     func() (io.ReadCloser, error)
}

// UploadInput é a requisição de upload já decodificada.
type UploadInput struct {
	CompanyID          uuid.UUID
	FinancialAccountID *uuid.UUID
	Target             model.Target
	IdempotencyKey     string
	Files              []UploadFile
}

func hashText(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func cleanFileName(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if runes := []rune(name); len(runes) > 255 {
		name = string(runes[len(runes)-255:])
	}
	if name == "" || name == "." || name == "/" {
		return "arquivo"
	}
	return name
}

// keyLock serializa, por objeto do armazenamento, quem cria referência a ele e quem o remove.
const keyLock = `SELECT pg_advisory_xact_lock(hashtextextended('hermes.storage:' || $1, 0))`

// resolveDestination confere empresa e conta no escopo e devolve o cliente dono.
func resolveDestination(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, accountID *uuid.UUID) (uuid.UUID, error) {
	var clientID uuid.UUID
	err := tx.QueryRow(ctx,
		`SELECT client_id FROM companies WHERE id = $1 AND deleted_at IS NULL`, companyID).Scan(&clientID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	if err != nil {
		return uuid.Nil, err
	}
	if accountID != nil {
		var accountClient, accountCompany uuid.UUID
		err := tx.QueryRow(ctx,
			`SELECT client_id, company_id FROM financial_accounts WHERE id = $1 AND deleted_at IS NULL`, *accountID).
			Scan(&accountClient, &accountCompany)
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, ErrNotFound
		}
		if err != nil {
			return uuid.Nil, err
		}
		if accountClient != clientID || accountCompany != companyID {
			return uuid.Nil, invalid("A conta financeira não pertence à empresa informada", "financial_account_id", "invalid_value")
		}
	}
	return clientID, nil
}

// Upload grava cada arquivo no armazenamento, cria a ingestão e enfileira a leitura.
// Cada arquivo tem resultado próprio: um arquivo recusado ou repetido não derruba os demais.
func (s *Service) Upload(ctx context.Context, scope db.Scope, audit ops.Entry, in UploadInput) ([]UploadResult, error) {
	if !validTarget(in.Target) {
		return nil, invalid("Destino de importação inválido: use bank_statement, transactions, clients, companies "+
			"ou financial_accounts", "target", "invalid_value")
	}
	if in.Target == model.TargetBankStatement && in.FinancialAccountID == nil {
		return nil, invalid("Extrato bancário exige a conta financeira de destino", "financial_account_id", "required")
	}
	if descriptor := descriptorFor(in.Target); descriptor != nil && descriptor.RequiresUnrestrictedScope() && !scope.All {
		return nil, ErrForbiddenScope
	}
	if len(in.Files) == 0 {
		return nil, invalid("Envie ao menos um arquivo no campo files", "files", "required")
	}
	if len(in.Files) > MaxUploadFiles {
		return nil, invalid(fmt.Sprintf("Envie no máximo %d arquivos por vez", MaxUploadFiles), "files", "too_many")
	}
	var clientID uuid.UUID
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		clientID, err = resolveDestination(ctx, tx, in.CompanyID, in.FinancialAccountID)
		return err
	})
	if err != nil {
		return nil, err
	}

	out := make([]UploadResult, 0, len(in.Files))
	accepted := false
	for index, file := range in.Files {
		request := ""
		if in.IdempotencyKey != "" {
			request = hashText(fmt.Sprintf("%s\n%d", in.IdempotencyKey, index))
		}
		result, err := s.uploadOne(ctx, scope, audit, in, clientID, file, request)
		if err != nil {
			return nil, err
		}
		accepted = accepted || result.Outcome == OutcomeAccepted
		out = append(out, result)
	}
	if accepted {
		s.queue.Notify(ctx, QueueName)
	}
	return out, nil
}

var errFileVanished = errors.New("objeto removido do armazenamento durante o upload")

func (s *Service) uploadOne(ctx context.Context, scope db.Scope, audit ops.Entry, in UploadInput,
	clientID uuid.UUID, file UploadFile, request string) (UploadResult, error) {
	name := cleanFileName(file.Name)
	reject := func(code, reason string) (UploadResult, error) {
		return UploadResult{FileName: name, Outcome: OutcomeRejected, Reason: &reason, Code: code}, nil
	}
	if file.Size == 0 {
		return reject("empty", "O arquivo está vazio.")
	}

	for try := 0; ; try++ {
		// O original vai para o armazenamento antes de qualquer leitura (BR-011).
		source, err := file.Open()
		if err != nil {
			return reject("storage_error", "O arquivo enviado não pôde ser lido. Envie novamente.")
		}
		key, sum, size, err := s.storage.Put(ctx, source)
		_ = source.Close()
		switch {
		case errors.Is(err, storage.ErrTooLarge):
			return reject("too_large", "O arquivo excede o tamanho máximo permitido para importação.")
		case err != nil:
			if ctx.Err() != nil {
				return UploadResult{}, ctx.Err()
			}
			s.logger.Error("gravação do original falhou", slog.String("erro", err.Error()))
			return reject("storage_error", "Não foi possível gravar o arquivo no armazenamento. Tente novamente.")
		}
		data, err := s.readFile(ctx, key)
		if errors.Is(err, storage.ErrNotFound) && try < 2 {
			// Um descarte concorrente do mesmo conteúdo removeu o objeto entre o Put e a leitura: grava de novo.
			continue
		}
		if err != nil {
			return UploadResult{}, err
		}
		if size == 0 || len(data) == 0 {
			s.releaseFile(ctx, key)
			return reject("empty", "O arquivo está vazio.")
		}
		format := parsers.Detect(name, data)
		if format == parsed.FormatUnknown {
			s.releaseFile(ctx, key)
			return reject("unsupported_format", "Formato não reconhecido. Envie OFX, CSV, XLSX, XLS ou PDF.")
		}
		if format == parsed.FormatOFX && in.Target != model.TargetBankStatement {
			s.releaseFile(ctx, key)
			return reject("invalid_target", "Arquivo OFX é um extrato bancário: importe com o destino \"extrato bancário\" e a conta de destino.")
		}
		data = nil

		result := UploadResult{FileName: name}
		err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, keyLock, key); err != nil {
				return err
			}
			// Com a trava, um descarte concorrente do mesmo conteúdo já terminou: confere se o objeto ficou.
			probe, err := s.storage.Open(ctx, key)
			if errors.Is(err, storage.ErrNotFound) {
				return errFileVanished
			}
			if err != nil {
				return err
			}
			_ = probe.Close()

			var existingID uuid.UUID
			err = tx.QueryRow(ctx,
				`SELECT id FROM ingestions
				 WHERE client_id = $1 AND checksum_sha256 = $2 AND reprocessed_from_id IS NULL
				   AND status NOT IN ('discarded', 'failed', 'rejected')`, clientID, sum).Scan(&existingID)
			if err == nil {
				existing, err := getRecord(ctx, tx, existingID, false)
				if err != nil {
					return err
				}
				if request != "" && existing.meta.UploadRequest == request {
					result.Outcome, result.Ingestion = OutcomeAccepted, &existing.Ingestion
				} else {
					result.Outcome, result.DuplicateOf = OutcomeDuplicateFile, &existing.Ingestion
				}
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}

			id := uuid.New()
			meta := map[string]any{}
			if request != "" {
				meta["upload_request"] = request
			}
			metaJSON, _ := json.Marshal(meta)
			// O Content-Type vem do cliente: bytes fora de UTF-8 ou nulos não chegam ao banco.
			mime := strings.TrimSpace(file.MimeType)
			if mime == "" || len(mime) > 200 || !utf8.ValidString(mime) || strings.ContainsRune(mime, 0) {
				mime = "application/octet-stream"
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO ingestions (id, client_id, company_id, financial_account_id, target, uploaded_by,
					file_name, file_size, mime_type, storage_key, checksum_sha256, detected_format, status, parse_meta)
				 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 'uploaded', $13::jsonb)`,
				id, clientID, in.CompanyID, in.FinancialAccountID, string(in.Target), scope.UserID,
				name, size, mime, key, sum, string(format), string(metaJSON)); err != nil {
				return err
			}
			if err := s.enqueue(ctx, tx, TaskParse, clientID, jobPayload{IngestionID: id, Attempt: 1},
				fmt.Sprintf("%s:%s:1", TaskParse, id)); err != nil {
				return err
			}
			entry := audit
			entry.ClientID = &clientID
			entry.Action = "ingestion.uploaded"
			entry.EntityType = "ingestion"
			entry.EntityID = id.String()
			entry.After = map[string]any{
				"file_name": name, "file_size": size, "checksum_sha256": sum, "detected_format": string(format),
				"target": string(in.Target), "company_id": in.CompanyID, "financial_account_id": in.FinancialAccountID,
			}
			if err := ops.LogTx(ctx, tx, entry); err != nil {
				return err
			}
			created, err := getRecord(ctx, tx, id, false)
			if err != nil {
				return err
			}
			result.Outcome, result.Ingestion = OutcomeAccepted, &created.Ingestion
			return nil
		})
		if (errors.Is(err, errFileVanished) || isUniqueViolation(err)) && try < 2 {
			continue
		}
		if err != nil {
			return UploadResult{}, err
		}
		return result, nil
	}
}

func (s *Service) enqueue(ctx context.Context, tx pgx.Tx, taskType string, clientID uuid.UUID, payload jobPayload, key string) error {
	_, err := s.queue.EnqueueTx(ctx, tx, QueueName, taskType, &clientID, payload, key)
	if errors.Is(err, jobs.ErrIdempotencyConflict) {
		return nil
	}
	return err
}

// readFile lê o original conferindo antes o conteúdo contra o hash da chave.
func (s *Service) readFile(ctx context.Context, key string) ([]byte, error) {
	if err := s.storage.Verify(ctx, key); err != nil {
		return nil, err
	}
	file, err := s.storage.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

// releaseFile remove o objeto do armazenamento se nenhuma ingestão ativa nem relatório aponta para
// ele. O armazenamento é endereçado por conteúdo e compartilhado entre clientes, por isso a
// conferência roda sem restrição de carteira e sob a mesma trava que o upload usa.
func (s *Service) releaseFile(ctx context.Context, key string) {
	ctx = context.WithoutCancel(ctx)
	err := s.repo.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, keyLock, key); err != nil {
			return err
		}
		var inUse bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM ingestions WHERE storage_key = $1 AND status <> 'discarded')
			     OR EXISTS (SELECT 1 FROM reports WHERE storage_key = $1)`, key).Scan(&inUse); err != nil {
			return err
		}
		if inUse {
			return nil
		}
		if err := s.storage.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		return nil
	})
	if err != nil {
		s.logger.Warn("original descartado não foi removido do armazenamento", slog.String("erro", err.Error()))
	}
}

// Get devolve a ingestão.
func (s *Service) Get(ctx context.Context, scope db.Scope, id uuid.UUID) (*Ingestion, error) {
	rec, err := s.repo.get(ctx, scope, id)
	if err != nil {
		return nil, err
	}
	return &rec.Ingestion, nil
}

// List devolve as ingestões do escopo.
func (s *Service) List(ctx context.Context, scope db.Scope, f ListFilter) ([]Ingestion, *httpx.Page, error) {
	return s.repo.List(ctx, scope, f)
}

// Staging devolve as linhas em staging.
func (s *Service) Staging(ctx context.Context, scope db.Scope, id uuid.UUID, status string, limit int,
	cursor string) ([]StagingRecord, *httpx.Page, *StagingSummary, error) {
	return s.repo.Staging(ctx, scope, id, status, limit, cursor)
}

// loadParsed devolve o conteúdo lido do arquivo.
//
// CSV, OFX, XLSX e XLS são relidos do armazenamento a cada uso: a leitura é determinística e
// barata diante do custo de guardar uma segunda cópia do arquivo no banco. PDF é diferente: a
// leitura pode envolver OCR (minutos, e dependente do motor instalado), então as tabelas
// reconstruídas ficam em parse_meta.parsed e é delas que a prévia e a validação partem.
func (s *Service) loadParsed(ctx context.Context, scope db.Scope, rec *record) (*parsed.File, error) {
	if rec.DetectedFormat == string(parsed.FormatPDF) {
		var cached *string
		err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT (parse_meta->'parsed')::text FROM ingestions WHERE id = $1`, rec.ID).Scan(&cached)
		})
		if err != nil {
			return nil, err
		}
		if cached != nil && *cached != "null" {
			var file parsed.File
			if err := json.Unmarshal([]byte(*cached), &file); err != nil {
				return nil, fmt.Errorf("leitura guardada do PDF ilegível: %w", err)
			}
			return &file, nil
		}
	}
	data, err := s.readFile(ctx, rec.storageKey)
	if err != nil {
		return nil, err
	}
	return s.parser.Parse(ctx, parsed.Input{Name: rec.FileName, Data: data})
}

func (s *Service) previewRows(ctx context.Context) int {
	if s.settings != nil {
		if n, err := s.settings.Int(ctx, ops.KeyIngestionPreviewRows); err == nil && n > 0 {
			return n
		}
	}
	return 50
}

func tableWidth(table parsed.Table) int {
	width := 0
	for _, row := range table.Rows {
		if len(row) > width {
			width = len(row)
		}
	}
	return width
}

func sourceRow(table parsed.Table, index int) int {
	if index < len(table.SourceRows) {
		return table.SourceRows[index]
	}
	return index + 1
}

func isTabular(format string) bool {
	return format != string(parsed.FormatOFX)
}

// Preview devolve a prévia do arquivo lido.
func (s *Service) Preview(ctx context.Context, scope db.Scope, id uuid.UUID) (*Preview, error) {
	rec, err := s.repo.get(ctx, scope, id)
	if err != nil {
		return nil, err
	}
	switch rec.Status {
	case StatusUploaded, StatusParsing:
		return nil, stateError("O arquivo ainda está sendo lido; a prévia fica disponível ao fim da leitura")
	case StatusFailed:
		return nil, stateError("A leitura do arquivo falhou; não há prévia")
	case StatusDiscarded:
		return nil, stateError("A importação foi descartada")
	}
	descriptor := descriptorFor(rec.Target)
	out := &Preview{
		Ingestion:   rec.Ingestion,
		Tables:      []PreviewTable{},
		Statements:  []StatementInfo{},
		Suggestion:  rec.meta.Suggestion,
		Mapping:     rec.mapping,
		Fields:      normalize.Fields(rec.Target),
		AmountModes: []Option{},
	}
	if descriptor != nil {
		out.Fields = descriptor.Fields()
	}
	if !isTabular(rec.DetectedFormat) {
		// OFX não tem mapeamento: os campos já são estruturados.
		out.Fields = []normalize.FieldInfo{}
		out.Suggestion = nil
		if rec.meta.Statements != nil {
			out.Statements = rec.meta.Statements
		}
		return out, nil
	}
	if descriptor == nil {
		for _, mode := range normalize.AmountModes(rec.Target) {
			out.AmountModes = append(out.AmountModes, Option{Key: string(mode.Key), Label: mode.Label})
		}
	}
	file, err := s.loadParsed(ctx, scope, rec)
	if err != nil {
		reason, _ := failureReason(err)
		return nil, stateError("O arquivo não pôde ser relido para a prévia: " + reason)
	}
	limit := s.previewRows(ctx)
	for index, table := range file.Tables {
		width := tableWidth(table)
		view := PreviewTable{
			Index: index, Name: table.Name, Page: table.Page, HeaderRow: table.HeaderRow,
			ColumnCount: width, TotalRows: len(table.Rows), Headers: []string{}, Rows: []PreviewRow{},
		}
		if table.HeaderRow >= 0 && table.HeaderRow < len(table.Rows) {
			view.Headers = padCells(table.Rows[table.HeaderRow], width)
		}
		for i := 0; i < len(table.Rows) && i < limit; i++ {
			view.Rows = append(view.Rows, PreviewRow{Index: i, RowNumber: sourceRow(table, i), Cells: padCells(table.Rows[i], width)})
		}
		out.Tables = append(out.Tables, view)
	}
	return out, nil
}

func padCells(cells []string, width int) []string {
	out := make([]string, width)
	copy(out, cells)
	return out
}

// prepareMapping aplica os padrões dependentes do formato e confere o mapeamento contra a tabela.
func prepareMapping(m model.Mapping, file *parsed.File, target model.Target) (model.Mapping, []model.Issue) {
	if m.Table < 0 || m.Table >= len(file.Tables) {
		return m, []model.Issue{{Field: "table", Code: normalize.CodeInvalidMapping, Severity: model.SeverityError,
			Message: fmt.Sprintf("A tabela %d não existe no arquivo, que tem %d tabela(s).", m.Table, len(file.Tables))}}
	}
	if m.Columns == nil {
		m.Columns = map[model.Field]int{}
	}
	// Célula numérica de planilha chega com ponto decimal e sem milhar: a detecção automática
	// poderia ler "1.234" como mil duzentos e trinta e quatro.
	if m.DecimalStyle == "" && (file.Format == parsed.FormatXLSX || file.Format == parsed.FormatXLS) {
		m.DecimalStyle = "us"
	}
	found := normalize.CheckMapping(m, file.Tables[m.Table], target)
	if descriptor := descriptorFor(target); descriptor != nil {
		found = descriptor.CheckMapping(m, file.Tables[m.Table])
	}
	var errs []model.Issue
	for _, issue := range found {
		if issue.Severity == model.SeverityError {
			errs = append(errs, issue)
		}
	}
	return m, errs
}

func editable(rec *record) error {
	switch rec.Status {
	case StatusAwaitingMapping, StatusStaged:
		return nil
	case StatusImported:
		return stateError("A importação já foi promovida e não pode mais ser alterada")
	case StatusDiscarded:
		return stateError("A importação foi descartada")
	case StatusUploaded, StatusParsing, StatusValidating:
		return stateError("A importação está em processamento; aguarde o fim da etapa atual")
	}
	return stateError("A importação está em " + rec.Status + ": reprocesse o arquivo antes de continuar")
}

// SaveMapping grava o mapeamento de colunas. Em staged, o staging anterior é descartado e a
// ingestão volta a aguardar validação.
func (s *Service) SaveMapping(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, m model.Mapping) (*Ingestion, error) {
	rec, err := s.repo.get(ctx, scope, id)
	if err != nil {
		return nil, err
	}
	if err := editable(rec); err != nil {
		return nil, err
	}
	if !isTabular(rec.DetectedFormat) {
		return nil, stateError("Arquivo OFX não usa mapeamento de colunas")
	}
	file, err := s.loadParsed(ctx, scope, rec)
	if err != nil {
		reason, _ := failureReason(err)
		return nil, stateError("O arquivo não pôde ser relido: " + reason)
	}
	m, issues := prepareMapping(m, file, rec.Target)
	if len(issues) > 0 {
		return nil, &ValidationError{Code: "validation_failed", Detail: "O mapeamento de colunas tem problemas", Issues: issues}
	}
	body, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var out *record
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getRecord(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if err := editable(current); err != nil {
			return err
		}
		if current.Attempt != rec.Attempt {
			return stateError("A importação foi reprocessada durante a gravação; tente novamente")
		}
		if err := deleteUnpromotedStaging(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE ingestions SET column_mapping = $2::jsonb, status = 'awaiting_mapping', row_count = 0,
				valid_count = 0, warning_count = 0, error_count = 0, duplicate_count = 0, failure_reason = NULL
			 WHERE id = $1`, id, string(body)); err != nil {
			return err
		}
		entry := audit
		entry.ClientID = &current.ClientID
		entry.Action = "ingestion.mapping_saved"
		entry.EntityType = "ingestion"
		entry.EntityID = id.String()
		entry.Before = map[string]any{"mapping": current.mapping, "status": current.Status}
		entry.After = map[string]any{"mapping": m, "status": StatusAwaitingMapping}
		if err := ops.LogTx(ctx, tx, entry); err != nil {
			return err
		}
		out, err = getRecord(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out.Ingestion, nil
}

// RequestValidation enfileira a validação (ingestion.validate) e deixa a ingestão em validating.
func (s *Service) RequestValidation(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID) (*Ingestion, error) {
	rec, err := s.repo.get(ctx, scope, id)
	if err != nil {
		return nil, err
	}
	if err := editable(rec); err != nil {
		return nil, err
	}
	if isTabular(rec.DetectedFormat) {
		if rec.mapping == nil {
			return nil, stateError("O mapeamento de colunas ainda não foi salvo")
		}
		file, err := s.loadParsed(ctx, scope, rec)
		if err != nil {
			reason, _ := failureReason(err)
			return nil, stateError("O arquivo não pôde ser relido: " + reason)
		}
		if _, issues := prepareMapping(*rec.mapping, file, rec.Target); len(issues) > 0 {
			return nil, stateError("O mapeamento de colunas está incompleto: " + issues[0].Message)
		}
	}
	var out *record
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getRecord(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if err := editable(current); err != nil {
			return err
		}
		if current.Attempt != rec.Attempt || (isTabular(current.DetectedFormat) && current.mapping == nil) {
			return stateError("A importação mudou durante o pedido; tente novamente")
		}
		if err := s.startValidation(ctx, tx, current); err != nil {
			return err
		}
		entry := audit
		entry.ClientID = &current.ClientID
		entry.Action = "ingestion.validation_requested"
		entry.EntityType = "ingestion"
		entry.EntityID = id.String()
		entry.Before = map[string]any{"status": current.Status}
		entry.After = map[string]any{"status": StatusValidating, "attempt": current.Attempt}
		if err := ops.LogTx(ctx, tx, entry); err != nil {
			return err
		}
		out, err = getRecord(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.queue.Notify(ctx, QueueName)
	return &out.Ingestion, nil
}

// startValidation põe a ingestão (já travada) em validating e enfileira a tarefa.
func (s *Service) startValidation(ctx context.Context, tx pgx.Tx, rec *record) error {
	run := rec.meta.ValidationRun + 1
	if _, err := tx.Exec(ctx,
		`UPDATE ingestions SET status = 'validating', failure_reason = NULL,
			parse_meta = parse_meta || jsonb_build_object('validation_run', $2::int)
		 WHERE id = $1`, rec.ID, run); err != nil {
		return err
	}
	return s.enqueue(ctx, tx, TaskValidate, rec.ClientID,
		jobPayload{IngestionID: rec.ID, Attempt: rec.Attempt, Run: run},
		fmt.Sprintf("%s:%s:%d:%d", TaskValidate, rec.ID, rec.Attempt, run))
}

// Reprocess relê o arquivo. Ingestão ainda não importada é refeita no lugar (attempt+1) e volta a
// aguardar a confirmação do mapeamento, que é preservado. Ingestão já importada dá origem a uma
// nova, ligada por reprocessed_from_id e com o mesmo mapeamento: a identidade das linhas garante
// que o que já foi promovido apareça como duplicata.
func (s *Service) Reprocess(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID) (*Ingestion, error) {
	var out *record
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := getRecord(ctx, tx, id, true)
		if err != nil {
			return err
		}
		entry := audit
		entry.ClientID = &rec.ClientID
		entry.Action = "ingestion.reprocessed"
		entry.EntityType = "ingestion"

		switch rec.Status {
		case StatusImported:
			newID := uuid.New()
			if _, err := tx.Exec(ctx,
				`INSERT INTO ingestions (id, client_id, company_id, financial_account_id, target, uploaded_by,
					file_name, file_size, mime_type, storage_key, checksum_sha256, detected_format, status,
					column_mapping, reprocessed_from_id)
				 SELECT $2, client_id, company_id, financial_account_id, target, $3, file_name, file_size,
					mime_type, storage_key, checksum_sha256, detected_format, 'uploaded', column_mapping, id
				 FROM ingestions WHERE id = $1`, id, newID, scope.UserID); err != nil {
				return err
			}
			if err := s.enqueue(ctx, tx, TaskParse, rec.ClientID, jobPayload{IngestionID: newID, Attempt: 1},
				fmt.Sprintf("%s:%s:1", TaskParse, newID)); err != nil {
				return err
			}
			entry.EntityID = newID.String()
			entry.After = map[string]any{"reprocessed_from_id": id, "file_name": rec.FileName, "checksum_sha256": rec.ChecksumSHA256}
			if err := ops.LogTx(ctx, tx, entry); err != nil {
				return err
			}
			out, err = getRecord(ctx, tx, newID, false)
			return err
		case StatusAwaitingMapping, StatusStaged, StatusRejected, StatusFailed:
			if err := deleteUnpromotedStaging(ctx, tx, id); err != nil {
				return err
			}
			attempt := rec.Attempt + 1
			if _, err := tx.Exec(ctx,
				`UPDATE ingestions SET status = 'uploaded', attempt = $2, failure_reason = NULL, row_count = 0,
					valid_count = 0, warning_count = 0, error_count = 0, duplicate_count = 0,
					ocr_applied = false, ocr_confidence = NULL, ocr_confirmed_by = NULL, ocr_confirmed_at = NULL,
					parse_meta = parse_meta - 'parsed'
				 WHERE id = $1`, id, attempt); err != nil {
				return err
			}
			if err := s.enqueue(ctx, tx, TaskParse, rec.ClientID, jobPayload{IngestionID: id, Attempt: attempt},
				fmt.Sprintf("%s:%s:%d", TaskParse, id, attempt)); err != nil {
				return err
			}
			entry.EntityID = id.String()
			entry.Before = map[string]any{"status": rec.Status, "attempt": rec.Attempt}
			entry.After = map[string]any{"status": StatusUploaded, "attempt": attempt}
			if err := ops.LogTx(ctx, tx, entry); err != nil {
				return err
			}
			out, err = getRecord(ctx, tx, id, false)
			return err
		case StatusDiscarded:
			return stateError("A importação foi descartada; envie o arquivo novamente")
		}
		return stateError("A importação está em processamento; aguarde o fim da etapa atual")
	})
	if isUniqueViolation(err) {
		return nil, stateError("O mesmo arquivo já está em outra importação ativa deste cliente")
	}
	if err != nil {
		return nil, err
	}
	s.queue.Notify(ctx, QueueName)
	return &out.Ingestion, nil
}

// Discard descarta a ingestão ainda não importada e o staging dela. Dado promovido nunca é afetado.
func (s *Service) Discard(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID) error {
	var key string
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := getRecord(ctx, tx, id, true)
		if err != nil {
			return err
		}
		switch rec.Status {
		case StatusImported:
			return stateError("A importação já foi promovida e não pode ser descartada")
		case StatusDiscarded:
			return nil
		}
		if err := deleteUnpromotedStaging(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE ingestions SET status = 'discarded', discarded_at = now(), parse_meta = parse_meta - 'parsed'
			 WHERE id = $1`, id); err != nil {
			return err
		}
		entry := audit
		entry.ClientID = &rec.ClientID
		entry.Action = "ingestion.discarded"
		entry.EntityType = "ingestion"
		entry.EntityID = id.String()
		entry.Before = map[string]any{"status": rec.Status, "file_name": rec.FileName, "checksum_sha256": rec.ChecksumSHA256}
		entry.After = map[string]any{"status": StatusDiscarded}
		if err := ops.LogTx(ctx, tx, entry); err != nil {
			return err
		}
		key = rec.storageKey
		return nil
	})
	if err != nil {
		return err
	}
	if key != "" {
		s.releaseFile(ctx, key)
	}
	return nil
}

type Mailer interface {
	EnqueueToUserTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, req notify.Request) error
}

func (s *Service) UseMailer(m Mailer) *Service {
	s.mailer = m
	return s
}
