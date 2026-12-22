package documents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/documents/extract"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

// Storage é o que a biblioteca usa do armazenamento de originais (internal/platform/storage).
type Storage interface {
	Put(ctx context.Context, r io.Reader) (key string, sha256Hex string, size int64, err error)
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	Stat(ctx context.Context, key string) (size int64, err error)
	Verify(ctx context.Context, key string) error
	Delete(ctx context.Context, key string) error
}

// Queue é o que a biblioteca usa da fila durável (internal/platform/jobs).
type Queue interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID,
		payload any, idempotencyKey string) (uuid.UUID, error)
	Notify(ctx context.Context, queue string)
}

// Service implementa a biblioteca documental.
type Service struct {
	repo    *Repository
	storage Storage
	queue   Queue
	parser  parsed.Parser
	logger  *slog.Logger
}

// NewService monta a biblioteca. parser é o despachante de leitores da ingestão (parsers.New com o
// leitor de PDF/OCR), usado somente para ler o texto dos originais.
func NewService(repo *Repository, store Storage, queue Queue, parser parsed.Parser) *Service {
	return &Service{repo: repo, storage: store, queue: queue, parser: parser, logger: slog.Default()}
}

// Upload é um arquivo recebido.
type Upload struct {
	Name     string
	MimeType string
	Content  io.Reader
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

func cleanMime(value string) string {
	value = strings.ToLower(strings.TrimSpace(strings.SplitN(value, ";", 2)[0]))
	if value == "" || len(value) > 120 || strings.ContainsAny(value, " \t\r\n\"") || !strings.Contains(value, "/") {
		return "application/octet-stream"
	}
	return value
}

// store grava o conteúdo no armazenamento antes de qualquer leitura ou escrita no banco.
func (s *Service) store(ctx context.Context, file Upload) (key, sum string, size int64, err error) {
	if file.Content == nil {
		return "", "", 0, invalid("Envie o arquivo no campo file", "file", "required")
	}
	key, sum, size, err = s.storage.Put(ctx, file.Content)
	switch {
	case errors.Is(err, storage.ErrTooLarge):
		return "", "", 0, ErrTooLarge
	case err != nil:
		return "", "", 0, fmt.Errorf("gravação do original falhou: %w", err)
	}
	if size == 0 {
		s.release(ctx, key)
		return "", "", 0, invalid("O arquivo está vazio", "file", "empty_file")
	}
	return key, sum, size, nil
}

// release remove do armazenamento um objeto que acabou sem referência (upload recusado).
func (s *Service) release(ctx context.Context, key string) {
	ctx = context.WithoutCancel(ctx)
	err := s.repo.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		return releaseObjectTx(ctx, tx, s.storage, key)
	})
	if err != nil {
		s.logger.Warn("original recusado não foi removido do armazenamento", slog.String("erro", err.Error()))
	}
}

// resolveLinks confere, no escopo, a quem o documento pertence e se os vínculos são do mesmo cliente.
func resolveLinks(ctx context.Context, tx pgx.Tx, m *Metadata) (uuid.UUID, error) {
	var clientID uuid.UUID
	switch {
	case m.CompanyID != nil:
		err := tx.QueryRow(ctx,
			`SELECT client_id FROM companies WHERE id = $1 AND deleted_at IS NULL`, *m.CompanyID).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, invalid("Empresa inexistente", "company_id", "not_found")
		}
		if err != nil {
			return uuid.Nil, err
		}
		if m.ClientID != nil && *m.ClientID != clientID {
			return uuid.Nil, invalid("A empresa não pertence ao cliente informado", "company_id", "invalid_value")
		}
	case m.ClientID != nil:
		err := tx.QueryRow(ctx,
			`SELECT id FROM clients WHERE id = $1 AND deleted_at IS NULL`, *m.ClientID).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, invalid("Cliente inexistente", "client_id", "not_found")
		}
		if err != nil {
			return uuid.Nil, err
		}
	default:
		return uuid.Nil, invalid("Informe o cliente (client_id) ou a empresa (company_id) do documento", "client_id", "required")
	}
	check := func(field, query string, id *uuid.UUID) error {
		if id == nil {
			return nil
		}
		var owner uuid.UUID
		err := tx.QueryRow(ctx, query, *id).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("Vínculo inexistente", field, "not_found")
		}
		if err != nil {
			return err
		}
		if owner != clientID {
			return invalid("O vínculo pertence a outro cliente", field, "invalid_value")
		}
		return nil
	}
	if err := check("financial_account_id",
		`SELECT client_id FROM financial_accounts WHERE id = $1 AND deleted_at IS NULL`, m.FinancialAccountID); err != nil {
		return uuid.Nil, err
	}
	if err := check("transaction_id", `SELECT client_id FROM transactions WHERE id = $1`, m.TransactionID); err != nil {
		return uuid.Nil, err
	}
	return clientID, nil
}

func validateMetadata(m *Metadata, fileName string) error {
	m.Title = strings.TrimSpace(m.Title)
	if m.Title == "" {
		m.Title = fileName
	}
	if utf8.RuneCountInString(m.Title) > 300 {
		return invalid("O título tem no máximo 300 caracteres", "title", "too_long")
	}
	if !contains(DocTypes, m.DocType) {
		return invalid("Tipo de documento desconhecido", "doc_type", "invalid_value")
	}
	m.Notes = trimmedPtr(m.Notes)
	return nil
}

// retentionColumn é o valor gravado em documents.retention_until: só a guarda fiscal é conhecida
// no momento da escrita; a contratual depende do contrato e é calculada na leitura.
func (s *Service) retentionColumn(m Metadata) *time.Time {
	anchor := m.ReferenceDate
	if anchor == nil {
		anchor = m.IssuedAt
	}
	return s.repo.policy.until(retentionInput{basis: retentionBasisOf(m.DocType), anchor: anchor})
}

// duplicateOf procura o mesmo conteúdo já guardado para o cliente (em versão não expurgada).
func duplicateOf(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, checksum string) (*DuplicateError, error) {
	var dup DuplicateError
	err := tx.QueryRow(ctx,
		`SELECT d.id, d.title, v.version FROM document_versions v JOIN documents d ON d.id = v.document_id
		 WHERE v.client_id = $1 AND v.checksum_sha256 = $2 AND v.content_purged_at IS NULL
		 ORDER BY v.created_at LIMIT 1`, clientID, checksum).Scan(&dup.DocumentID, &dup.Title, &dup.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &dup, nil
}

type extractPayload struct {
	VersionID uuid.UUID `json:"version_id"`
	Attempt   int       `json:"attempt"`
}

func (s *Service) enqueueExtract(ctx context.Context, tx pgx.Tx, clientID, versionID uuid.UUID, attempt int) error {
	_, err := s.queue.EnqueueTx(ctx, tx, QueueName, TaskExtract, &clientID,
		extractPayload{VersionID: versionID, Attempt: attempt},
		fmt.Sprintf("documents.extract:%s:%d", versionID, attempt))
	return err
}

func insertVersion(ctx context.Context, tx pgx.Tx, clientID, documentID uuid.UUID, number int, file Upload,
	key, sum string, size int64, note *string, actor *uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx,
		`INSERT INTO document_versions (client_id, document_id, version, file_name, mime_type, file_size,
		                                storage_key, checksum_sha256, note, uploaded_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id`,
		clientID, documentID, number, cleanFileName(file.Name), cleanMime(file.MimeType), size, key, sum,
		trimmedPtr(note), actor).Scan(&id)
	return id, err
}

// Create guarda um documento novo: o original vai para o armazenamento antes de tudo, depois o
// registro, a versão 1, a tarefa de leitura de texto e a trilha, numa única transação.
func (s *Service) Create(ctx context.Context, scope db.Scope, entry ops.Entry, m Metadata, file Upload) (*Document, error) {
	fileName := cleanFileName(file.Name)
	if err := validateMetadata(&m, fileName); err != nil {
		return nil, err
	}
	key, sum, size, err := s.store(ctx, file)
	if err != nil {
		return nil, err
	}
	var doc *Document
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		clientID, err := resolveLinks(ctx, tx, &m)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, keyLock, key); err != nil {
			return err
		}
		if dup, err := duplicateOf(ctx, tx, clientID, sum); err != nil {
			return err
		} else if dup != nil {
			return dup
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx,
			`INSERT INTO documents (client_id, company_id, doc_type, title, notes, issued_at, reference_date,
			                        financial_account_id, transaction_id, retention_basis, retention_until, uploaded_by)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id`,
			clientID, m.CompanyID, m.DocType, m.Title, m.Notes, m.IssuedAt, m.ReferenceDate,
			m.FinancialAccountID, m.TransactionID, retentionBasisOf(m.DocType), s.retentionColumn(m), scope.UserID).Scan(&id)
		if err != nil {
			return err
		}
		versionID, err := insertVersion(ctx, tx, clientID, id, 1, file, key, sum, size, nil, scope.UserID)
		if err != nil {
			return err
		}
		if err := s.enqueueExtract(ctx, tx, clientID, versionID, 1); err != nil {
			return err
		}
		if doc, err = s.repo.getDocument(ctx, tx, id); err != nil {
			return err
		}
		entry.ClientID, entry.Action, entry.EntityType, entry.EntityID = &clientID, "documents.uploaded", "document", id.String()
		entry.After = map[string]any{"title": doc.Title, "doc_type": doc.DocType, "version": 1,
			"file_name": doc.Current.FileName, "file_size": size, "checksum_sha256": sum}
		return ops.LogTx(ctx, tx, entry)
	})
	if err != nil {
		// O objeto pode ter ficado sem dono (validação recusada) ou pertencer ao documento já existente
		// (duplicata): a liberação confere as referências antes de apagar.
		s.release(ctx, key)
		return nil, err
	}
	s.queue.Notify(ctx, QueueName)
	return doc, nil
}

// AddVersion envia uma nova versão. A anterior permanece intacta e disponível.
func (s *Service) AddVersion(ctx context.Context, scope db.Scope, entry ops.Entry, documentID uuid.UUID,
	note *string, file Upload) (*Document, error) {
	key, sum, size, err := s.store(ctx, file)
	if err != nil {
		return nil, err
	}
	var doc *Document
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		clientID, current, purged, err := lockDocument(ctx, tx, documentID)
		if err != nil {
			return err
		}
		if purged {
			return ErrPurged
		}
		if _, err := tx.Exec(ctx, keyLock, key); err != nil {
			return err
		}
		if dup, err := duplicateOf(ctx, tx, clientID, sum); err != nil {
			return err
		} else if dup != nil {
			dup.SameDocument = dup.DocumentID == documentID
			return dup
		}
		number := current + 1
		versionID, err := insertVersion(ctx, tx, clientID, documentID, number, file, key, sum, size, note, scope.UserID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET current_version = $2 WHERE id = $1`, documentID, number); err != nil {
			return err
		}
		if err := s.enqueueExtract(ctx, tx, clientID, versionID, 1); err != nil {
			return err
		}
		if doc, err = s.repo.getDocument(ctx, tx, documentID); err != nil {
			return err
		}
		entry.ClientID, entry.Action, entry.EntityType, entry.EntityID = &clientID, "documents.version_added", "document", documentID.String()
		entry.Before = map[string]any{"version": current}
		entry.After = map[string]any{"version": number, "file_name": doc.Current.FileName, "file_size": size,
			"checksum_sha256": sum, "note": trimmedPtr(note)}
		return ops.LogTx(ctx, tx, entry)
	})
	if err != nil {
		s.release(ctx, key)
		return nil, err
	}
	s.queue.Notify(ctx, QueueName)
	return doc, nil
}

// Get devolve o documento com todas as versões e os contratos que o referenciam.
func (s *Service) Get(ctx context.Context, scope db.Scope, id uuid.UUID) (*Document, error) {
	var doc *Document
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if doc, err = s.repo.getDocument(ctx, tx, id); err != nil {
			return err
		}
		if doc.Versions, err = listVersions(ctx, tx, id); err != nil {
			return err
		}
		doc.Contracts, err = listContractRefs(ctx, tx, id)
		return err
	})
	return doc, err
}

// List devolve a página da biblioteca.
func (s *Service) List(ctx context.Context, scope db.Scope, f ListFilter) ([]Document, string, error) {
	return s.repo.List(ctx, scope, f)
}

// Update altera os metadados. O conteúdo do documento não é alcançável por aqui.
func (s *Service) Update(ctx context.Context, scope db.Scope, entry ops.Entry, id uuid.UUID,
	mutate func(m *Metadata) error) (*Document, error) {
	var doc *Document
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, _, _, err := lockDocument(ctx, tx, id); err != nil {
			return err
		}
		before, err := s.repo.getDocument(ctx, tx, id)
		if err != nil {
			return err
		}
		m := metadataOf(before)
		if err := mutate(&m); err != nil {
			return err
		}
		if err := validateMetadata(&m, before.Current.FileName); err != nil {
			return err
		}
		m.ClientID = &before.ClientID
		if _, err := resolveLinks(ctx, tx, &m); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE documents SET company_id = $2, doc_type = $3, title = $4, notes = $5, issued_at = $6,
			        reference_date = $7, financial_account_id = $8, transaction_id = $9,
			        retention_basis = $10, retention_until = $11
			 WHERE id = $1`,
			id, m.CompanyID, m.DocType, m.Title, m.Notes, m.IssuedAt, m.ReferenceDate, m.FinancialAccountID,
			m.TransactionID, retentionBasisOf(m.DocType), s.retentionColumn(m)); err != nil {
			return err
		}
		if doc, err = s.repo.getDocument(ctx, tx, id); err != nil {
			return err
		}
		entry.ClientID, entry.Action, entry.EntityType, entry.EntityID = &doc.ClientID, "documents.updated", "document", id.String()
		entry.Before, entry.After = metadataLog(before), metadataLog(doc)
		return ops.LogTx(ctx, tx, entry)
	})
	return doc, err
}

func parseDatePtr(value *string) *time.Time {
	if value == nil {
		return nil
	}
	at, err := time.Parse(time.DateOnly, *value)
	if err != nil {
		return nil
	}
	return &at
}

func metadataOf(d *Document) Metadata {
	return Metadata{CompanyID: d.CompanyID, DocType: d.DocType, Title: d.Title, Notes: d.Notes,
		IssuedAt: parseDatePtr(d.IssuedAt), ReferenceDate: parseDatePtr(d.ReferenceDate),
		FinancialAccountID: d.FinancialAccountID, TransactionID: d.TransactionID}
}

func metadataLog(d *Document) map[string]any {
	return map[string]any{"title": d.Title, "doc_type": d.DocType, "notes": d.Notes, "company_id": d.CompanyID,
		"issued_at": d.IssuedAt, "reference_date": d.ReferenceDate, "financial_account_id": d.FinancialAccountID,
		"transaction_id": d.TransactionID, "retention_until": d.Retention.Until}
}

// Download é o original pronto para envio.
type Download struct {
	Version *Version
	Title   string
	Content io.ReadSeekCloser
	Size    int64
}

// Open prepara o download de uma versão (zero = corrente), registrando o acesso na trilha.
func (s *Service) Open(ctx context.Context, scope db.Scope, entry ops.Entry, id uuid.UUID, version int) (*Download, error) {
	var v *Version
	var title string
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		doc, err := s.repo.getDocument(ctx, tx, id)
		if err != nil {
			return err
		}
		title = doc.Title
		if v, err = getVersion(ctx, tx, id, version, false); err != nil {
			return err
		}
		if v.ContentPurgedAt != nil {
			return ErrPurged
		}
		entry.ClientID, entry.Action, entry.EntityType, entry.EntityID = &doc.ClientID, "documents.downloaded", "document", id.String()
		entry.After = map[string]any{"version": v.Version, "file_name": v.FileName, "checksum_sha256": v.ChecksumSHA256}
		return ops.LogTx(ctx, tx, entry)
	})
	if err != nil {
		return nil, err
	}
	size, err := s.storage.Stat(ctx, v.storageKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFileGone, err)
	}
	content, err := s.storage.Open(ctx, v.storageKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFileGone, err)
	}
	return &Download{Version: v, Title: title, Content: content, Size: size}, nil
}

// PagesResult é o texto por página de uma versão, com o estado da leitura.
type PagesResult struct {
	Version *Version `json:"version"`
	Pages   []Page   `json:"pages"`
}

// Pages devolve o texto por página de uma versão (zero = corrente).
func (s *Service) Pages(ctx context.Context, scope db.Scope, id uuid.UUID, version int) (*PagesResult, error) {
	out := &PagesResult{}
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if out.Version, err = getVersion(ctx, tx, id, version, false); err != nil {
			return err
		}
		out.Pages, err = listPages(ctx, tx, out.Version.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Extractions lista as extrações de um documento.
func (s *Service) Extractions(ctx context.Context, scope db.Scope, id uuid.UUID, f ExtractionFilter) ([]Extraction, error) {
	var out []Extraction
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := s.repo.getDocument(ctx, tx, id); err != nil {
			return err
		}
		var err error
		out, err = listExtractions(ctx, tx, id, f)
		return err
	})
	return out, err
}

// ManualExtraction é uma extração registrada por uma pessoa.
type ManualExtraction struct {
	// Version zero significa a versão corrente.
	Version     int
	PageNumber  *int
	Excerpt     string
	MatchedText string
	Kind        string
	Unit        string
	Amount      *decimal.Decimal
	Currency    string
	Rate        *decimal.Decimal
	Quantity    *int
	Date        *time.Time
}

var percentUnits = map[string]bool{extract.UnitPercent: true, extract.UnitPercentPerDay: true,
	extract.UnitPercentPerMonth: true, extract.UnitPercentPerYear: true}

var quantityUnits = map[string]bool{extract.UnitDays: true, extract.UnitBusinessDays: true,
	extract.UnitMonths: true, extract.UnitYears: true}

func (m *ManualExtraction) validate() error {
	m.Excerpt = strings.TrimSpace(m.Excerpt)
	m.MatchedText = strings.TrimSpace(m.MatchedText)
	m.Currency = strings.ToUpper(strings.TrimSpace(m.Currency))
	var fields []httpx.FieldError
	if m.Excerpt == "" {
		fields = append(fields, httpx.FieldError{Field: "excerpt", Code: "required"})
	} else if utf8.RuneCountInString(m.Excerpt) > 2000 {
		fields = append(fields, httpx.FieldError{Field: "excerpt", Code: "too_long"})
	}
	if !contains(Kinds, m.Kind) {
		fields = append(fields, httpx.FieldError{Field: "kind", Code: "invalid_value"})
	}
	if !contains(Units, m.Unit) {
		fields = append(fields, httpx.FieldError{Field: "unit", Code: "invalid_value"})
	}
	if m.PageNumber != nil && *m.PageNumber < 1 {
		fields = append(fields, httpx.FieldError{Field: "page_number", Code: "invalid_value"})
	}
	// A unidade determina qual valor existe; os demais ficam nulos (desconhecido nunca vira zero).
	switch {
	case m.Unit == extract.UnitCurrency:
		if m.Amount == nil || m.Amount.IsNegative() {
			fields = append(fields, httpx.FieldError{Field: "value_amount", Code: "required"})
		}
		if len(m.Currency) != 3 {
			fields = append(fields, httpx.FieldError{Field: "value_currency", Code: "required"})
		}
		m.Rate, m.Quantity, m.Date = nil, nil, nil
	case percentUnits[m.Unit]:
		if m.Rate == nil || m.Rate.IsNegative() {
			fields = append(fields, httpx.FieldError{Field: "value_rate", Code: "required"})
		}
		m.Amount, m.Quantity, m.Date, m.Currency = nil, nil, nil, ""
	case quantityUnits[m.Unit]:
		if m.Quantity == nil || *m.Quantity < 0 {
			fields = append(fields, httpx.FieldError{Field: "value_quantity", Code: "required"})
		}
		m.Amount, m.Rate, m.Date, m.Currency = nil, nil, nil, ""
	case m.Unit == extract.UnitDate:
		if m.Date == nil {
			fields = append(fields, httpx.FieldError{Field: "value_date", Code: "required"})
		}
		m.Amount, m.Rate, m.Quantity, m.Currency = nil, nil, nil, ""
	case m.Unit == extract.UnitText:
		m.Amount, m.Rate, m.Quantity, m.Date, m.Currency = nil, nil, nil, nil, ""
	}
	if m.Amount != nil && m.Amount.Exponent() < -6 {
		fields = append(fields, httpx.FieldError{Field: "value_amount", Code: "too_precise"})
	}
	if m.Rate != nil && (m.Rate.Exponent() < -8 || m.Rate.GreaterThan(decimal.NewFromInt(9999))) {
		fields = append(fields, httpx.FieldError{Field: "value_rate", Code: "invalid_value"})
	}
	if len(fields) > 0 {
		return &ValidationError{Detail: "A extração tem campos inválidos", Fields: fields}
	}
	return nil
}

// locate procura o trecho no texto da página e devolve a posição, em caracteres, do termo (ou do
// trecho inteiro, quando o termo não foi informado). A comparação ignora diferenças de espaçamento.
func locate(pageText, excerpt, matched string) (start, end int, literal string, ok bool) {
	es, ee, ok := findNormalized(pageText, excerpt)
	if !ok {
		return 0, 0, "", false
	}
	runes := []rune(pageText)
	literal = string(runes[es:ee])
	if matched != "" {
		if ms, me, found := findNormalized(literal, matched); found {
			return es + ms, es + me, literal, true
		}
	}
	return es, ee, literal, true
}

// findNormalized acha needle em haystack tratando qualquer sequência de espaços como um espaço.
// Devolve a posição em caracteres no texto original.
func findNormalized(haystack, needle string) (start, end int, ok bool) {
	type mapped struct {
		runes []rune
		at    []int
	}
	normalize := func(text string) mapped {
		var m mapped
		space := true
		i := 0
		for _, r := range text {
			if unicode.IsSpace(r) {
				if !space {
					m.runes = append(m.runes, ' ')
					m.at = append(m.at, i)
				}
				space = true
			} else {
				m.runes = append(m.runes, r)
				m.at = append(m.at, i)
				space = false
			}
			i++
		}
		for len(m.runes) > 0 && m.runes[len(m.runes)-1] == ' ' {
			m.runes, m.at = m.runes[:len(m.runes)-1], m.at[:len(m.at)-1]
		}
		return m
	}
	h, n := normalize(haystack), normalize(needle)
	if len(n.runes) == 0 || len(n.runes) > len(h.runes) {
		return 0, 0, false
	}
	at := strings.Index(string(h.runes), string(n.runes))
	if at < 0 {
		return 0, 0, false
	}
	first := utf8.RuneCountInString(string(h.runes)[:at])
	last := first + len(n.runes) - 1
	return h.at[first], h.at[last] + 1, true
}

// CreateExtraction registra uma extração manual. Havendo texto da página, o trecho precisa existir
// nele (é a referência literal, BR-071); sem texto disponível, o trecho informado é uma transcrição
// e fica marcado como não localizado. Nasce como sugestão: quem valida é quem tem contracts.validate.
func (s *Service) CreateExtraction(ctx context.Context, scope db.Scope, entry ops.Entry, documentID uuid.UUID,
	in ManualExtraction) (*Extraction, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	var out *Extraction
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		doc, err := s.repo.getDocument(ctx, tx, documentID)
		if err != nil {
			return err
		}
		if doc.PurgedAt != nil {
			return ErrPurged
		}
		v, err := getVersion(ctx, tx, documentID, in.Version, false)
		if err != nil {
			return invalid("Versão inexistente", "version", "not_found")
		}
		excerpt, matched := in.Excerpt, in.MatchedText
		var start, end *int
		located, fromOCR := false, false
		if v.TextStatus == TextReady {
			if in.PageNumber == nil {
				return invalid("Informe a página de onde o trecho foi tirado", "page_number", "required")
			}
			var text *string
			err := tx.QueryRow(ctx,
				`SELECT text, from_ocr FROM document_pages WHERE document_version_id = $1 AND page_number = $2`,
				v.ID, *in.PageNumber).Scan(&text, &fromOCR)
			if errors.Is(err, pgx.ErrNoRows) {
				return invalid("A versão não tem essa página", "page_number", "not_found")
			}
			if err != nil {
				return err
			}
			st, en, literal, ok := locate(deref(text), excerpt, matched)
			if !ok {
				return invalid("O trecho informado não foi encontrado no texto da página", "excerpt", "excerpt_not_found")
			}
			start, end, excerpt, located = &st, &en, literal, true
		}
		if matched == "" {
			matched = excerpt
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx,
			`INSERT INTO document_extractions (client_id, document_id, document_version_id, page_number, char_start,
			        char_end, excerpt, matched_text, excerpt_located, kind, value_amount, value_currency, value_rate,
			        value_quantity, value_date, unit, extraction_method, confidence, from_ocr, created_by)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::numeric, $12, $13::numeric, $14, $15, $16,
			         'manual', 1, $17, $18)
			 RETURNING id`,
			doc.ClientID, documentID, v.ID, in.PageNumber, start, end, excerpt, matched, located, in.Kind,
			decimalText(in.Amount), nullable(in.Currency), decimalText(in.Rate), in.Quantity, in.Date, in.Unit,
			fromOCR, scope.UserID).Scan(&id)
		if err != nil {
			return err
		}
		if out, err = getExtraction(ctx, tx, documentID, id, false); err != nil {
			return err
		}
		entry.ClientID, entry.Action, entry.EntityType, entry.EntityID = &doc.ClientID, "documents.extraction_created", "document_extraction", id.String()
		entry.After = extractionLog(out)
		return ops.LogTx(ctx, tx, entry)
	})
	return out, err
}

// decimalText devolve o decimal como texto exato para o banco, ou nil quando ausente.
func decimalText(value *decimal.Decimal) *string {
	if value == nil {
		return nil
	}
	text := value.String()
	return &text
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func nullable(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}

func extractionLog(e *Extraction) map[string]any {
	return map[string]any{"document_id": e.DocumentID, "version": e.Version, "page_number": e.PageNumber,
		"kind": e.Kind, "unit": e.Unit, "value_amount": e.ValueAmount, "value_currency": e.ValueCurrency,
		"value_rate": e.ValueRate, "value_quantity": e.ValueQuantity, "value_date": e.ValueDate,
		"matched_text": e.MatchedText, "extraction_method": e.ExtractionMethod, "confidence": e.Confidence,
		"from_ocr": e.FromOCR, "status": e.Status, "review_note": e.ReviewNote}
}

// Review é a decisão humana sobre uma extração.
type Review struct {
	// Decision: confirm, reject ou revert (devolve a extração decidida ao estado de sugestão).
	Decision string
	Note     string
	// ConfirmOCR é a conferência explícita exigida para confirmar valor vindo de OCR (BR-014).
	ConfirmOCR bool
}

// ReviewExtraction registra a validação humana: quem, quando e por quê. Nada extraído vale como
// fato antes disso. Rejeitar e reverter exigem justificativa; confirmar valor vindo de OCR exige a
// conferência explícita; extração já usada por cláusula não pode ser revertida nem rejeitada.
func (s *Service) ReviewExtraction(ctx context.Context, scope db.Scope, entry ops.Entry, documentID, id uuid.UUID,
	r Review) (*Extraction, error) {
	note := strings.TrimSpace(r.Note)
	if utf8.RuneCountInString(note) > 2000 {
		return nil, invalid("A justificativa tem no máximo 2000 caracteres", "note", "too_long")
	}
	if scope.UserID == nil {
		return nil, errors.New("validação de extração sem autor")
	}
	var out *Extraction
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		e, err := getExtraction(ctx, tx, documentID, id, true)
		if err != nil {
			return err
		}
		before := extractionLog(e)
		var action string
		switch r.Decision {
		case "confirm":
			if e.Status != ExtractionSuggested {
				return conflict("extraction_already_reviewed", "A extração já foi decidida; reverta a decisão antes de decidir de novo")
			}
			if e.FromOCR && !r.ConfirmOCR {
				return &ValidationError{
					Detail: "O valor veio de OCR: confira-o contra o original e confirme explicitamente (confirm_ocr)",
					Fields: []httpx.FieldError{{Field: "confirm_ocr", Code: "ocr_unconfirmed"}},
				}
			}
			action = "documents.extraction_confirmed"
			_, err = tx.Exec(ctx,
				`UPDATE document_extractions SET status = 'confirmed', reviewed_by = $2, reviewed_at = now(),
				        review_note = $3, ocr_confirmed = $4 WHERE id = $1`, id, scope.UserID, nullable(note), e.FromOCR)
		case "reject":
			if e.Status != ExtractionSuggested {
				return conflict("extraction_already_reviewed", "A extração já foi decidida; reverta a decisão antes de decidir de novo")
			}
			if note == "" {
				return invalid("Rejeitar uma extração exige justificativa", "note", "required")
			}
			action = "documents.extraction_rejected"
			_, err = tx.Exec(ctx,
				`UPDATE document_extractions SET status = 'rejected', reviewed_by = $2, reviewed_at = now(),
				        review_note = $3 WHERE id = $1`, id, scope.UserID, note)
		case "revert":
			if e.Status == ExtractionSuggested {
				return conflict("extraction_not_reviewed", "A extração ainda não foi decidida")
			}
			if e.InUse {
				return conflict("extraction_in_use", "Há cláusula contratual apoiada nesta extração; corrija a cláusula antes de reverter a validação")
			}
			if note == "" {
				return invalid("Reverter uma decisão exige justificativa", "note", "required")
			}
			action = "documents.extraction_reverted"
			_, err = tx.Exec(ctx,
				`UPDATE document_extractions SET status = 'suggested', reviewed_by = NULL, reviewed_at = NULL,
				        review_note = NULL, ocr_confirmed = false WHERE id = $1`, id)
		default:
			return invalid("Decisão desconhecida: use confirm, reject ou revert", "decision", "invalid_value")
		}
		if err != nil {
			return err
		}
		if out, err = getExtraction(ctx, tx, documentID, id, false); err != nil {
			return err
		}
		after := extractionLog(out)
		after["decision"], after["note"], after["confirm_ocr"] = r.Decision, nullable(note), r.ConfirmOCR
		entry.ClientID, entry.Action, entry.EntityType, entry.EntityID = &e.clientID, action, "document_extraction", id.String()
		entry.Before, entry.After = before, after
		return ops.LogTx(ctx, tx, entry)
	})
	return out, err
}

// ReprocessResult diz o que o reprocessamento fez.
type ReprocessResult struct {
	Document *Document `json:"document"`
	// Queued é verdadeiro quando a leitura do texto voltou para a fila.
	Queued bool `json:"queued"`
	// NewSuggestions é quantas sugestões novas a reaplicação do extrator produziu (texto já lido).
	NewSuggestions int `json:"new_suggestions"`
}

// Reprocess refaz o processamento de uma versão (zero = corrente). Leitura falha ou não suportada
// volta para a fila (por exemplo, quando o OCR passou a estar disponível); texto já lido tem o
// extrator reaplicado, o que só acrescenta sugestões novas — nenhuma extração existente é alterada.
func (s *Service) Reprocess(ctx context.Context, scope db.Scope, entry ops.Entry, documentID uuid.UUID, version int) (*ReprocessResult, error) {
	out := &ReprocessResult{}
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		clientID, _, purged, err := lockDocument(ctx, tx, documentID)
		if err != nil {
			return err
		}
		if purged {
			return ErrPurged
		}
		v, err := getVersion(ctx, tx, documentID, version, true)
		if err != nil {
			return err
		}
		switch v.TextStatus {
		case TextFailed, TextUnsupported:
			attempt := v.textAttempt + 1
			if _, err := tx.Exec(ctx,
				`UPDATE document_versions SET text_status = 'pending', text_failure = NULL, text_attempt = $2 WHERE id = $1`,
				v.ID, attempt); err != nil {
				return err
			}
			if err := s.enqueueExtract(ctx, tx, clientID, v.ID, attempt); err != nil {
				return err
			}
			out.Queued = true
		case TextReady:
			pages, err := listPages(ctx, tx, v.ID)
			if err != nil {
				return err
			}
			for _, p := range pages {
				n, err := insertFindings(ctx, tx, clientID, documentID, v.ID, p.PageNumber, deref(p.Text), p.FromOCR, p.OCRConfidence)
				if err != nil {
					return err
				}
				out.NewSuggestions += n
			}
			if _, err := tx.Exec(ctx,
				`UPDATE document_versions SET extractor_version = $2 WHERE id = $1`, v.ID, extract.Version); err != nil {
				return err
			}
		case TextPurged:
			return ErrPurged
		default:
			return conflict("text_in_progress", "A leitura do texto desta versão ainda está em andamento")
		}
		if out.Document, err = s.repo.getDocument(ctx, tx, documentID); err != nil {
			return err
		}
		entry.ClientID, entry.Action, entry.EntityType, entry.EntityID = &clientID, "documents.reprocess_requested", "document", documentID.String()
		entry.Before = map[string]any{"version": v.Version, "text_status": v.TextStatus}
		entry.After = map[string]any{"version": v.Version, "queued": out.Queued, "new_suggestions": out.NewSuggestions,
			"extractor_version": extract.Version}
		return ops.LogTx(ctx, tx, entry)
	})
	if err != nil {
		return nil, err
	}
	if out.Queued {
		s.queue.Notify(ctx, QueueName)
	}
	return out, nil
}
