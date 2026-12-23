package reports

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

type Service struct {
	repo    *Repository
	storage Storage
	queue   Queue
	now     func() time.Time
}

func NewService(repo *Repository, storage Storage, queue Queue) *Service {
	return &Service{repo: repo, storage: storage, queue: queue, now: time.Now}
}

// RequestInfo carrega o contexto da requisição para a trilha de auditoria.
type RequestInfo struct {
	RequestID string
	IP        string
	UserAgent string
}

// validationError devolve erros de campo de dentro de uma transação, forçando o rollback.
type validationError struct{ fields []httpx.FieldError }

func (e *validationError) Error() string { return "validação do pedido de exportação falhou" }

// Create valida o pedido, grava o relatório como enfileirado com o instantâneo do escopo de quem pede
// e enfileira a geração na mesma transação. Erros de campo voltam em fields, com report nulo.
func (s *Service) Create(ctx context.Context, scope db.Scope, req CreateRequest, info RequestInfo) (*Report, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("pedido de exportação sem usuário identificado")
	}
	var fields []httpx.FieldError
	if !contains(Types, req.Type) {
		fields = append(fields, httpx.FieldError{Field: "type", Code: "invalid_value"})
	}
	if !contains(Formats, req.Format) {
		fields = append(fields, httpx.FieldError{Field: "format", Code: "invalid_value"})
	}
	notes := strings.TrimSpace(req.Notes)
	if len([]rune(notes)) > maxNotesLength {
		fields = append(fields, httpx.FieldError{Field: "notes", Code: "too_long"})
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}
	filter, fields := parseFilters(req.Type, req.Filters)
	if len(fields) > 0 {
		return nil, fields, nil
	}
	ds, err := buildDataset(req.Type, filter)
	if err != nil {
		return nil, nil, err
	}

	var report *Report
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		resolved, fieldErrs, err := resolveTargets(ctx, tx, filter)
		if err != nil {
			return err
		}
		if len(fieldErrs) > 0 {
			return &validationError{fields: fieldErrs}
		}
		start, end := filter.period()
		entry := newReport{
			Type: req.Type, Format: req.Format, Targets: resolved, Filters: filter.Canonical(),
			Sources: ds.Sources, Methodology: ds.Methodology, Limitations: ds.Limitations,
			PeriodStart: start, PeriodEnd: end, Scope: scope,
		}
		if notes != "" {
			entry.Notes = &notes
		}
		id, err := insertReport(ctx, tx, entry)
		if err != nil {
			return err
		}
		if err := writeLog(ctx, tx, logEntry{
			ClientID: resolved.ClientID, ActorID: scope.UserID, ActorType: "user", Action: "reports.requested",
			ReportID: id, RequestID: info.RequestID, IP: info.IP, UserAgent: info.UserAgent,
			After: map[string]any{"report_type": req.Type, "format": req.Format, "filters": entry.Filters},
		}); err != nil {
			return err
		}
		if _, err := s.queue.EnqueueTx(ctx, tx, QueueName, TaskType, resolved.ClientID,
			map[string]string{"report_id": id.String()}, TaskType+":"+id.String()); err != nil {
			return fmt.Errorf("enfileiramento da geração falhou: %w", err)
		}
		report, err = getTx(ctx, tx, id, false)
		return err
	})
	var invalid *validationError
	if errors.As(err, &invalid) {
		return nil, invalid.fields, nil
	}
	if err != nil {
		return nil, nil, err
	}
	s.queue.Notify(ctx, QueueName)
	return report, nil, nil
}

func (s *Service) Get(ctx context.Context, scope db.Scope, id uuid.UUID) (*Report, error) {
	return s.repo.Get(ctx, scope, id)
}

func (s *Service) List(ctx context.Context, scope db.Scope, f ListFilter) ([]Report, *httpx.Page, error) {
	return s.repo.List(ctx, scope, f)
}

// JobHandler adapta Generate ao job reports.generate. O payload é {"report_id": "<uuid>"}.
func (s *Service) JobHandler() func(ctx context.Context, payload json.RawMessage) error {
	return func(ctx context.Context, payload json.RawMessage) error {
		var body struct {
			ReportID string `json:"report_id"`
		}
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil // payload ilegível nunca passará a ser legível: não adianta repetir
		}
		id, err := uuid.Parse(body.ReportID)
		if err != nil {
			return nil
		}
		return s.Generate(ctx, id)
	}
}

// Motivos de falha que não vêm da geração em si.
const (
	reasonRetrying = "Falha temporária ao gerar o arquivo. A geração será repetida automaticamente; " +
		"se o problema persistir, solicite a exportação novamente."
	reasonExhausted = "A geração do arquivo falhou repetidas vezes por erro interno e não será repetida. " +
		"Solicite a exportação novamente; se o problema persistir, acione o suporte."
	reasonTaskGone = "A geração deste relatório foi interrompida: a tarefa correspondente falhou em definitivo ou foi " +
		"cancelada na fila, e não será retomada. Solicite a exportação novamente."
)

// HandleJob executa o job reports.generate sabendo em que tentativa está. Na última, a falha
// temporária é definitiva para quem pediu: o relatório fica falho com um motivo que não promete
// repetição. O erro continua sendo devolvido, para a tarefa ir à fila morta.
func (s *Service) HandleJob(ctx context.Context, payload json.RawMessage, attempt, maxAttempts int) error {
	var body struct {
		ReportID string `json:"report_id"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil // payload ilegível nunca passará a ser legível: não adianta repetir
	}
	id, err := uuid.Parse(body.ReportID)
	if err != nil {
		return nil
	}
	return s.generate(ctx, id, attempt >= maxAttempts)
}

// Generate produz o arquivo de um relatório enfileirado. É idempotente: relatório pronto ou expirado
// não é refeito. Devolve erro apenas quando repetir o job faz sentido; falha definitiva (filtro
// inválido, PDF acima do teto) marca o relatório como falho e devolve nil.
func (s *Service) Generate(ctx context.Context, reportID uuid.UUID) error {
	return s.generate(ctx, reportID, false)
}

// generate é o Generate com a informação de última tentativa (lastAttempt): nela não há repetição.
func (s *Service) generate(ctx context.Context, reportID uuid.UUID, lastAttempt bool) error {
	report, proceed, err := s.repo.claim(ctx, reportID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reserva do relatório %s falhou: %w", reportID, err)
	}
	if !proceed {
		return nil
	}

	file, err := s.produce(ctx, report)
	if err != nil {
		reason, definitive := isPermanent(err)
		switch {
		case definitive:
		case lastAttempt:
			reason = reasonExhausted
		default:
			reason = reasonRetrying
		}
		// O contexto do job pode já estar cancelado; o registro da falha não pode depender dele.
		markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if markErr := s.repo.markFailed(markCtx, reportID, reason); markErr != nil {
			return fmt.Errorf("geração do relatório %s falhou (%v) e o registro da falha também: %w", reportID, err, markErr)
		}
		if definitive {
			return nil
		}
		return fmt.Errorf("geração do relatório %s falhou: %w", reportID, err)
	}

	done, err := s.repo.markReady(ctx, report, file, func(ctx context.Context) error {
		_, err := s.storage.Stat(ctx, file.Key)
		return err
	})
	if err != nil || !done {
		s.release(context.WithoutCancel(ctx), file.Key, report.ID)
	}
	if err != nil {
		return fmt.Errorf("conclusão do relatório %s falhou: %w", reportID, err)
	}
	return nil
}

// produce consulta os dados no escopo do instantâneo, grava o arquivo temporário e o envia ao storage.
func (s *Service) produce(ctx context.Context, report *Report) (readyFile, error) {
	var out readyFile
	filter, fieldErrs := parseFilters(report.ReportType, report.Filters)
	if len(fieldErrs) > 0 {
		return out, permanent("Os filtros gravados neste relatório não são mais válidos (%s). Solicite a exportação novamente.",
			fieldErrs[0].Field)
	}
	ds, err := buildDataset(report.ReportType, filter)
	if err != nil {
		return out, permanent("Tipo de relatório não suportado: %s.", report.ReportType)
	}

	tmp, err := os.CreateTemp("", "hermes-relatorio-*")
	if err != nil {
		return out, fmt.Errorf("arquivo temporário: %w", err)
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	buffered := bufio.NewWriterSize(tmp, 256<<10)
	writer, err := newRowWriter(report.Format, buffered, ds)
	if err != nil {
		return out, err
	}

	generatedAt := s.now().UTC().Truncate(time.Microsecond)
	meta := metadata{
		Title:       ds.Title,
		ReportID:    report.ID.String(),
		Methodology: report.Methodology,
		Limitations: report.Limitations,
		Evidence: "Cada linha traz o identificador do registro bruto preservado (raw_records) e, quando aplicável, " +
			"o sistema e o registro de origem, que permitem localizar o dado original.",
		GeneratedAt: generatedAt,
		Responsible: report.RequestedBy.FullName,
	}
	if report.Notes != nil {
		meta.Notes = *report.Notes
	}

	// O worker é irrestrito só para atualizar a linha do relatório. Os dados saem com o escopo de
	// quem pediu, exatamente como estava no momento do pedido.
	requester := report.RequestedBy.ID
	scope := db.Scope{All: report.scopeAll, ClientIDs: report.scopeClientIDs, UserID: &requester}
	counter := newSourceCounter()
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if err := describeContext(ctx, tx, report, filter, &meta); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, ds.query(), ds.Args...)
		if err != nil {
			return err
		}
		defer rows.Close()

		width := len(ds.Columns)
		values := make([]*string, width+hiddenColumns)
		dest := make([]any, len(values))
		for i := range values {
			dest[i] = &values[i]
		}
		rec := record{Cells: make([]cell, width)}
		for rows.Next() {
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			for i, col := range ds.Columns {
				c, err := toCell(col, values[i])
				if err != nil {
					return err
				}
				rec.Cells[i] = c
			}
			rec.Currency, rec.Direction = deref(values[width]), deref(values[width+1])
			counter.add(deref(values[width+2]), deref(values[width+3]))
			if err := writer.WriteRow(rec); err != nil {
				return err
			}
		}
		return rows.Err()
	})
	if err != nil {
		return out, err
	}

	sources := counter.apply(ds.Sources)
	meta.RowCount = counter.records
	meta.Sources = describeSources(sources)
	if err := writer.Finish(meta); err != nil {
		return out, fmt.Errorf("escrita do arquivo falhou: %w", err)
	}
	if err := buffered.Flush(); err != nil {
		return out, fmt.Errorf("escrita do arquivo falhou: %w", err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return out, err
	}
	key, checksum, size, err := s.storage.Put(ctx, tmp)
	if err != nil {
		return out, fmt.Errorf("gravação no armazenamento falhou: %w", err)
	}

	return readyFile{
		Key: key,
		FileName: fmt.Sprintf("hermes-%s-%s-%s.%s", ds.FileSlug,
			generatedAt.In(txfilter.Location()).Format("20060102-150405"), report.ID.String()[:8], report.Format),
		Size:        size,
		Checksum:    checksum,
		Rows:        counter.records,
		Sources:     sources,
		GeneratedAt: generatedAt,
		ExpiresAt:   generatedAt.AddDate(0, 0, s.repo.expirationDays(ctx)),
	}, nil
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func toCell(col column, value *string) (cell, error) {
	if value == nil {
		return cell{Null: true}, nil
	}
	c := cell{Text: *value}
	switch col.Kind {
	case kindTimestamp:
		at, err := time.Parse(timestampLayout, *value)
		if err != nil {
			return c, fmt.Errorf("instante ilegível na coluna %q: %w", col.Header, err)
		}
		c.At = at
	case kindDate:
		at, err := time.Parse(time.DateOnly, *value)
		if err != nil {
			return c, fmt.Errorf("data ilegível na coluna %q: %w", col.Header, err)
		}
		c.At = at
	}
	return c, nil
}

// sourceCounter apura, sobre as próprias linhas exportadas, de onde os dados vieram.
type sourceCounter struct {
	records    int
	byKind     map[string]int64
	ingestions map[string]struct{}
}

func newSourceCounter() *sourceCounter {
	return &sourceCounter{byKind: map[string]int64{}, ingestions: map[string]struct{}{}}
}

func (c *sourceCounter) add(sourceKind, ingestionID string) {
	c.records++
	c.byKind[sourceKind]++
	if ingestionID != "" {
		c.ingestions[ingestionID] = struct{}{}
	}
}

func (c *sourceCounter) apply(base []Source) []Source {
	out := make([]Source, len(base))
	copy(out, base)
	if len(out) == 0 {
		return out
	}
	records, file, manual, integration := int64(c.records), c.byKind["file"], c.byKind["manual"], c.byKind["integration"]
	ingestions := int64(len(c.ingestions))
	out[0].Records, out[0].FileRecords, out[0].ManualRecords = &records, &file, &manual
	out[0].IntegrationRecords, out[0].IngestionCount = &integration, &ingestions
	return out
}

func describeSources(sources []Source) []string {
	lines := make([]string, 0, len(sources))
	for _, source := range sources {
		line := source.Table + ": " + source.Description + "."
		if source.Records != nil {
			line += fmt.Sprintf(" %d registro(s) neste arquivo: %d de arquivo importado (em %d ingestão(ões)), "+
				"%d de lançamento manual e %d de integração.",
				*source.Records, *source.FileRecords, *source.IngestionCount, *source.ManualRecords,
				*source.IntegrationRecords)
		}
		lines = append(lines, line)
	}
	return lines
}

// describeContext preenche período, cliente, empresa e filtros em forma legível. As consultas rodam
// no escopo do instantâneo: nome de cliente fora da carteira não aparece.
func describeContext(ctx context.Context, tx pgx.Tx, report *Report, filter exportFilter, meta *metadata) error {
	names := map[string]string{}
	lookup := func(key string, id *uuid.UUID, query string) error {
		if id == nil {
			return nil
		}
		var name string
		err := tx.QueryRow(ctx, query, *id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		names[key] = name
		return nil
	}
	clientID := filter.Tx.ClientID
	if clientID == nil {
		clientID = report.ClientID
	}
	if err := lookup("client_id", clientID,
		`SELECT coalesce(nullif(btrim(trade_name), ''), legal_name) FROM clients WHERE id = $1`); err != nil {
		return err
	}
	if err := lookup("company_id", filter.Tx.CompanyID,
		`SELECT coalesce(nullif(btrim(trade_name), ''), legal_name) FROM companies WHERE id = $1`); err != nil {
		return err
	}
	if err := lookup("financial_account_id", filter.Tx.FinancialAccountID,
		`SELECT display_name || ' (' || institution_name || ')' FROM financial_accounts WHERE id = $1`); err != nil {
		return err
	}
	if err := lookup("ingestion_id", filter.Tx.IngestionID,
		`SELECT file_name FROM ingestions WHERE id = $1`); err != nil {
		return err
	}

	switch {
	case names["client_id"] != "":
		meta.Client = names["client_id"]
	case report.scopeAll:
		meta.Client = "Todos os clientes"
	default:
		meta.Client = fmt.Sprintf("Todos os clientes da carteira do solicitante (%d)", len(report.scopeClientIDs))
	}
	meta.Company = names["company_id"]
	meta.Period = describePeriod(report, filter)
	meta.Filters = describeFilters(filter.Canonical(), names)
	return nil
}

func describePeriod(report *Report, filter exportFilter) string {
	civil := func(value *string) string {
		if value == nil {
			return ""
		}
		if day, err := time.Parse(time.DateOnly, *value); err == nil {
			return day.Format("02/01/2006")
		}
		return *value
	}
	start, end := civil(report.PeriodStart), civil(report.PeriodEnd)
	field := "data da ocorrência"
	if label, ok := dateFieldLabels[filter.Tx.DateField]; ok && report.ReportType == TypeTransactions {
		field = strings.ToLower(label)
	}
	switch {
	case start != "" && end != "":
		return fmt.Sprintf("%s a %s (%s)", start, end, field)
	case start != "":
		return fmt.Sprintf("A partir de %s (%s)", start, field)
	case end != "":
		return fmt.Sprintf("Até %s (%s)", end, field)
	}
	return "Todo o período disponível (sem filtro de data)"
}

var filterLabels = []struct {
	Key    string
	Label  string
	Values map[string]string
}{
	{"client_id", "Cliente", nil},
	{"company_id", "Empresa", nil},
	{"financial_account_id", "Conta", nil},
	{"ingestion_id", "Ingestão", nil},
	{"date_field", "Campo de data", dateFieldLabels},
	{"date_from", "De", nil},
	{"date_to", "Até", nil},
	{"direction", "Sentido", directionLabels},
	{"kind", "Tipo", kindLabels},
	{"status", "Situação", statusLabels},
	{"reconciliation_status", "Situação de conciliação", reconciliationLabels},
	{"source_kind", "Tipo de origem", sourceKindLabels},
	{"currency", "Moeda", nil},
	{"min_amount", "Valor bruto mínimo", nil},
	{"max_amount", "Valor bruto máximo", nil},
	{"q", "Busca textual", nil},
	{"has_fee", "Taxa informada", map[string]string{"true": "Sim", "false": "Não"}},
	{"validation_status", "Situação de validação", validationLabels},
	{"fee_type", "Tipo de taxa", feeTypeLabels},
}

// describeFilters escreve os filtros efetivos em português, na mesma ordem em qualquer formato.
func describeFilters(canonical map[string]any, names map[string]string) []string {
	var lines []string
	translate := func(values map[string]string, raw string) string {
		if label, ok := values[raw]; ok {
			return label
		}
		return raw
	}
	seen := map[string]bool{}
	for _, entry := range filterLabels {
		value, ok := canonical[entry.Key]
		if !ok {
			continue
		}
		seen[entry.Key] = true
		var text string
		switch v := value.(type) {
		case string:
			text = translate(entry.Values, v)
			if name := names[entry.Key]; name != "" {
				text = name + " [" + v + "]"
			}
		case bool:
			text = translate(entry.Values, fmt.Sprintf("%t", v))
		case []string:
			parts := make([]string, len(v))
			for i, item := range v {
				parts[i] = translate(entry.Values, item)
			}
			text = strings.Join(parts, ", ")
		default:
			text = fmt.Sprint(v)
		}
		lines = append(lines, entry.Label+": "+text)
	}
	var extra []string
	for key := range canonical {
		if !seen[key] {
			extra = append(extra, key)
		}
	}
	sort.Strings(extra)
	for _, key := range extra {
		lines = append(lines, fmt.Sprintf("%s: %v", key, canonical[key]))
	}
	if len(lines) == 0 {
		return []string{"Nenhum filtro aplicado: todos os registros do escopo de clientes do solicitante."}
	}
	return lines
}

// release apaga o objeto do storage se nenhum outro registro o referencia. A conferência e a
// remoção acontecem sob a trava por chave que a ingestão usa ao criar e ao remover referências
// (keyLock): sem ela, um upload ou outro relatório do mesmo conteúdo poderia passar a apontar para
// o objeto entre a conferência e a remoção.
func (s *Service) release(ctx context.Context, key string, reportID uuid.UUID) {
	if key == "" {
		return
	}
	_ = s.repo.withKeyLock(ctx, key, func(ctx context.Context, tx pgx.Tx) error {
		inUse, err := keyInUse(ctx, tx, key, reportID)
		if err != nil || inUse {
			return err
		}
		return s.storage.Delete(ctx, key)
	})
}

// ReconcileStuck encerra como falhos, com motivo, os relatórios em fila ou em execução cuja tarefa
// não existe mais como trabalho pendente (fila morta, falha, cancelamento), e corrige o motivo dos
// que ficaram falhos prometendo uma repetição que não virá. Devolve quantos foram alterados.
func (s *Service) ReconcileStuck(ctx context.Context) (int, error) {
	return s.reconcileStuck(ctx, nil)
}

func (s *Service) reconcileStuck(ctx context.Context, only []uuid.UUID) (int, error) {
	return s.repo.failOrphans(ctx, only, reasonRetrying, reasonTaskGone)
}

// Open prepara o download: confere estado e validade, registra o acesso na trilha e abre o arquivo.
func (s *Service) Open(ctx context.Context, scope db.Scope, id uuid.UUID, info RequestInfo) (*Download, error) {
	var report *Report
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		report, err = getTx(ctx, tx, id, false)
		if err != nil {
			return err
		}
		if report.expired(s.now()) {
			return ErrExpired
		}
		if report.Status != StatusReady || report.storageKey == nil {
			return ErrNotReady
		}
		return writeLog(ctx, tx, logEntry{
			ClientID: report.ClientID, ActorID: scope.UserID, ActorType: "user", Action: "reports.downloaded",
			ReportID: report.ID, RequestID: info.RequestID, IP: info.IP, UserAgent: info.UserAgent,
			After: map[string]any{"file_name": report.FileName, "checksum_sha256": report.ChecksumSHA256,
				"format": report.Format},
		})
	})
	if err != nil {
		return nil, err
	}
	size, err := s.storage.Stat(ctx, *report.storageKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFileGone, err)
	}
	content, err := s.storage.Open(ctx, *report.storageKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFileGone, err)
	}
	return &Download{Report: report, Content: content, Size: size, ContentType: contentType(report.Format)}, nil
}

// Delete marca o relatório como expirado e apaga o arquivo. Só o autor ou escopo irrestrito.
func (s *Service) Delete(ctx context.Context, scope db.Scope, id uuid.UUID, info RequestInfo) error {
	var key string
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		report, err := getTx(ctx, tx, id, true)
		if err != nil {
			return err
		}
		author := scope.UserID != nil && *scope.UserID == report.RequestedBy.ID
		if !author && !scope.All {
			return ErrForbidden
		}
		if report.Status == StatusExpired {
			return nil
		}
		if report.storageKey != nil {
			key = *report.storageKey
		}
		if _, err := tx.Exec(ctx,
			`UPDATE reports SET status = 'expired', storage_key = NULL, expires_at = $2 WHERE id = $1`,
			id, s.now().UTC()); err != nil {
			return err
		}
		return writeLog(ctx, tx, logEntry{
			ClientID: report.ClientID, ActorID: scope.UserID, ActorType: "user", Action: "reports.deleted",
			ReportID: id, RequestID: info.RequestID, IP: info.IP, UserAgent: info.UserAgent,
			Before: map[string]any{"status": report.Status, "file_name": report.FileName},
			After:  map[string]any{"status": StatusExpired},
		})
	})
	if err != nil {
		return err
	}
	s.release(context.WithoutCancel(ctx), key, id)
	return nil
}

// ExpireDue expira os relatórios prontos cujo prazo venceu e apaga os arquivos. Pensado para uma
// rotina periódica; devolve quantos foram expirados.
func (s *Service) ExpireDue(ctx context.Context) (int, error) {
	total := 0
	for {
		files, err := s.repo.expireDue(ctx, s.now().UTC(), 200)
		if err != nil {
			return total, err
		}
		for _, file := range files {
			s.release(ctx, file.Key, file.ReportID)
		}
		total += len(files)
		if len(files) < 200 {
			return total, nil
		}
	}
}
