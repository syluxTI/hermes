package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// Movement é a linha canônica de extrato. amount é magnitude; o sentido está em direction.
// balance_after tem sinal e é null quando o extrato não informa saldo.
type Movement struct {
	ID                 uuid.UUID       `json:"id"`
	ClientID           uuid.UUID       `json:"client_id"`
	CompanyID          uuid.UUID       `json:"company_id"`
	BankStatementID    *uuid.UUID      `json:"bank_statement_id"`
	FinancialAccountID uuid.UUID       `json:"financial_account_id"`
	TransactionID      *uuid.UUID      `json:"transaction_id"`
	SourceKind         string          `json:"source_kind"`
	SourceSystem       string          `json:"source_system"`
	SourceRecordID     string          `json:"source_record_id"`
	IngestionID        *uuid.UUID      `json:"ingestion_id"`
	IntegrationSyncID  *uuid.UUID      `json:"integration_sync_id"`
	Direction          string          `json:"direction"`
	MovementType       *string         `json:"movement_type"`
	Amount             string          `json:"amount"`
	Currency           string          `json:"currency"`
	BalanceAfter       *string         `json:"balance_after"`
	OccurredAt         time.Time       `json:"occurred_at"`
	Description        string          `json:"description"`
	DocumentNumber     *string         `json:"document_number"`
	CounterpartyName   *string         `json:"counterparty_name"`
	CounterpartyTaxID  *string         `json:"counterparty_tax_id"`
	Metadata           json.RawMessage `json:"metadata"`
	RawRecordID        uuid.UUID       `json:"raw_record_id"`
	// SourceSequence é a posição da linha no arquivo de origem (maior = posterior dentro da mesma
	// importação); null em lançamento que não veio de arquivo.
	SourceSequence   *int64      `json:"source_sequence"`
	CreatedAt        time.Time   `json:"created_at"`
	UpdatedAt        time.Time   `json:"updated_at"`
	Company          CompanyRef  `json:"company"`
	FinancialAccount *AccountRef `json:"financial_account"`
}

const movementColumns = `m.id, m.client_id, m.company_id, m.bank_statement_id, m.financial_account_id, m.transaction_id,
	m.source_kind, m.source_system, m.source_record_id, m.ingestion_id, m.integration_sync_id, m.direction,
	m.movement_type, m.amount::text, m.currency::text, m.balance_after::text, m.occurred_at, m.description,
	m.document_number, m.counterparty_name, m.counterparty_tax_id, m.metadata::text, m.raw_record_id,
	m.created_at, m.updated_at, co.legal_name, fa.display_name, m.source_sequence`

const movementFrom = `financial_movements m
	JOIN companies co ON co.id = m.company_id
	LEFT JOIN financial_accounts fa ON fa.id = m.financial_account_id`

func scanMovement(row pgx.Row) (Movement, error) {
	var m Movement
	var metadata string
	var accountName *string
	err := row.Scan(&m.ID, &m.ClientID, &m.CompanyID, &m.BankStatementID, &m.FinancialAccountID, &m.TransactionID,
		&m.SourceKind, &m.SourceSystem, &m.SourceRecordID, &m.IngestionID, &m.IntegrationSyncID, &m.Direction,
		&m.MovementType, &m.Amount, &m.Currency, &m.BalanceAfter, &m.OccurredAt, &m.Description,
		&m.DocumentNumber, &m.CounterpartyName, &m.CounterpartyTaxID, &metadata, &m.RawRecordID,
		&m.CreatedAt, &m.UpdatedAt, &m.Company.LegalName, &accountName, &m.SourceSequence)
	if err != nil {
		return m, err
	}
	m.Company.ID = m.CompanyID
	m.FinancialAccount = accountRef(&m.FinancialAccountID, accountName)
	m.Metadata = json.RawMessage(metadata)
	m.OccurredAt = m.OccurredAt.UTC()
	m.CreatedAt = m.CreatedAt.UTC()
	m.UpdatedAt = m.UpdatedAt.UTC()
	return m, nil
}

// MovementFilter reúne os filtros de movimentações. O escopo de clientes vem do token e da RLS.
type MovementFilter struct {
	ClientID           *uuid.UUID
	CompanyID          *uuid.UUID
	FinancialAccountID *uuid.UUID
	BankStatementID    *uuid.UUID
	IngestionID        *uuid.UUID
	Directions         []string
	Dates              dateRange
	MinAmount          *decimal.Decimal
	MaxAmount          *decimal.Decimal
	Query              string
	Linked             *bool
	SourceKinds        []string
	Currency           string
}

// MovementFilterFromQuery lê os filtros da query string.
// date_from/date_to seguem a regra do txfilter: AAAA-MM-DD é data civil no fuso da instância
// (date_to inclusivo); RFC 3339 é instante exato (date_to exclusivo).
func MovementFilterFromQuery(q url.Values) (MovementFilter, []FieldError) {
	var f MovementFilter
	var errs []FieldError
	f.ClientID = parseOptionalUUID(q, "client_id", &errs)
	f.CompanyID = parseOptionalUUID(q, "company_id", &errs)
	f.FinancialAccountID = parseOptionalUUID(q, "financial_account_id", &errs)
	f.BankStatementID = parseOptionalUUID(q, "bank_statement_id", &errs)
	f.IngestionID = parseOptionalUUID(q, "ingestion_id", &errs)

	for _, raw := range q["direction"] {
		for _, part := range strings.Split(raw, ",") {
			value := strings.TrimSpace(part)
			if value == "" {
				continue
			}
			if !contains(txfilter.Directions, value) {
				errs = append(errs, FieldError{Field: "direction", Code: "invalid_value"})
				continue
			}
			if !contains(f.Directions, value) {
				f.Directions = append(f.Directions, value)
			}
		}
	}

	dates, dateErrs := parseDateRange(q)
	f.Dates = dates
	errs = append(errs, dateErrs...)

	amount := func(name string) *decimal.Decimal {
		raw := strings.TrimSpace(q.Get(name))
		if raw == "" {
			return nil
		}
		value, err := decimal.NewFromString(raw)
		if err != nil || value.IsNegative() {
			errs = append(errs, FieldError{Field: name, Code: "invalid_amount"})
			return nil
		}
		return &value
	}
	f.MinAmount = amount("min_amount")
	f.MaxAmount = amount("max_amount")
	if f.MinAmount != nil && f.MaxAmount != nil && f.MinAmount.GreaterThan(*f.MaxAmount) {
		errs = append(errs, FieldError{Field: "max_amount", Code: "below_min_amount"})
	}

	f.Query = strings.TrimSpace(q.Get("q"))
	if len(f.Query) > 200 {
		errs = append(errs, FieldError{Field: "q", Code: "too_long"})
		f.Query = ""
	}
	f.Linked = parseOptionalBool(q, "linked", &errs)

	for _, raw := range q["source_kind"] {
		for _, part := range strings.Split(raw, ",") {
			value := strings.TrimSpace(part)
			if value == "" {
				continue
			}
			if !contains(txfilter.SourceKinds, value) {
				errs = append(errs, FieldError{Field: "source_kind", Code: "invalid_value"})
				continue
			}
			if !contains(f.SourceKinds, value) {
				f.SourceKinds = append(f.SourceKinds, value)
			}
		}
	}
	if raw := strings.TrimSpace(q.Get("currency")); raw != "" {
		currency := strings.ToUpper(raw)
		valid := len(currency) == 3
		for _, r := range currency {
			if r < 'A' || r > 'Z' {
				valid = false
			}
		}
		if valid {
			f.Currency = currency
		} else {
			errs = append(errs, FieldError{Field: "currency", Code: "invalid_currency"})
		}
	}
	return f, errs
}

// Canonical devolve só os filtros efetivamente aplicados, para meta.filters.
func (f MovementFilter) Canonical() map[string]any {
	out := map[string]any{}
	set := func(name string, id *uuid.UUID) {
		if id != nil {
			out[name] = id.String()
		}
	}
	set("client_id", f.ClientID)
	set("company_id", f.CompanyID)
	set("financial_account_id", f.FinancialAccountID)
	set("bank_statement_id", f.BankStatementID)
	set("ingestion_id", f.IngestionID)
	if len(f.Directions) > 0 {
		out["direction"] = f.Directions
	}
	if f.Dates.From != nil {
		out["date_from"] = f.Dates.FromRaw
	}
	if f.Dates.To != nil {
		out["date_to"] = f.Dates.ToRaw
	}
	if f.MinAmount != nil {
		out["min_amount"] = f.MinAmount.String()
	}
	if f.MaxAmount != nil {
		out["max_amount"] = f.MaxAmount.String()
	}
	if f.Query != "" {
		out["q"] = f.Query
	}
	if f.Linked != nil {
		out["linked"] = *f.Linked
	}
	if len(f.SourceKinds) > 0 {
		out["source_kind"] = f.SourceKinds
	}
	if f.Currency != "" {
		out["currency"] = f.Currency
	}
	return out
}

func (f MovementFilter) where() (string, []any) {
	conds := []string{"TRUE"}
	var args []any
	next := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	eq := func(column string, id *uuid.UUID) {
		if id != nil {
			conds = append(conds, column+" = "+next(*id))
		}
	}
	eq("m.client_id", f.ClientID)
	eq("m.company_id", f.CompanyID)
	eq("m.financial_account_id", f.FinancialAccountID)
	eq("m.bank_statement_id", f.BankStatementID)
	eq("m.ingestion_id", f.IngestionID)
	if len(f.Directions) > 0 {
		conds = append(conds, "m.direction = ANY("+next(f.Directions)+"::text[])")
	}
	if f.Dates.From != nil {
		conds = append(conds, "m.occurred_at >= "+next(f.Dates.From.UTC()))
	}
	if f.Dates.To != nil {
		conds = append(conds, "m.occurred_at < "+next(f.Dates.To.UTC()))
	}
	if f.MinAmount != nil {
		conds = append(conds, "m.amount >= "+next(f.MinAmount.String())+"::numeric")
	}
	if f.MaxAmount != nil {
		conds = append(conds, "m.amount <= "+next(f.MaxAmount.String())+"::numeric")
	}
	if f.Query != "" {
		p := next("%" + escapeLike(f.Query) + "%")
		conds = append(conds, "(m.description ILIKE "+p+" OR m.document_number ILIKE "+p+
			" OR m.counterparty_name ILIKE "+p+")")
	}
	if len(f.SourceKinds) > 0 {
		conds = append(conds, "m.source_kind = ANY("+next(f.SourceKinds)+"::text[])")
	}
	if f.Currency != "" {
		conds = append(conds, "m.currency = "+next(f.Currency))
	}
	if f.Linked != nil {
		if *f.Linked {
			conds = append(conds, "m.transaction_id IS NOT NULL")
		} else {
			conds = append(conds, "m.transaction_id IS NULL")
		}
	}
	return strings.Join(conds, " AND "), args
}

const movementSort = "-occurred_at"

// ListMovements devolve uma página de movimentações, da mais recente para a mais antiga,
// com keyset sobre (occurred_at, sequência de origem, id). A sequência mantém a ordem do arquivo
// entre lançamentos do mesmo instante (extrato com data sem hora).
func (r *Repository) ListMovements(ctx context.Context, scope db.Scope, filter MovementFilter,
	limit int, cursorToken string) ([]Movement, Page, error) {
	out := []Movement{}
	var page Page
	cur, err := decodeCursor(cursorToken, movementSort)
	if err != nil {
		return out, page, err
	}
	if cur != nil && (!validTimeCursor(cur.Value) || cur.Seq == nil) {
		return out, page, ErrInvalidCursor
	}
	where, args := filter.where()
	if cur != nil {
		args = append(args, cur.Value, *cur.Seq, cur.ID)
		// A primeira condição é redundante com a comparação de linha e existe só pelo plano (ver ListTransactions).
		where += fmt.Sprintf(" AND m.occurred_at <= $%d::timestamptz AND (m.occurred_at, COALESCE(m.source_sequence, 0), m.id) < ($%d::timestamptz, $%d::bigint, $%d::uuid)",
			len(args)-2, len(args)-2, len(args)-1, len(args))
	}
	args = append(args, limit+1)
	query := `SELECT ` + movementColumns + ` FROM ` + movementFrom + ` WHERE ` + where +
		fmt.Sprintf(` ORDER BY m.occurred_at DESC, COALESCE(m.source_sequence, 0) DESC, m.id DESC LIMIT $%d`, len(args))
	err = r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			m, err := scanMovement(rows)
			if err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return []Movement{}, page, err
	}
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		page = Page{HasMore: true, NextCursor: encodeSequenceCursor(movementSort, timeCursorValue(last.OccurredAt),
			last.SourceSequence, last.ID)}
	}
	return out, page, nil
}

// MovementDirectionTotals soma um sentido em uma moeda.
type MovementDirectionTotals struct {
	Count  int64  `json:"count"`
	Amount string `json:"amount"`
}

// MovementCurrencyTotals agrupa os totais de uma moeda.
type MovementCurrencyTotals struct {
	Currency string                   `json:"currency"`
	Count    int64                    `json:"count"`
	Inflow   *MovementDirectionTotals `json:"inflow"`
	Outflow  *MovementDirectionTotals `json:"outflow"`
}

// MovementSummary é o resumo de um conjunto filtrado de movimentações.
type MovementSummary struct {
	Count  int64                    `json:"count"`
	Totals []MovementCurrencyTotals `json:"totals"`
}

// SummarizeMovements soma em SQL por moeda e sentido.
func (r *Repository) SummarizeMovements(ctx context.Context, scope db.Scope, filter MovementFilter) (MovementSummary, error) {
	summary := MovementSummary{Totals: []MovementCurrencyTotals{}}
	where, args := filter.where()
	query := `SELECT m.currency::text, m.direction, count(*), sum(m.amount)::numeric(40,6)::text
		FROM financial_movements m WHERE ` + where + `
		GROUP BY m.currency, m.direction ORDER BY m.currency, m.direction`
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var currency, direction string
			var d MovementDirectionTotals
			if err := rows.Scan(&currency, &direction, &d.Count, &d.Amount); err != nil {
				return err
			}
			if n := len(summary.Totals); n == 0 || summary.Totals[n-1].Currency != currency {
				summary.Totals = append(summary.Totals, MovementCurrencyTotals{Currency: currency})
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
		return MovementSummary{Totals: []MovementCurrencyTotals{}}, err
	}
	return summary, nil
}

// GetMovement devolve uma movimentação.
func (r *Repository) GetMovement(ctx context.Context, scope db.Scope, id uuid.UUID) (*Movement, error) {
	var out *Movement
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		m, err := scanMovement(tx.QueryRow(ctx,
			`SELECT `+movementColumns+` FROM `+movementFrom+` WHERE m.id = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = &m
		return nil
	})
	return out, err
}
