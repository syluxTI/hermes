package ingestion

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
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

// Repository concentra o acesso ao banco do pipeline. Toda consulta roda em database.InScope.
type Repository struct {
	database *db.DB
}

func NewRepository(database *db.DB) *Repository {
	return &Repository{database: database}
}

// A chave "parsed" de parse_meta pode ter megabytes (leitura de PDF): fica fora da consulta padrão.
const recordColumns = `i.id, i.client_id, i.company_id, i.financial_account_id, i.target, i.file_name, i.file_size,
	i.mime_type, i.checksum_sha256::text, i.detected_format, i.status, i.row_count, i.valid_count, i.warning_count,
	i.error_count, i.duplicate_count, i.promoted_count, i.ocr_applied, i.ocr_confidence::text, i.ocr_confirmed_at,
	i.failure_reason, i.attempt, i.reprocessed_from_id, i.uploaded_by, u.full_name, i.imported_at, i.created_at,
	i.updated_at, i.storage_key, i.column_mapping::text, (i.parse_meta - 'parsed')::text`

const recordFrom = ` FROM ingestions i LEFT JOIN users u ON u.id = i.uploaded_by`

func scanRecord(row pgx.Row) (*record, error) {
	var r record
	var target string
	var uploaderID *uuid.UUID
	var uploaderName, mapping *string
	var meta string
	err := row.Scan(&r.ID, &r.ClientID, &r.CompanyID, &r.FinancialAccountID, &target, &r.FileName, &r.FileSize,
		&r.MimeType, &r.ChecksumSHA256, &r.DetectedFormat, &r.Status, &r.RowCount, &r.ValidCount, &r.WarningCount,
		&r.ErrorCount, &r.DuplicateCount, &r.PromotedCount, &r.OCRApplied, &r.OCRConfidence, &r.OCRConfirmedAt,
		&r.FailureReason, &r.Attempt, &r.ReprocessedFromID, &uploaderID, &uploaderName, &r.ImportedAt, &r.CreatedAt,
		&r.UpdatedAt, &r.storageKey, &mapping, &meta)
	if err != nil {
		return nil, err
	}
	r.Target = model.Target(target)
	if uploaderID != nil && uploaderName != nil {
		r.UploadedBy = &UserRef{ID: *uploaderID, FullName: *uploaderName}
	}
	r.CreatedAt = r.CreatedAt.UTC()
	r.UpdatedAt = r.UpdatedAt.UTC()
	r.OCRConfirmedAt = utcPtr(r.OCRConfirmedAt)
	r.ImportedAt = utcPtr(r.ImportedAt)
	if mapping != nil {
		var m model.Mapping
		if err := json.Unmarshal([]byte(*mapping), &m); err != nil {
			return nil, fmt.Errorf("mapeamento gravado ilegível: %w", err)
		}
		r.mapping = &m
	}
	if err := json.Unmarshal([]byte(meta), &r.meta); err != nil {
		return nil, fmt.Errorf("parse_meta ilegível: %w", err)
	}
	r.Warnings = r.meta.Warnings
	if r.Warnings == nil {
		r.Warnings = []string{}
	}
	r.Meta = r.meta.Meta
	if r.Meta == nil {
		r.Meta = map[string]string{}
	}
	return &r, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// getRecord lê a ingestão no escopo da transação. Com lock, a linha fica travada até o fim da
// transação: é o que serializa as transições de estado.
func getRecord(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*record, error) {
	query := `SELECT ` + recordColumns + recordFrom + ` WHERE i.id = $1`
	if lock {
		query += ` FOR UPDATE OF i`
	}
	r, err := scanRecord(tx.QueryRow(ctx, query, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

func (r *Repository) get(ctx context.Context, scope db.Scope, id uuid.UUID) (*record, error) {
	var out *record
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = getRecord(ctx, tx, id, false)
		return err
	})
	return out, err
}

// mergeMeta acrescenta ou substitui chaves de parse_meta sem tocar nas demais.
func mergeMeta(ctx context.Context, tx pgx.Tx, id uuid.UUID, patch map[string]any) error {
	body, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE ingestions SET parse_meta = parse_meta || $2::jsonb WHERE id = $1`, id, string(body))
	return err
}

func deleteUnpromotedStaging(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx,
		`DELETE FROM staging_records
		 WHERE ingestion_id = $1 AND promoted_transaction_id IS NULL AND promoted_movement_id IS NULL
		   AND promoted_entity_id IS NULL`, id)
	return err
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func isRetryableTx(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40P01" || pgErr.Code == "40001")
}

type listCursor struct {
	At time.Time `json:"at"`
	ID uuid.UUID `json:"id"`
}

type stagingCursor struct {
	Table int `json:"t"`
	Row   int `json:"r"`
}

func encodeCursor(v any) string {
	body, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(body)
}

func decodeCursor(value string, into any) error {
	body, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, into)
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > 200 {
		return 200
	}
	return limit
}

func escapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

// List pagina por (created_at, id) decrescente: a posição é uma chave, estável sob inserção.
func (r *Repository) List(ctx context.Context, scope db.Scope, f ListFilter) ([]Ingestion, *httpx.Page, error) {
	limit := clampLimit(f.Limit)
	where := []string{"true"}
	args := []any{}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if f.ClientID != nil {
		where = append(where, "i.client_id = "+arg(*f.ClientID))
	}
	if f.CompanyID != nil {
		where = append(where, "i.company_id = "+arg(*f.CompanyID))
	}
	if f.Status != "" {
		where = append(where, "i.status = "+arg(f.Status))
	}
	if f.Target != "" {
		where = append(where, "i.target = "+arg(f.Target))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, "i.file_name ILIKE "+arg("%"+escapeLike(q)+"%"))
	}
	if f.Cursor != "" {
		var cur listCursor
		if err := decodeCursor(f.Cursor, &cur); err != nil {
			return nil, nil, invalid("Cursor de paginação inválido", "cursor", "invalid_value")
		}
		where = append(where, "(i.created_at, i.id) < ("+arg(cur.At)+", "+arg(cur.ID)+")")
	}
	query := `SELECT ` + recordColumns + recordFrom + ` WHERE ` + strings.Join(where, " AND ") +
		` ORDER BY i.created_at DESC, i.id DESC LIMIT ` + strconv.Itoa(limit+1)

	out := []Ingestion{}
	page := &httpx.Page{}
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			rec, err := scanRecord(rows)
			if err != nil {
				return err
			}
			out = append(out, rec.Ingestion)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		page.HasMore = true
		page.NextCursor = encodeCursor(listCursor{At: last.CreatedAt, ID: last.ID})
	}
	return out, page, nil
}

// Staging devolve as linhas em staging na ordem do arquivo, com o resumo por situação.
func (r *Repository) Staging(ctx context.Context, scope db.Scope, id uuid.UUID, status string, limit int,
	cursor string) ([]StagingRecord, *httpx.Page, *StagingSummary, error) {
	limit = clampLimit(limit)
	args := []any{id}
	where := "ingestion_id = $1"
	if status != "" {
		args = append(args, status)
		where += " AND validation_status = $2"
	}
	if cursor != "" {
		var cur stagingCursor
		if err := decodeCursor(cursor, &cur); err != nil {
			return nil, nil, nil, invalid("Cursor de paginação inválido", "cursor", "invalid_value")
		}
		args = append(args, cur.Table, cur.Row)
		where += fmt.Sprintf(" AND (table_index, row_number) > ($%d, $%d)", len(args)-1, len(args))
	}
	out := []StagingRecord{}
	page := &httpx.Page{}
	summary := &StagingSummary{}
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := getRecord(ctx, tx, id, false)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx,
			`SELECT id, row_number, table_index, raw_payload::text, normalized::text, validation_status,
				validation_errors::text, duplicate_of_transaction_id, duplicate_of_movement_id,
				duplicate_of_entity_id, duplicate_of_row_number, promoted_transaction_id, promoted_movement_id,
				promoted_entity_type, promoted_entity_id
			 FROM staging_records WHERE `+where+`
			 ORDER BY table_index, row_number LIMIT `+strconv.Itoa(limit+1), args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var s StagingRecord
			var raw, issues string
			var normalized *string
			var dupTx, dupMov, dupEntity, proTx, proMov, proEntity *uuid.UUID
			var dupRow *int
			var proEntityType *string
			if err := rows.Scan(&s.ID, &s.RowNumber, &s.TableIndex, &raw, &normalized, &s.ValidationStatus,
				&issues, &dupTx, &dupMov, &dupEntity, &dupRow, &proTx, &proMov, &proEntityType, &proEntity); err != nil {
				rows.Close()
				return err
			}
			s.Raw = json.RawMessage(raw)
			s.Issues = json.RawMessage(issues)
			s.Normalized = json.RawMessage("null")
			if normalized != nil {
				s.Normalized = json.RawMessage(*normalized)
			}
			switch {
			case dupTx != nil:
				s.DuplicateOf = &DuplicateRef{Kind: "transaction", ID: dupTx}
			case dupMov != nil:
				s.DuplicateOf = &DuplicateRef{Kind: "movement", ID: dupMov}
			case dupEntity != nil:
				s.DuplicateOf = &DuplicateRef{Kind: entityKind(proEntityType, rec.Target), ID: dupEntity}
			case dupRow != nil:
				s.DuplicateOf = &DuplicateRef{Kind: "row", RowNumber: dupRow}
			}
			switch {
			case proTx != nil:
				s.Promoted = &PromotedRef{Kind: "transaction", ID: *proTx}
			case proMov != nil:
				s.Promoted = &PromotedRef{Kind: "movement", ID: *proMov}
			case proEntity != nil:
				s.Promoted = &PromotedRef{Kind: entityKind(proEntityType, rec.Target), ID: *proEntity}
			}
			out = append(out, s)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		counts, err := tx.Query(ctx,
			`SELECT validation_status, count(*)::int FROM staging_records WHERE ingestion_id = $1 GROUP BY 1`, id)
		if err != nil {
			return err
		}
		defer counts.Close()
		for counts.Next() {
			var name string
			var n int
			if err := counts.Scan(&name, &n); err != nil {
				return err
			}
			switch name {
			case RowValid:
				summary.Valid = n
			case RowWarning:
				summary.Warning = n
			case RowInvalid:
				summary.Invalid = n
			case RowDuplicate:
				summary.Duplicate = n
			case RowPending:
				summary.Pending = n
			}
			summary.Total += n
		}
		return counts.Err()
	})
	if err != nil {
		return nil, nil, nil, err
	}
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		page.HasMore = true
		page.NextCursor = encodeCursor(stagingCursor{Table: last.TableIndex, Row: last.RowNumber})
	}
	return out, page, summary, nil
}
