package ledger

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// BankStatement é um extrato importado. Saldos têm sinal e são null quando o arquivo não os informa.
type BankStatement struct {
	ID                 uuid.UUID   `json:"id"`
	ClientID           uuid.UUID   `json:"client_id"`
	CompanyID          uuid.UUID   `json:"company_id"`
	FinancialAccountID uuid.UUID   `json:"financial_account_id"`
	PeriodStart        *string     `json:"period_start"`
	PeriodEnd          *string     `json:"period_end"`
	OpeningBalance     *string     `json:"opening_balance"`
	ClosingBalance     *string     `json:"closing_balance"`
	Currency           string      `json:"currency"`
	SourceKind         string      `json:"source_kind"`
	IngestionID        *uuid.UUID  `json:"ingestion_id"`
	IntegrationSyncID  *uuid.UUID  `json:"integration_sync_id"`
	Checksum           string      `json:"checksum"`
	MovementCount      int         `json:"movement_count"`
	Status             string      `json:"status"`
	CreatedBy          *uuid.UUID  `json:"created_by"`
	CreatedAt          time.Time   `json:"created_at"`
	UpdatedAt          time.Time   `json:"updated_at"`
	Company            CompanyRef  `json:"company"`
	FinancialAccount   *AccountRef `json:"financial_account"`
}

const statementColumns = `s.id, s.client_id, s.company_id, s.financial_account_id, s.period_start::text, s.period_end::text,
	s.opening_balance::text, s.closing_balance::text, s.currency::text, s.source_kind, s.ingestion_id,
	s.integration_sync_id, s.checksum::text, s.movement_count, s.status, s.created_by, s.created_at, s.updated_at,
	co.legal_name, fa.display_name`

const statementFrom = `bank_statements s
	JOIN companies co ON co.id = s.company_id
	LEFT JOIN financial_accounts fa ON fa.id = s.financial_account_id`

// A ordenação usa a data final do período; extrato sem período vai para o fim.
const statementSortKey = `COALESCE(s.period_end, DATE '0001-01-01')`

func scanStatement(row pgx.Row, extra ...any) (BankStatement, error) {
	var s BankStatement
	var accountName *string
	dest := append([]any{&s.ID, &s.ClientID, &s.CompanyID, &s.FinancialAccountID, &s.PeriodStart, &s.PeriodEnd,
		&s.OpeningBalance, &s.ClosingBalance, &s.Currency, &s.SourceKind, &s.IngestionID,
		&s.IntegrationSyncID, &s.Checksum, &s.MovementCount, &s.Status, &s.CreatedBy, &s.CreatedAt, &s.UpdatedAt,
		&s.Company.LegalName, &accountName}, extra...)
	if err := row.Scan(dest...); err != nil {
		return s, err
	}
	s.Company.ID = s.CompanyID
	s.FinancialAccount = accountRef(&s.FinancialAccountID, accountName)
	s.CreatedAt = s.CreatedAt.UTC()
	s.UpdatedAt = s.UpdatedAt.UTC()
	return s, nil
}

// StatementFilter reúne os filtros de extratos. O período é em datas civis (AAAA-MM-DD), inclusivas:
// entram os extratos cujo período cruza o intervalo pedido.
type StatementFilter struct {
	ClientID           *uuid.UUID
	CompanyID          *uuid.UUID
	FinancialAccountID *uuid.UUID
	DateFrom           string
	DateTo             string
}

func parseCivilDate(q url.Values, name string, errs *[]FieldError) string {
	raw := strings.TrimSpace(q.Get(name))
	if raw == "" {
		return ""
	}
	if _, err := time.Parse(time.DateOnly, raw); err != nil {
		*errs = append(*errs, FieldError{Field: name, Code: "invalid_date"})
		return ""
	}
	return raw
}

// StatementFilterFromQuery lê os filtros da query string.
func StatementFilterFromQuery(q url.Values) (StatementFilter, []FieldError) {
	var f StatementFilter
	var errs []FieldError
	f.ClientID = parseOptionalUUID(q, "client_id", &errs)
	f.CompanyID = parseOptionalUUID(q, "company_id", &errs)
	f.FinancialAccountID = parseOptionalUUID(q, "financial_account_id", &errs)
	f.DateFrom = parseCivilDate(q, "date_from", &errs)
	f.DateTo = parseCivilDate(q, "date_to", &errs)
	if f.DateFrom != "" && f.DateTo != "" && f.DateFrom > f.DateTo {
		errs = append(errs, FieldError{Field: "date_to", Code: "before_date_from"})
	}
	return f, errs
}

// Canonical devolve só os filtros efetivamente aplicados.
func (f StatementFilter) Canonical() map[string]any {
	out := map[string]any{}
	if f.ClientID != nil {
		out["client_id"] = f.ClientID.String()
	}
	if f.CompanyID != nil {
		out["company_id"] = f.CompanyID.String()
	}
	if f.FinancialAccountID != nil {
		out["financial_account_id"] = f.FinancialAccountID.String()
	}
	if f.DateFrom != "" {
		out["date_from"] = f.DateFrom
	}
	if f.DateTo != "" {
		out["date_to"] = f.DateTo
	}
	return out
}

const statementSort = "-period_end"

// ListStatements devolve uma página de extratos, do período mais recente para o mais antigo.
func (r *Repository) ListStatements(ctx context.Context, scope db.Scope, filter StatementFilter,
	limit int, cursorToken string) ([]BankStatement, Page, error) {
	out := []BankStatement{}
	var page Page
	cur, err := decodeCursor(cursorToken, statementSort)
	if err != nil {
		return out, page, err
	}
	if cur != nil && !validDateCursor(cur.Value) {
		return out, page, ErrInvalidCursor
	}
	conds := []string{"TRUE"}
	var args []any
	next := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if filter.ClientID != nil {
		conds = append(conds, "s.client_id = "+next(*filter.ClientID))
	}
	if filter.CompanyID != nil {
		conds = append(conds, "s.company_id = "+next(*filter.CompanyID))
	}
	if filter.FinancialAccountID != nil {
		conds = append(conds, "s.financial_account_id = "+next(*filter.FinancialAccountID))
	}
	if filter.DateFrom != "" {
		conds = append(conds, "COALESCE(s.period_end, s.period_start) >= "+next(filter.DateFrom)+"::date")
	}
	if filter.DateTo != "" {
		conds = append(conds, "COALESCE(s.period_start, s.period_end) <= "+next(filter.DateTo)+"::date")
	}
	if cur != nil {
		conds = append(conds, "("+statementSortKey+", s.id) < ("+next(cur.Value)+"::date, "+next(cur.ID)+"::uuid)")
	}
	query := `SELECT ` + statementColumns + `, ` + statementSortKey + `::text FROM ` + statementFrom +
		` WHERE ` + strings.Join(conds, " AND ") +
		` ORDER BY ` + statementSortKey + ` DESC, s.id DESC LIMIT ` + next(limit+1)

	var keys []string
	err = r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var key string
			s, err := scanStatement(rows, &key)
			if err != nil {
				return err
			}
			out = append(out, s)
			keys = append(keys, key)
		}
		return rows.Err()
	})
	if err != nil {
		return []BankStatement{}, page, err
	}
	if len(out) > limit {
		out = out[:limit]
		page = Page{HasMore: true, NextCursor: encodeCursor(statementSort, keys[limit-1], out[limit-1].ID)}
	}
	return out, page, nil
}

// StatementMovements resume as movimentações vinculadas ao extrato, na moeda do extrato.
// A soma de um sentido sem nenhuma movimentação é null.
type StatementMovements struct {
	Count              int64   `json:"count"`
	InflowCount        int64   `json:"inflow_count"`
	InflowAmount       *string `json:"inflow_amount"`
	OutflowCount       int64   `json:"outflow_count"`
	OutflowAmount      *string `json:"outflow_amount"`
	OtherCurrencyCount int64   `json:"other_currency_count"`
	MatchesDeclared    bool    `json:"matches_declared_count"`
}

// Valores de BalanceCheck.Status.
const (
	BalanceConsistent  = "consistent"
	BalanceDivergent   = "divergent"
	BalanceUnavailable = "unavailable"
)

// BalanceCheck confere o saldo final informado contra saldo inicial + entradas − saídas.
// Quando falta saldo inicial ou final, o status é "unavailable" com o motivo: saldo não é presumido.
type BalanceCheck struct {
	Status          string  `json:"status"`
	ExpectedClosing *string `json:"expected_closing"`
	InformedClosing *string `json:"informed_closing"`
	Difference      *string `json:"difference"`
	Reason          *string `json:"reason"`
}

// BankStatementDetail é o extrato com o resumo das movimentações e a conferência de saldo.
type BankStatementDetail struct {
	BankStatement
	Movements    StatementMovements `json:"movements"`
	BalanceCheck BalanceCheck       `json:"balance_check"`
}

func checkBalance(s BankStatement, m StatementMovements) BalanceCheck {
	unavailable := func(reason string) BalanceCheck {
		return BalanceCheck{Status: BalanceUnavailable, InformedClosing: s.ClosingBalance, Reason: &reason}
	}
	switch {
	case s.OpeningBalance == nil && s.ClosingBalance == nil:
		return unavailable("O extrato não informa saldo inicial nem saldo final.")
	case s.OpeningBalance == nil:
		return unavailable("O extrato não informa saldo inicial.")
	case s.ClosingBalance == nil:
		return unavailable("O extrato não informa saldo final.")
	case m.OtherCurrencyCount > 0:
		return unavailable("Há movimentações em moeda diferente da moeda do extrato; os valores não são somados.")
	}
	opening, err1 := decimal.NewFromString(*s.OpeningBalance)
	closing, err2 := decimal.NewFromString(*s.ClosingBalance)
	if err1 != nil || err2 != nil {
		return unavailable("Saldo do extrato ilegível.")
	}
	expected := opening
	if m.InflowAmount != nil {
		if v, err := decimal.NewFromString(*m.InflowAmount); err == nil {
			expected = expected.Add(v)
		}
	}
	if m.OutflowAmount != nil {
		if v, err := decimal.NewFromString(*m.OutflowAmount); err == nil {
			expected = expected.Sub(v)
		}
	}
	expectedText := expected.StringFixed(6)
	difference := closing.Sub(expected).StringFixed(6)
	check := BalanceCheck{Status: BalanceConsistent, ExpectedClosing: &expectedText,
		InformedClosing: s.ClosingBalance, Difference: &difference}
	if !closing.Equal(expected) {
		check.Status = BalanceDivergent
		reason := "O saldo final informado difere de saldo inicial + entradas − saídas das movimentações importadas."
		check.Reason = &reason
	}
	return check
}

// GetStatement devolve o extrato com contagem, somas e conferência de saldo.
func (r *Repository) GetStatement(ctx context.Context, scope db.Scope, id uuid.UUID) (*BankStatementDetail, error) {
	var out *BankStatementDetail
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		s, err := scanStatement(tx.QueryRow(ctx,
			`SELECT `+statementColumns+` FROM `+statementFrom+` WHERE s.id = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		detail := BankStatementDetail{BankStatement: s}
		m := &detail.Movements
		err = tx.QueryRow(ctx,
			`SELECT count(*),
				count(*) FILTER (WHERE currency = $2 AND direction = 'inflow'),
				(sum(amount) FILTER (WHERE currency = $2 AND direction = 'inflow'))::numeric(40,6)::text,
				count(*) FILTER (WHERE currency = $2 AND direction = 'outflow'),
				(sum(amount) FILTER (WHERE currency = $2 AND direction = 'outflow'))::numeric(40,6)::text,
				count(*) FILTER (WHERE currency <> $2)
			 FROM financial_movements WHERE bank_statement_id = $1`, id, s.Currency).
			Scan(&m.Count, &m.InflowCount, &m.InflowAmount, &m.OutflowCount, &m.OutflowAmount, &m.OtherCurrencyCount)
		if err != nil {
			return err
		}
		m.MatchesDeclared = m.Count == int64(s.MovementCount)
		detail.BalanceCheck = checkBalance(s, *m)
		out = &detail
		return nil
	})
	return out, err
}
