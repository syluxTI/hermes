package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// RawRecord é o registro bruto imutável que originou um dado do núcleo.
type RawRecord struct {
	ID          uuid.UUID       `json:"id"`
	SourceKind  string          `json:"source_kind"`
	ProviderKey string          `json:"provider_key"`
	RecordType  string          `json:"record_type"`
	ExternalID  *string         `json:"external_id"`
	Payload     json.RawMessage `json:"payload"`
	PayloadHash string          `json:"payload_hash"`
	FetchedAt   time.Time       `json:"fetched_at"`
}

// SourceIngestion descreve o arquivo de onde o registro bruto veio.
type SourceIngestion struct {
	ID             uuid.UUID  `json:"id"`
	FileName       string     `json:"file_name"`
	ChecksumSHA256 string     `json:"checksum_sha256"`
	DetectedFormat string     `json:"detected_format"`
	ImportedAt     *time.Time `json:"imported_at"`
	RowNumber      *int       `json:"row_number"`
	TableIndex     *int       `json:"table_index"`
}

// Valores de Source.Integrity.
const (
	IntegrityVerified = "verified"
	IntegrityMismatch = "mismatch"
)

// Source é a prova de origem de uma transação ou movimentação (BR-010).
type Source struct {
	RawRecord RawRecord        `json:"raw_record"`
	Ingestion *SourceIngestion `json:"ingestion"`
	// Integrity compara o hash gravado com o SHA-256 recalculado do payload como está armazenado.
	Integrity string `json:"integrity"`
	// IntegrityMethod diz qual serialização fechou com o hash gravado; null quando nenhuma fechou.
	IntegrityMethod *string `json:"integrity_method"`
	ComputedHash    string  `json:"computed_hash"`
}

// verifyPayload recalcula o SHA-256 do payload armazenado.
//
// JSONB não guarda os bytes originais, então o hash é conferido sobre formas determinísticas
// do conteúdo armazenado: o JSON canônico (chaves ordenadas, sem espaços), com e sem escape
// de HTML, e o texto que o PostgreSQL devolve para a coluna.
func verifyPayload(storedText string, storedHash string) (integrity string, method *string, computed string) {
	type candidate struct {
		name string
		data []byte
	}
	var candidates []candidate
	if canonical, err := canonicalJSON([]byte(storedText), true); err == nil {
		candidates = append(candidates, candidate{"canonical_json", canonical})
	}
	if canonical, err := canonicalJSON([]byte(storedText), false); err == nil {
		candidates = append(candidates, candidate{"canonical_json_unescaped", canonical})
	}
	candidates = append(candidates, candidate{"stored_text", []byte(storedText)})

	for i, c := range candidates {
		hash := sha256Hex(c.data)
		if i == 0 {
			computed = hash
		}
		if hash == storedHash {
			name := c.name
			return IntegrityVerified, &name, hash
		}
	}
	return IntegrityMismatch, nil, computed
}

func loadSource(ctx context.Context, tx pgx.Tx, rawRecordID uuid.UUID) (*Source, error) {
	var s Source
	var payload string
	var ingestionID *uuid.UUID
	err := tx.QueryRow(ctx,
		`SELECT id, source_kind, provider_key, record_type, external_id, payload::text,
			payload_hash::text, fetched_at, ingestion_id
		 FROM raw_records WHERE id = $1`, rawRecordID).
		Scan(&s.RawRecord.ID, &s.RawRecord.SourceKind, &s.RawRecord.ProviderKey, &s.RawRecord.RecordType,
			&s.RawRecord.ExternalID, &payload, &s.RawRecord.PayloadHash, &s.RawRecord.FetchedAt, &ingestionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.RawRecord.Payload = json.RawMessage(payload)
	s.RawRecord.FetchedAt = s.RawRecord.FetchedAt.UTC()
	s.Integrity, s.IntegrityMethod, s.ComputedHash = verifyPayload(payload, s.RawRecord.PayloadHash)

	if ingestionID != nil {
		var ing SourceIngestion
		err := tx.QueryRow(ctx,
			`SELECT id, file_name, checksum_sha256::text, detected_format, imported_at
			 FROM ingestions WHERE id = $1`, *ingestionID).
			Scan(&ing.ID, &ing.FileName, &ing.ChecksumSHA256, &ing.DetectedFormat, &ing.ImportedAt)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			ing.ImportedAt = utcPtr(ing.ImportedAt)
			err := tx.QueryRow(ctx,
				`SELECT row_number, table_index FROM staging_records
				 WHERE raw_record_id = $1 ORDER BY attempt DESC, row_number LIMIT 1`, rawRecordID).
				Scan(&ing.RowNumber, &ing.TableIndex)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
			s.Ingestion = &ing
		}
	}
	return &s, nil
}

// TransactionSource devolve a prova de origem da transação.
func (r *Repository) TransactionSource(ctx context.Context, scope db.Scope, id uuid.UUID) (*Source, error) {
	var out *Source
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var rawID uuid.UUID
		err := tx.QueryRow(ctx,
			`SELECT raw_record_id FROM transactions WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&rawID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out, err = loadSource(ctx, tx, rawID)
		return err
	})
	return out, err
}

// MovementSource devolve a prova de origem da movimentação.
func (r *Repository) MovementSource(ctx context.Context, scope db.Scope, id uuid.UUID) (*Source, error) {
	var out *Source
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var rawID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT raw_record_id FROM financial_movements WHERE id = $1`, id).Scan(&rawID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out, err = loadSource(ctx, tx, rawID)
		return err
	})
	return out, err
}
