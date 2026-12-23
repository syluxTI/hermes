package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// Transaction é a transação canônica. Valores monetários são strings decimais com seis casas.
type Transaction struct {
	ID                   uuid.UUID        `json:"id"`
	ClientID             uuid.UUID        `json:"client_id"`
	CompanyID            uuid.UUID        `json:"company_id"`
	FinancialAccountID   *uuid.UUID       `json:"financial_account_id"`
	SourceKind           string           `json:"source_kind"`
	SourceSystem         string           `json:"source_system"`
	SourceRecordID       string           `json:"source_record_id"`
	RawRecordID          uuid.UUID        `json:"raw_record_id"`
	IngestionID          *uuid.UUID       `json:"ingestion_id"`
	IntegrationSyncID    *uuid.UUID       `json:"integration_sync_id"`
	Direction            string           `json:"direction"`
	Kind                 string           `json:"kind"`
	GrossAmount          string           `json:"gross_amount"`
	NetAmount            *string          `json:"net_amount"`
	FeeAmount            *string          `json:"fee_amount"`
	TaxAmount            *string          `json:"tax_amount"`
	DiscountAmount       *string          `json:"discount_amount"`
	Currency             string           `json:"currency"`
	OccurredAt           time.Time        `json:"occurred_at"`
	SettledAt            *time.Time       `json:"settled_at"`
	CompetenceDate       string           `json:"competence_date"`
	CounterpartyName     *string          `json:"counterparty_name"`
	CounterpartyTaxID    *string          `json:"counterparty_tax_id"`
	Description          string           `json:"description"`
	InstallmentNumber    *int             `json:"installment_number"`
	InstallmentTotal     *int             `json:"installment_total"`
	ExternalReference    *string          `json:"external_reference"`
	Status               string           `json:"status"`
	ReconciliationStatus string           `json:"reconciliation_status"`
	Metadata             json.RawMessage  `json:"metadata"`
	Justification        *string          `json:"justification"`
	CreatedBy            *uuid.UUID       `json:"created_by"`
	CreatedAt            time.Time        `json:"created_at"`
	UpdatedAt            time.Time        `json:"updated_at"`
	DeletedAt            *time.Time       `json:"deleted_at"`
	Company              CompanyRef       `json:"company"`
	FinancialAccount     *AccountRef      `json:"financial_account"`
	Ingestion            *IngestionDigest `json:"ingestion,omitempty"`
	// SourceSequence é a posição da linha no arquivo de origem (maior = posterior dentro da mesma
	// importação); null em lançamento que não veio de arquivo.
	SourceSequence *int64 `json:"source_sequence"`
}

// IngestionDigest resume a ingestão de origem de um registro.
type IngestionDigest struct {
	ID             uuid.UUID  `json:"id"`
	FileName       string     `json:"file_name"`
	DetectedFormat string     `json:"detected_format"`
	ImportedAt     *time.Time `json:"imported_at"`
}

// TransactionColumns é a lista de colunas de listagem, com transactions como "t",
// companies como "co" e financial_accounts (LEFT JOIN) como "fa". Use com TransactionFrom.
const TransactionColumns = `t.id, t.client_id, t.company_id, t.financial_account_id, t.source_kind, t.source_system,
	t.source_record_id, t.raw_record_id, t.ingestion_id, t.integration_sync_id, t.direction, t.kind,
	t.gross_amount::text, t.net_amount::text, t.fee_amount::text, t.tax_amount::text, t.discount_amount::text,
	t.currency::text, t.occurred_at, t.settled_at, t.competence_date::text, t.counterparty_name, t.counterparty_tax_id,
	t.description, t.installment_number, t.installment_total, t.external_reference, t.status, t.reconciliation_status,
	t.metadata::text, t.justification, t.created_by, t.created_at, t.updated_at, t.deleted_at,
	co.legal_name, fa.display_name, t.source_sequence`

// TransactionFrom é o FROM correspondente a TransactionColumns.
const TransactionFrom = `transactions t
	JOIN companies co ON co.id = t.company_id
	LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id`

// ScanTransaction lê uma linha selecionada com TransactionColumns.
func ScanTransaction(row pgx.Row) (Transaction, error) {
	var t Transaction
	var metadata string
	var accountName *string
	err := row.Scan(&t.ID, &t.ClientID, &t.CompanyID, &t.FinancialAccountID, &t.SourceKind, &t.SourceSystem,
		&t.SourceRecordID, &t.RawRecordID, &t.IngestionID, &t.IntegrationSyncID, &t.Direction, &t.Kind,
		&t.GrossAmount, &t.NetAmount, &t.FeeAmount, &t.TaxAmount, &t.DiscountAmount,
		&t.Currency, &t.OccurredAt, &t.SettledAt, &t.CompetenceDate, &t.CounterpartyName, &t.CounterpartyTaxID,
		&t.Description, &t.InstallmentNumber, &t.InstallmentTotal, &t.ExternalReference, &t.Status, &t.ReconciliationStatus,
		&metadata, &t.Justification, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt, &t.DeletedAt,
		&t.Company.LegalName, &accountName, &t.SourceSequence)
	if err != nil {
		return t, err
	}
	t.Company.ID = t.CompanyID
	t.FinancialAccount = accountRef(t.FinancialAccountID, accountName)
	t.Metadata = json.RawMessage(metadata)
	t.OccurredAt = t.OccurredAt.UTC()
	t.SettledAt = utcPtr(t.SettledAt)
	t.CreatedAt = t.CreatedAt.UTC()
	t.UpdatedAt = t.UpdatedAt.UTC()
	t.DeletedAt = utcPtr(t.DeletedAt)
	return t, nil
}

// Ordenações aceitas na listagem de transações.
var TransactionSorts = []string{"-occurred_at", "occurred_at", "-gross_amount", "gross_amount",
	"-competence_date", "competence_date"}

// DefaultTransactionSort é a ordenação usada quando nenhuma é informada.
const DefaultTransactionSort = "-occurred_at"

type sortSpec struct {
	column string
	cast   string
	desc   bool
}

func transactionSort(sort string) (sortSpec, bool) {
	spec := sortSpec{}
	name := sort
	if len(name) > 0 && name[0] == '-' {
		spec.desc = true
		name = name[1:]
	}
	switch name {
	case "occurred_at":
		spec.column, spec.cast = "t.occurred_at", "timestamptz"
	case "gross_amount":
		spec.column, spec.cast = "t.gross_amount", "numeric"
	case "competence_date":
		spec.column, spec.cast = "t.competence_date", "date"
	default:
		return spec, false
	}
	return spec, true
}

func transactionCursorValue(t Transaction, sort string) string {
	switch sort {
	case "gross_amount", "-gross_amount":
		return t.GrossAmount
	case "competence_date", "-competence_date":
		return t.CompetenceDate
	default:
		return timeCursorValue(t.OccurredAt)
	}
}

func validTransactionCursor(c *cursor, spec sortSpec) bool {
	switch spec.cast {
	case "numeric":
		_, ok := parseAmount(c.Value)
		return ok
	case "date":
		return validDateCursor(c.Value)
	default:
		return validTimeCursor(c.Value)
	}
}

// Repository lê e grava o núcleo financeiro, sempre dentro do escopo de clientes informado.
type Repository struct {
	database *db.DB
}

func NewRepository(database *db.DB) *Repository {
	return &Repository{database: database}
}

// ListTransactions devolve uma página de transações. A paginação é por keyset sobre
// (chave de ordenação, sequência de origem, id): inserções durante o percurso não repetem nem
// omitem registros, e lançamentos com a mesma chave (mesmo instante, em arquivo com data sem hora)
// saem na ordem do arquivo de origem.
func (r *Repository) ListTransactions(ctx context.Context, scope db.Scope, filter txfilter.Filter,
	sort string, limit int, cursorToken string) ([]Transaction, Page, error) {
	out := []Transaction{}
	var page Page
	if sort == "" {
		sort = DefaultTransactionSort
	}
	spec, ok := transactionSort(sort)
	if !ok {
		return out, page, invalid("Ordenação inválida", FieldError{Field: "sort", Code: "invalid_value"})
	}
	cur, err := decodeCursor(cursorToken, sort)
	if err != nil {
		return out, page, err
	}
	if cur != nil && (!validTransactionCursor(cur, spec) || cur.Seq == nil) {
		return out, page, ErrInvalidCursor
	}

	where, args := filter.Where("t", 1)
	direction, comparator := "ASC", ">"
	if spec.desc {
		direction, comparator = "DESC", "<"
	}
	if cur != nil {
		args = append(args, cur.Value, *cur.Seq, cur.ID)
		// A primeira condição é redundante com a comparação de linha e existe só pelo plano: sob RLS,
		// o COALESCE impede que a comparação de linha vire condição de índice, e sem este limite
		// cada página relê o índice desde o começo (custo proporcional à profundidade).
		where += fmt.Sprintf(" AND %s %s= $%d::%s AND (%s, COALESCE(t.source_sequence, 0), t.id) %s ($%d::%s, $%d::bigint, $%d::uuid)",
			spec.column, comparator, len(args)-2, spec.cast,
			spec.column, comparator, len(args)-2, spec.cast, len(args)-1, len(args))
	}
	args = append(args, limit+1)
	query := `SELECT ` + TransactionColumns + ` FROM ` + TransactionFrom + ` WHERE ` + where +
		fmt.Sprintf(` ORDER BY %s %s, COALESCE(t.source_sequence, 0) %s, t.id %s LIMIT $%d`,
			spec.column, direction, direction, direction, len(args))

	err = r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := ScanTransaction(rows)
			if err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	if err != nil {
		return []Transaction{}, page, err
	}
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		page = Page{HasMore: true, NextCursor: encodeSequenceCursor(sort, transactionCursorValue(last, sort),
			last.SourceSequence, last.ID)}
	}
	return out, page, nil
}

// DirectionTotals soma um sentido (entrada ou saída) em uma moeda.
// Cada componente anulável traz a contagem de registros em que o valor é conhecido;
// sem nenhum valor conhecido, a soma é null.
type DirectionTotals struct {
	Count               int64   `json:"count"`
	GrossAmount         string  `json:"gross_amount"`
	NetAmount           *string `json:"net_amount"`
	NetAmountKnown      int64   `json:"net_amount_known_count"`
	FeeAmount           *string `json:"fee_amount"`
	FeeAmountKnown      int64   `json:"fee_amount_known_count"`
	TaxAmount           *string `json:"tax_amount"`
	TaxAmountKnown      int64   `json:"tax_amount_known_count"`
	DiscountAmount      *string `json:"discount_amount"`
	DiscountAmountKnown int64   `json:"discount_amount_known_count"`
}

// CurrencyTotals agrupa os totais de uma moeda. Moedas diferentes nunca são somadas.
type CurrencyTotals struct {
	Currency string           `json:"currency"`
	Count    int64            `json:"count"`
	Inflow   *DirectionTotals `json:"inflow"`
	Outflow  *DirectionTotals `json:"outflow"`
}

// TransactionSummary é o resumo de um conjunto filtrado de transações.
type TransactionSummary struct {
	Count  int64            `json:"count"`
	Totals []CurrencyTotals `json:"totals"`
}

// SummarizeTransactions soma em SQL, com NUMERIC, por moeda e sentido.
func (r *Repository) SummarizeTransactions(ctx context.Context, scope db.Scope, filter txfilter.Filter) (TransactionSummary, error) {
	summary := TransactionSummary{Totals: []CurrencyTotals{}}
	where, args := filter.Where("t", 1)
	query := `SELECT t.currency::text, t.direction, count(*),
			sum(t.gross_amount)::numeric(40,6)::text,
			sum(t.net_amount)::numeric(40,6)::text, count(t.net_amount),
			sum(t.fee_amount)::numeric(40,6)::text, count(t.fee_amount),
			sum(t.tax_amount)::numeric(40,6)::text, count(t.tax_amount),
			sum(t.discount_amount)::numeric(40,6)::text, count(t.discount_amount)
		FROM transactions t WHERE ` + where + `
		GROUP BY t.currency, t.direction ORDER BY t.currency, t.direction`
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var currency, direction string
			var d DirectionTotals
			if err := rows.Scan(&currency, &direction, &d.Count, &d.GrossAmount,
				&d.NetAmount, &d.NetAmountKnown, &d.FeeAmount, &d.FeeAmountKnown,
				&d.TaxAmount, &d.TaxAmountKnown, &d.DiscountAmount, &d.DiscountAmountKnown); err != nil {
				return err
			}
			if n := len(summary.Totals); n == 0 || summary.Totals[n-1].Currency != currency {
				summary.Totals = append(summary.Totals, CurrencyTotals{Currency: currency})
			}
			entry := &summary.Totals[len(summary.Totals)-1]
			entry.Count += d.Count
			summary.Count += d.Count
			totals := d
			if direction == "inflow" {
				entry.Inflow = &totals
			} else {
				entry.Outflow = &totals
			}
		}
		return rows.Err()
	})
	if err != nil {
		return TransactionSummary{Totals: []CurrencyTotals{}}, err
	}
	return summary, nil
}

func getTransaction(ctx context.Context, tx pgx.Tx, id uuid.UUID, includeDeleted bool) (Transaction, error) {
	query := `SELECT ` + TransactionColumns + ` FROM ` + TransactionFrom + ` WHERE t.id = $1`
	if !includeDeleted {
		query += ` AND t.deleted_at IS NULL`
	}
	t, err := ScanTransaction(tx.QueryRow(ctx, query, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func getIngestionDigest(ctx context.Context, tx pgx.Tx, id *uuid.UUID) (*IngestionDigest, error) {
	if id == nil {
		return nil, nil
	}
	var d IngestionDigest
	err := tx.QueryRow(ctx,
		`SELECT id, file_name, detected_format, imported_at FROM ingestions WHERE id = $1`, *id).
		Scan(&d.ID, &d.FileName, &d.DetectedFormat, &d.ImportedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.ImportedAt = utcPtr(d.ImportedAt)
	return &d, nil
}

// GetTransaction devolve a transação com empresa, conta e ingestão resumida.
func (r *Repository) GetTransaction(ctx context.Context, scope db.Scope, id uuid.UUID) (*Transaction, error) {
	var out *Transaction
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		t, err := getTransaction(ctx, tx, id, false)
		if err != nil {
			return err
		}
		if t.Ingestion, err = getIngestionDigest(ctx, tx, t.IngestionID); err != nil {
			return err
		}
		out = &t
		return nil
	})
	return out, err
}

// PaymentFee é uma taxa cobrada sobre uma transação.
// expected_* nulo significa "sem base documental localizada" (expected_source = "none").
type PaymentFee struct {
	ID               uuid.UUID `json:"id"`
	ClientID         uuid.UUID `json:"client_id"`
	TransactionID    uuid.UUID `json:"transaction_id"`
	FeeType          string    `json:"fee_type"`
	ChargedAmount    string    `json:"charged_amount"`
	ChargedRate      *string   `json:"charged_rate"`
	ExpectedAmount   *string   `json:"expected_amount"`
	ExpectedRate     *string   `json:"expected_rate"`
	ExpectedSource   string    `json:"expected_source"`
	DifferenceAmount *string   `json:"difference_amount"`
	Currency         string    `json:"currency"`
	ProviderKey      string    `json:"provider_key"`
	RawRecordID      uuid.UUID `json:"raw_record_id"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

const paymentFeeColumns = `pf.id, pf.client_id, pf.transaction_id, pf.fee_type, pf.charged_amount::text,
	pf.charged_rate::text, pf.expected_amount::text, pf.expected_rate::text, pf.expected_source,
	pf.difference_amount::text, pf.currency::text, pf.provider_key, pf.raw_record_id, pf.created_at, pf.updated_at`

func scanPaymentFee(row pgx.Row, extra ...any) (PaymentFee, error) {
	var f PaymentFee
	dest := append([]any{&f.ID, &f.ClientID, &f.TransactionID, &f.FeeType, &f.ChargedAmount,
		&f.ChargedRate, &f.ExpectedAmount, &f.ExpectedRate, &f.ExpectedSource,
		&f.DifferenceAmount, &f.Currency, &f.ProviderKey, &f.RawRecordID, &f.CreatedAt, &f.UpdatedAt}, extra...)
	if err := row.Scan(dest...); err != nil {
		return f, err
	}
	f.CreatedAt = f.CreatedAt.UTC()
	f.UpdatedAt = f.UpdatedAt.UTC()
	return f, nil
}

// TransactionFees devolve as taxas de uma transação.
func (r *Repository) TransactionFees(ctx context.Context, scope db.Scope, id uuid.UUID) ([]PaymentFee, error) {
	out := []PaymentFee{}
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if err := transactionExists(ctx, tx, id); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+paymentFeeColumns+` FROM payment_fees pf
			WHERE pf.transaction_id = $1 ORDER BY pf.created_at, pf.id`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			f, err := scanPaymentFee(rows)
			if err != nil {
				return err
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	if err != nil {
		return []PaymentFee{}, err
	}
	return out, nil
}

func transactionExists(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var found bool
	err := tx.QueryRow(ctx,
		`SELECT true FROM transactions WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// ActorRef identifica quem executou um evento.
type ActorRef struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
}

// TimelineEvent é um evento que tocou a transação.
type TimelineEvent struct {
	ID         *uuid.UUID      `json:"id"`
	Source     string          `json:"source"`
	Action     string          `json:"action"`
	ActorType  string          `json:"actor_type"`
	Actor      *ActorRef       `json:"actor"`
	OccurredAt time.Time       `json:"occurred_at"`
	Before     json.RawMessage `json:"before"`
	After      json.RawMessage `json:"after"`
	RequestID  *string         `json:"request_id"`
}

func rawOrNull(text *string) json.RawMessage {
	if text == nil {
		return json.RawMessage("null")
	}
	return json.RawMessage(*text)
}

func actorRef(id *uuid.UUID, name *string) *ActorRef {
	if id == nil || name == nil {
		return nil
	}
	return &ActorRef{ID: *id, FullName: *name}
}

// TransactionTimeline devolve, em ordem cronológica, a importação de origem e os eventos da trilha.
func (r *Repository) TransactionTimeline(ctx context.Context, scope db.Scope, id uuid.UUID) ([]TimelineEvent, error) {
	out := []TimelineEvent{}
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var ingestionID *uuid.UUID
		err := tx.QueryRow(ctx,
			`SELECT ingestion_id FROM transactions WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&ingestionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if ingestionID != nil {
			var e TimelineEvent
			var importedAt *time.Time
			var actorID *uuid.UUID
			var actorName *string
			var after string
			err := tx.QueryRow(ctx,
				`SELECT i.imported_at, i.imported_by, u.full_name,
					jsonb_build_object('ingestion_id', i.id, 'file_name', i.file_name,
						'detected_format', i.detected_format, 'checksum_sha256', i.checksum_sha256)::text
				 FROM ingestions i LEFT JOIN users u ON u.id = i.imported_by WHERE i.id = $1`, *ingestionID).
				Scan(&importedAt, &actorID, &actorName, &after)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if err == nil && importedAt != nil {
				e.Source = "ingestion"
				e.Action = "ingestion.imported"
				e.ActorType = "user"
				if actorID == nil {
					e.ActorType = "system"
				}
				e.Actor = actorRef(actorID, actorName)
				e.OccurredAt = importedAt.UTC()
				e.Before = json.RawMessage("null")
				e.After = json.RawMessage(after)
				out = append(out, e)
			}
		}
		rows, err := tx.Query(ctx,
			`SELECT a.id, a.action, a.actor_type, a.actor_user_id, u.full_name, a.occurred_at,
				a.before::text, a.after::text, a.request_id
			 FROM activity_logs a LEFT JOIN users u ON u.id = a.actor_user_id
			 WHERE a.entity_type = 'transaction' AND a.entity_id = $1
			 ORDER BY a.occurred_at, a.id`, id.String())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e TimelineEvent
			var logID uuid.UUID
			var actorID *uuid.UUID
			var actorName, before, after *string
			if err := rows.Scan(&logID, &e.Action, &e.ActorType, &actorID, &actorName, &e.OccurredAt,
				&before, &after, &e.RequestID); err != nil {
				return err
			}
			e.ID = &logID
			e.Source = "activity_log"
			e.Actor = actorRef(actorID, actorName)
			e.OccurredAt = e.OccurredAt.UTC()
			e.Before = rawOrNull(before)
			e.After = rawOrNull(after)
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return []TimelineEvent{}, err
	}
	sortTimeline(out)
	return out, nil
}

func sortTimeline(events []TimelineEvent) {
	// Inserção estável: a lista é pequena e já vem quase ordenada.
	for i := 1; i < len(events); i++ {
		for j := i; j > 0 && events[j].OccurredAt.Before(events[j-1].OccurredAt); j-- {
			events[j], events[j-1] = events[j-1], events[j]
		}
	}
}
