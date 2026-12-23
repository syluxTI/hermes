package documents

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const (
	defaultLimit = 50
	maxLimit     = 200
)

var errInvalidCursor = errors.New("cursor inválido")

// today é a data civil corrente no fuso da instância, como expressão SQL.
const today = `(now() AT TIME ZONE '` + txfilter.InstanceTimezone + `')::date`

// keyLock é a mesma trava por objeto do armazenamento usada pela ingestão e pelos relatórios:
// serializa quem cria referência a um objeto e quem o remove. As expressões têm de ser idênticas.
const keyLock = `SELECT pg_advisory_xact_lock(hashtextextended('hermes.storage:' || $1, 0))`

// activeLink diz se o documento d sustenta algo em vigor: contrato ativo ou suspenso (como origem,
// termo de encerramento ou aditivo), cláusula vigente de contrato ativo, ou perfil tributário vigente.
// Documento com vínculo ativo não é expurgado, mesmo com o prazo de retenção vencido.
const activeLink = `(
	EXISTS (SELECT 1 FROM contracts c WHERE c.status IN ('active', 'suspended')
	        AND (c.document_id = d.id OR c.termination_document_id = d.id))
	OR EXISTS (SELECT 1 FROM contract_amendments a JOIN contracts c ON c.id = a.contract_id
	           WHERE a.document_id = d.id AND c.status IN ('active', 'suspended'))
	OR EXISTS (SELECT 1 FROM contract_clauses cl JOIN contracts c ON c.id = cl.contract_id
	           WHERE cl.document_id = d.id AND cl.replaced_at IS NULL AND c.status IN ('active', 'suspended')
	             AND (cl.valid_to IS NULL OR cl.valid_to >= ` + today + `))
	OR EXISTS (SELECT 1 FROM tax_profiles tp WHERE tp.source_document_id = d.id AND tp.replaced_at IS NULL
	           AND (tp.effective_to IS NULL OR tp.effective_to >= ` + today + `))
)`

// contractRefs reúne os contratos que apontam para o documento d, com o papel de cada vínculo.
const contractRefs = `(
	SELECT c.id, c.title, c.counterparty_name, c.status, c.terminated_at, c.effective_to, 'source' AS role
	  FROM contracts c WHERE c.document_id = d.id
	UNION ALL
	SELECT c.id, c.title, c.counterparty_name, c.status, c.terminated_at, c.effective_to, 'termination'
	  FROM contracts c WHERE c.termination_document_id = d.id
	UNION ALL
	SELECT c.id, c.title, c.counterparty_name, c.status, c.terminated_at, c.effective_to, 'amendment'
	  FROM contract_amendments a JOIN contracts c ON c.id = a.contract_id WHERE a.document_id = d.id
)`

const versionColumns = `v.id, v.client_id, v.document_id, v.version, v.file_name, v.mime_type, v.file_size,
	v.storage_key, v.checksum_sha256, v.note, v.uploaded_by, vu.full_name, v.created_at, v.detected_format,
	v.text_status, v.text_failure, v.text_attempt, v.page_count, v.ocr_applied, v.ocr_engine,
	v.ocr_confidence::text, v.extractor_version, v.processed_at, v.reader_warnings::text, v.content_purged_at`

const versionFrom = ` FROM document_versions v LEFT JOIN users vu ON vu.id = v.uploaded_by`

func scanVersionInto(row pgx.Row, v *Version) error {
	var uploaderID *uuid.UUID
	var uploaderName *string
	var warnings string
	dest := []any{&v.ID, &v.clientID, &v.DocumentID, &v.Version, &v.FileName, &v.MimeType, &v.FileSize,
		&v.storageKey, &v.ChecksumSHA256, &v.Note, &uploaderID, &uploaderName, &v.CreatedAt, &v.DetectedFormat,
		&v.TextStatus, &v.TextFailure, &v.textAttempt, &v.PageCount, &v.OCRApplied, &v.OCREngine,
		&v.OCRConfidence, &v.ExtractorVersion, &v.ProcessedAt, &warnings, &v.ContentPurgedAt}
	if err := row.Scan(dest...); err != nil {
		return err
	}
	v.UploadedBy = userRef(uploaderID, uploaderName)
	v.Warnings = []string{}
	if warnings != "" {
		_ = json.Unmarshal([]byte(warnings), &v.Warnings)
	}
	return nil
}

func userRef(id *uuid.UUID, name *string) *UserRef {
	if id == nil {
		return nil
	}
	ref := &UserRef{ID: *id}
	if name != nil {
		ref.FullName = *name
	}
	return ref
}

const documentColumns = `d.id, d.client_id, cl.legal_name, d.company_id, co.legal_name, d.doc_type, d.title, d.notes,
	d.issued_at, d.reference_date, d.financial_account_id, fa.display_name, d.transaction_id, d.current_version,
	d.retention_basis, d.purged_at, d.purge_reason, d.uploaded_by, du.full_name, d.created_at, d.updated_at,
	(SELECT count(*) FROM ` + contractRefs + ` r),
	(SELECT coalesce(bool_or(r.status IN ('active', 'suspended') OR coalesce(r.terminated_at, r.effective_to) IS NULL), false)
	   FROM ` + contractRefs + ` r),
	(SELECT max(coalesce(r.terminated_at, r.effective_to)) FROM ` + contractRefs + ` r),
	` + activeLink + `,
	(SELECT count(*) FILTER (WHERE e.status = 'suggested') FROM document_extractions e WHERE e.document_id = d.id),
	(SELECT count(*) FILTER (WHERE e.status = 'confirmed') FROM document_extractions e WHERE e.document_id = d.id),
	(SELECT count(*) FILTER (WHERE e.status = 'rejected') FROM document_extractions e WHERE e.document_id = d.id),
	` + versionColumns

const documentFrom = ` FROM documents d
	JOIN document_versions v ON v.document_id = d.id AND v.version = d.current_version
	LEFT JOIN users vu ON vu.id = v.uploaded_by
	LEFT JOIN users du ON du.id = d.uploaded_by
	LEFT JOIN clients cl ON cl.id = d.client_id
	LEFT JOIN companies co ON co.id = d.company_id
	LEFT JOIN financial_accounts fa ON fa.id = d.financial_account_id`

// scanDocument lê um documento com a versão corrente e calcula a retenção.
func (r *Repository) scanDocument(row pgx.Row) (*Document, error) {
	var d Document
	var issuedAt, referenceDate, contractEnd *time.Time
	var uploaderID *uuid.UUID
	var uploaderName *string
	var basis string
	var contractCount int
	var contractOpen, linked bool
	current := &Version{}
	err := scanVersionInto(pgxRowFunc(func(dest ...any) error {
		head := []any{&d.ID, &d.ClientID, &d.ClientName, &d.CompanyID, &d.CompanyName, &d.DocType, &d.Title, &d.Notes,
			&issuedAt, &referenceDate, &d.FinancialAccountID, &d.FinancialAccountName, &d.TransactionID,
			&d.CurrentVersion, &basis, &d.PurgedAt, &d.PurgeReason, &uploaderID, &uploaderName, &d.CreatedAt,
			&d.UpdatedAt, &contractCount, &contractOpen, &contractEnd, &linked,
			&d.ExtractionCounts.Suggested, &d.ExtractionCounts.Confirmed, &d.ExtractionCounts.Rejected}
		return row.Scan(append(head, dest...)...)
	}), current)
	if err != nil {
		return nil, err
	}
	d.IssuedAt, d.ReferenceDate = formatDate(issuedAt), formatDate(referenceDate)
	d.UploadedBy = userRef(uploaderID, uploaderName)
	d.Current = current
	anchor := referenceDate
	if anchor == nil {
		anchor = issuedAt
	}
	d.Retention = r.policy.evaluate(retentionInput{
		basis: basis, anchor: anchor, contractCount: contractCount, contractOpen: contractOpen,
		contractEnd: contractEnd, activeLink: linked, purged: d.PurgedAt != nil,
	}, civilToday())
	return &d, nil
}

// pgxRowFunc adapta uma função a pgx.Row, para compor leituras que compartilham colunas.
type pgxRowFunc func(dest ...any) error

func (f pgxRowFunc) Scan(dest ...any) error { return f(dest...) }

// civilToday é a data civil corrente no fuso da instância.
func civilToday() time.Time {
	now := time.Now().In(txfilter.Location())
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

// Repository concentra o acesso às tabelas de documentos, sempre sob o escopo do chamador.
type Repository struct {
	database *db.DB
	policy   RetentionPolicy
}

// NewRepository cria o repositório com os prazos de retenção da configuração.
func NewRepository(database *db.DB, policy RetentionPolicy) *Repository {
	return &Repository{database: database, policy: policy.withDefaults()}
}

func (r *Repository) getDocument(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Document, error) {
	d, err := r.scanDocument(tx.QueryRow(ctx, `SELECT `+documentColumns+documentFrom+` WHERE d.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

// lockDocument trava a linha do documento e devolve cliente, versão corrente e estado de expurgo.
func lockDocument(ctx context.Context, tx pgx.Tx, id uuid.UUID) (clientID uuid.UUID, current int, purged bool, err error) {
	err = tx.QueryRow(ctx,
		`SELECT client_id, current_version, purged_at IS NOT NULL FROM documents WHERE id = $1 FOR UPDATE`, id).
		Scan(&clientID, &current, &purged)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func listVersions(ctx context.Context, tx pgx.Tx, documentID uuid.UUID) ([]Version, error) {
	rows, err := tx.Query(ctx,
		`SELECT `+versionColumns+versionFrom+` WHERE v.document_id = $1 ORDER BY v.version DESC`, documentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		var v Version
		if err := scanVersionInto(rows, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// getVersion devolve a versão pedida do documento; number zero significa a corrente.
func getVersion(ctx context.Context, tx pgx.Tx, documentID uuid.UUID, number int, lock bool) (*Version, error) {
	query := `SELECT ` + versionColumns + versionFrom + ` WHERE v.document_id = $1
		AND v.version = CASE WHEN $2 = 0 THEN (SELECT current_version FROM documents WHERE id = $1) ELSE $2 END`
	if lock {
		query += ` FOR UPDATE OF v`
	}
	var v Version
	err := scanVersionInto(tx.QueryRow(ctx, query, documentID, number), &v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func getVersionByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*Version, error) {
	query := `SELECT ` + versionColumns + versionFrom + ` WHERE v.id = $1`
	if lock {
		query += ` FOR UPDATE OF v`
	}
	var v Version
	err := scanVersionInto(tx.QueryRow(ctx, query, id), &v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func listContractRefs(ctx context.Context, tx pgx.Tx, documentID uuid.UUID) ([]ContractRef, error) {
	rows, err := tx.Query(ctx,
		`SELECT r.id, r.title, r.counterparty_name, r.status, r.role FROM documents d, LATERAL `+contractRefs+` r
		 WHERE d.id = $1 ORDER BY r.title, r.id, r.role`, documentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ContractRef{}
	for rows.Next() {
		var c ContractRef
		if err := rows.Scan(&c.ID, &c.Title, &c.CounterpartyName, &c.Status, &c.Role); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type listCursor struct {
	At time.Time `json:"t"`
	ID uuid.UUID `json:"id"`
}

func encodeCursor(at time.Time, id uuid.UUID) string {
	raw, _ := json.Marshal(listCursor{At: at.UTC(), ID: id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(value string) (*listCursor, error) {
	if value == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, errInvalidCursor
	}
	var cur listCursor
	if err := json.Unmarshal(raw, &cur); err != nil || cur.At.IsZero() || cur.ID == uuid.Nil {
		return nil, errInvalidCursor
	}
	return &cur, nil
}

func likePattern(term string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + replacer.Replace(term) + "%"
}

// List devolve a página de documentos e o cursor da seguinte (vazio quando não há mais).
func (r *Repository) List(ctx context.Context, scope db.Scope, f ListFilter) ([]Document, string, error) {
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, "", err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)

	var args []any
	arg := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	conds := []string{}
	if f.ClientID != nil {
		conds = append(conds, "d.client_id = "+arg(*f.ClientID))
	}
	if f.CompanyID != nil {
		conds = append(conds, "d.company_id = "+arg(*f.CompanyID))
	}
	if f.FinancialAccountID != nil {
		conds = append(conds, "d.financial_account_id = "+arg(*f.FinancialAccountID))
	}
	if f.TransactionID != nil {
		conds = append(conds, "d.transaction_id = "+arg(*f.TransactionID))
	}
	if f.ContractID != nil {
		conds = append(conds, "EXISTS (SELECT 1 FROM "+contractRefs+" r WHERE r.id = "+arg(*f.ContractID)+")")
	}
	if f.DocType != "" {
		conds = append(conds, "d.doc_type = "+arg(f.DocType))
	}
	if f.TextStatus != "" {
		conds = append(conds, "v.text_status = "+arg(f.TextStatus))
	}
	if term := strings.TrimSpace(f.Query); term != "" {
		p := arg(likePattern(term))
		clause := "d.title ILIKE " + p + " OR d.notes ILIKE " + p +
			" OR EXISTS (SELECT 1 FROM document_versions qv WHERE qv.document_id = d.id AND qv.file_name ILIKE " + p + ")"
		if f.InText {
			clause += " OR EXISTS (SELECT 1 FROM document_pages qp WHERE qp.document_version_id = v.id AND qp.text ILIKE " + p + ")"
		}
		conds = append(conds, "("+clause+")")
	}
	if f.PendingExtractions {
		conds = append(conds, "EXISTS (SELECT 1 FROM document_extractions pe WHERE pe.document_id = d.id AND pe.status = 'suggested')")
	}
	switch f.Retention {
	case "purged":
		conds = append(conds, "d.purged_at IS NOT NULL")
	case "expired":
		conds = append(conds, "d.purged_at IS NULL AND "+r.policy.expiredSQL(arg))
	}
	if cur != nil {
		conds = append(conds, "(d.created_at, d.id) < ("+arg(cur.At)+", "+arg(cur.ID)+")")
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	query := `SELECT ` + documentColumns + documentFrom + where +
		` ORDER BY d.created_at DESC, d.id DESC LIMIT ` + arg(limit+1)

	out := make([]Document, 0, limit)
	err = r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := r.scanDocument(rows)
			if err != nil {
				return err
			}
			out = append(out, *d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	return out, next, nil
}

const extractionColumns = `e.id, e.client_id, e.document_id, e.document_version_id, v.version, e.page_number,
	e.char_start, e.char_end, e.excerpt, e.matched_text, e.excerpt_located, e.kind, e.value_amount::text,
	e.value_currency, e.value_rate::text, e.value_quantity, e.value_date, e.unit, e.extraction_method,
	e.extractor_version, e.confidence::text, e.from_ocr, e.status, e.reviewed_by, ru.full_name, e.reviewed_at,
	e.review_note, e.ocr_confirmed, e.created_by, cu.full_name, e.created_at,
	EXISTS (SELECT 1 FROM contract_clauses cc WHERE cc.extraction_id = e.id)`

const extractionFrom = ` FROM document_extractions e
	JOIN document_versions v ON v.id = e.document_version_id
	LEFT JOIN users ru ON ru.id = e.reviewed_by
	LEFT JOIN users cu ON cu.id = e.created_by`

func scanExtraction(row pgx.Row) (*Extraction, error) {
	var e Extraction
	var reviewerID, creatorID *uuid.UUID
	var reviewerName, creatorName *string
	var valueDate *time.Time
	err := row.Scan(&e.ID, &e.clientID, &e.DocumentID, &e.DocumentVersionID, &e.Version, &e.PageNumber,
		&e.CharStart, &e.CharEnd, &e.Excerpt, &e.MatchedText, &e.ExcerptLocated, &e.Kind, &e.ValueAmount,
		&e.ValueCurrency, &e.ValueRate, &e.ValueQuantity, &valueDate, &e.Unit, &e.ExtractionMethod,
		&e.ExtractorVersion, &e.Confidence, &e.FromOCR, &e.Status, &reviewerID, &reviewerName, &e.ReviewedAt,
		&e.ReviewNote, &e.OCRConfirmed, &creatorID, &creatorName, &e.CreatedAt, &e.InUse)
	if err != nil {
		return nil, err
	}
	e.ValueDate = formatDate(valueDate)
	e.ReviewedBy = userRef(reviewerID, reviewerName)
	e.CreatedBy = userRef(creatorID, creatorName)
	return &e, nil
}

func getExtraction(ctx context.Context, tx pgx.Tx, documentID, id uuid.UUID, lock bool) (*Extraction, error) {
	query := `SELECT ` + extractionColumns + extractionFrom + ` WHERE e.id = $1 AND e.document_id = $2`
	if lock {
		query += ` FOR UPDATE OF e`
	}
	e, err := scanExtraction(tx.QueryRow(ctx, query, id, documentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return e, err
}

// ExtractionFilter restringe a lista de extrações de um documento.
type ExtractionFilter struct {
	// Version zero significa todas as versões.
	Version int
	Status  string
	Kind    string
}

func listExtractions(ctx context.Context, tx pgx.Tx, documentID uuid.UUID, f ExtractionFilter) ([]Extraction, error) {
	args := []any{documentID}
	query := `SELECT ` + extractionColumns + extractionFrom + ` WHERE e.document_id = $1`
	if f.Version > 0 {
		args = append(args, f.Version)
		query += fmt.Sprintf(` AND v.version = $%d`, len(args))
	}
	if f.Status != "" {
		args = append(args, f.Status)
		query += fmt.Sprintf(` AND e.status = $%d`, len(args))
	}
	if f.Kind != "" {
		args = append(args, f.Kind)
		query += fmt.Sprintf(` AND e.kind = $%d`, len(args))
	}
	query += ` ORDER BY v.version DESC, e.page_number NULLS LAST, e.char_start NULLS LAST, e.created_at, e.id`
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Extraction{}
	for rows.Next() {
		e, err := scanExtraction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

func listPages(ctx context.Context, tx pgx.Tx, versionID uuid.UUID) ([]Page, error) {
	rows, err := tx.Query(ctx,
		`SELECT page_number, text, from_ocr, ocr_confidence::text FROM document_pages
		 WHERE document_version_id = $1 ORDER BY page_number`, versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Page{}
	for rows.Next() {
		var p Page
		if err := rows.Scan(&p.PageNumber, &p.Text, &p.FromOCR, &p.OCRConfidence); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
