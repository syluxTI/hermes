package ledger

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// FeeTypes espelha o CHECK de payment_fees.fee_type.
var FeeTypes = []string{"mdr", "anticipation", "installment", "bank_tariff", "gateway", "processing",
	"interest", "penalty", "other"}

// PaymentFeeItem é uma taxa na listagem geral, com a data da transação a que pertence.
type PaymentFeeItem struct {
	PaymentFee
	TransactionOccurredAt time.Time `json:"transaction_occurred_at"`
}

// FeeFilter reúne os filtros de taxas. O período é pela data de ocorrência da transação.
type FeeFilter struct {
	ClientID      *uuid.UUID
	TransactionID *uuid.UUID
	FeeTypes      []string
	HasExpected   *bool
	Dates         dateRange
}

// FeeFilterFromQuery lê os filtros da query string.
func FeeFilterFromQuery(q url.Values) (FeeFilter, []FieldError) {
	var f FeeFilter
	var errs []FieldError
	f.ClientID = parseOptionalUUID(q, "client_id", &errs)
	f.TransactionID = parseOptionalUUID(q, "transaction_id", &errs)
	for _, raw := range q["fee_type"] {
		for _, part := range strings.Split(raw, ",") {
			value := strings.TrimSpace(part)
			if value == "" {
				continue
			}
			if !contains(FeeTypes, value) {
				errs = append(errs, FieldError{Field: "fee_type", Code: "invalid_value"})
				continue
			}
			if !contains(f.FeeTypes, value) {
				f.FeeTypes = append(f.FeeTypes, value)
			}
		}
	}
	f.HasExpected = parseOptionalBool(q, "has_expected", &errs)
	dates, dateErrs := parseDateRange(q)
	f.Dates = dates
	errs = append(errs, dateErrs...)
	return f, errs
}

// Canonical devolve só os filtros efetivamente aplicados.
func (f FeeFilter) Canonical() map[string]any {
	out := map[string]any{}
	if f.ClientID != nil {
		out["client_id"] = f.ClientID.String()
	}
	if f.TransactionID != nil {
		out["transaction_id"] = f.TransactionID.String()
	}
	if len(f.FeeTypes) > 0 {
		out["fee_type"] = f.FeeTypes
	}
	if f.HasExpected != nil {
		out["has_expected"] = *f.HasExpected
	}
	if f.Dates.From != nil {
		out["date_from"] = f.Dates.FromRaw
	}
	if f.Dates.To != nil {
		out["date_to"] = f.Dates.ToRaw
	}
	return out
}

// Taxas de transações excluídas logicamente não entram.
func (f FeeFilter) where() (string, []any) {
	conds := []string{"t.deleted_at IS NULL"}
	var args []any
	next := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.ClientID != nil {
		conds = append(conds, "pf.client_id = "+next(*f.ClientID))
	}
	if f.TransactionID != nil {
		conds = append(conds, "pf.transaction_id = "+next(*f.TransactionID))
	}
	if len(f.FeeTypes) > 0 {
		conds = append(conds, "pf.fee_type = ANY("+next(f.FeeTypes)+"::text[])")
	}
	if f.HasExpected != nil {
		if *f.HasExpected {
			conds = append(conds, "pf.expected_source <> 'none'")
		} else {
			conds = append(conds, "pf.expected_source = 'none'")
		}
	}
	if f.Dates.From != nil {
		conds = append(conds, "t.occurred_at >= "+next(f.Dates.From.UTC()))
	}
	if f.Dates.To != nil {
		conds = append(conds, "t.occurred_at < "+next(f.Dates.To.UTC()))
	}
	return strings.Join(conds, " AND "), args
}

const feeFrom = `payment_fees pf JOIN transactions t ON t.id = pf.transaction_id`

const feeSort = "-transaction_occurred_at"

// ListPaymentFees devolve uma página de taxas, da transação mais recente para a mais antiga.
func (r *Repository) ListPaymentFees(ctx context.Context, scope db.Scope, filter FeeFilter,
	limit int, cursorToken string) ([]PaymentFeeItem, Page, error) {
	out := []PaymentFeeItem{}
	var page Page
	cur, err := decodeCursor(cursorToken, feeSort)
	if err != nil {
		return out, page, err
	}
	if cur != nil && !validTimeCursor(cur.Value) {
		return out, page, ErrInvalidCursor
	}
	where, args := filter.where()
	if cur != nil {
		args = append(args, cur.Value, cur.ID)
		where += fmt.Sprintf(" AND (t.occurred_at, pf.id) < ($%d::timestamptz, $%d::uuid)", len(args)-1, len(args))
	}
	args = append(args, limit+1)
	query := `SELECT ` + paymentFeeColumns + `, t.occurred_at FROM ` + feeFrom + ` WHERE ` + where +
		fmt.Sprintf(` ORDER BY t.occurred_at DESC, pf.id DESC LIMIT $%d`, len(args))
	err = r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item PaymentFeeItem
			fee, err := scanPaymentFee(rows, &item.TransactionOccurredAt)
			if err != nil {
				return err
			}
			item.PaymentFee = fee
			item.TransactionOccurredAt = item.TransactionOccurredAt.UTC()
			out = append(out, item)
		}
		return rows.Err()
	})
	if err != nil {
		return []PaymentFeeItem{}, page, err
	}
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		page = Page{HasMore: true, NextCursor: encodeCursor(feeSort, timeCursorValue(last.TransactionOccurredAt), last.ID)}
	}
	return out, page, nil
}

// FeeTotals soma as taxas cobradas de um tipo em uma moeda.
// without_basis_count conta as taxas sem base documental localizada (expected_source = "none").
type FeeTotals struct {
	Currency          string `json:"currency"`
	FeeType           string `json:"fee_type"`
	Count             int64  `json:"count"`
	ChargedAmount     string `json:"charged_amount"`
	WithoutBasisCount int64  `json:"without_basis_count"`
}

// FeeSummary é o resumo de um conjunto filtrado de taxas.
type FeeSummary struct {
	Count             int64       `json:"count"`
	WithoutBasisCount int64       `json:"without_basis_count"`
	Totals            []FeeTotals `json:"totals"`
}

// SummarizePaymentFees soma em SQL por moeda e tipo de taxa.
func (r *Repository) SummarizePaymentFees(ctx context.Context, scope db.Scope, filter FeeFilter) (FeeSummary, error) {
	summary := FeeSummary{Totals: []FeeTotals{}}
	where, args := filter.where()
	query := `SELECT pf.currency::text, pf.fee_type, count(*), sum(pf.charged_amount)::numeric(40,6)::text,
			count(*) FILTER (WHERE pf.expected_source = 'none')
		FROM ` + feeFrom + ` WHERE ` + where + `
		GROUP BY pf.currency, pf.fee_type ORDER BY pf.currency, pf.fee_type`
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t FeeTotals
			if err := rows.Scan(&t.Currency, &t.FeeType, &t.Count, &t.ChargedAmount, &t.WithoutBasisCount); err != nil {
				return err
			}
			summary.Count += t.Count
			summary.WithoutBasisCount += t.WithoutBasisCount
			summary.Totals = append(summary.Totals, t)
		}
		return rows.Err()
	})
	if err != nil {
		return FeeSummary{Totals: []FeeTotals{}}, err
	}
	return summary, nil
}
