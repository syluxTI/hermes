package ledger

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// Origens de um ponto da série de saldo.
const (
	BalanceSourceMovement         = "movement"          // balance_after da última movimentação do dia
	BalanceSourceStatementClosing = "statement_closing" // saldo final de extrato, na data final do período
	BalanceSourceStatementOpening = "statement_opening" // saldo inicial de extrato, como fechamento da véspera
	BalanceSourceComputed         = "computed"          // saldo inicial cadastrado + movimentações
)

// BalancePoint é o saldo ao fim de um dia civil, no fuso da instância.
type BalancePoint struct {
	Date     string     `json:"date"`
	Balance  string     `json:"balance"`
	Currency string     `json:"currency"`
	Source   string     `json:"source"`
	AsOf     *time.Time `json:"as_of"`
}

// DataCompleteness diz se a série existe e de onde vem.
type DataCompleteness struct {
	Status string  `json:"status"` // informed | computed | unavailable
	Reason *string `json:"reason"`
}

// BalanceHistoryMeta descreve a série devolvida.
type BalanceHistoryMeta struct {
	FinancialAccountID uuid.UUID        `json:"financial_account_id"`
	Currency           string           `json:"currency"`
	Granularity        string           `json:"granularity"`
	DateFrom           *string          `json:"date_from"`
	DateTo             *string          `json:"date_to"`
	Timezone           string           `json:"timezone"`
	DataCompleteness   DataCompleteness `json:"data_completeness"`
	// UnreliableDates lista os dias do período em que há movimentações com saldo informado, mas
	// não foi possível saber qual delas é a última do dia; o saldo desses dias não é presumido.
	UnreliableDates []string `json:"unreliable_dates"`
}

// BalanceHistory é a série de saldo de uma conta.
type BalanceHistory struct {
	Data []BalancePoint     `json:"data"`
	Meta BalanceHistoryMeta `json:"meta"`
}

// BalanceHistoryParams são os parâmetros de consulta da série.
type BalanceHistoryParams struct {
	DateFrom    string
	DateTo      string
	Granularity string
}

// BalanceHistoryParamsFromQuery lê date_from, date_to (AAAA-MM-DD, inclusivos) e granularity (day|month).
func BalanceHistoryParamsFromQuery(q url.Values) (BalanceHistoryParams, []FieldError) {
	var p BalanceHistoryParams
	var errs []FieldError
	p.DateFrom = parseCivilDate(q, "date_from", &errs)
	p.DateTo = parseCivilDate(q, "date_to", &errs)
	if p.DateFrom != "" && p.DateTo != "" && p.DateFrom > p.DateTo {
		errs = append(errs, FieldError{Field: "date_to", Code: "before_date_from"})
	}
	p.Granularity = strings.TrimSpace(q.Get("granularity"))
	switch p.Granularity {
	case "":
		p.Granularity = "day"
	case "day", "month":
	default:
		errs = append(errs, FieldError{Field: "granularity", Code: "invalid_value"})
	}
	return p, errs
}

var balanceSourcePriority = map[string]int{
	BalanceSourceMovement:         3,
	BalanceSourceStatementClosing: 2,
	BalanceSourceStatementOpening: 1,
}

// dayCandidate é uma movimentação com saldo informado no último instante registrado de um dia.
type dayCandidate struct {
	balance   string
	at        time.Time
	sequence  *int64
	statement *uuid.UUID
	order     *string
}

// lastOfDay escolhe, entre as movimentações do último instante do dia, a que fecha o dia.
// Extrato com data sem hora grava todas no mesmo instante: a escolha só é feita quando o saldo é
// o mesmo em todas, ou quando todas vêm do mesmo extrato e o arquivo comprovou a própria ordem
// cronológica (source_sequence maior é lançamento posterior). Fora disso não há como saber, e o
// saldo do dia não é presumido.
func lastOfDay(candidates []dayCandidate) (dayCandidate, bool) {
	best := candidates[0]
	same, ordered := true, true
	for _, c := range candidates {
		if c.balance != candidates[0].balance {
			same = false
		}
		if c.sequence == nil || c.statement == nil || c.order == nil ||
			candidates[0].statement == nil || *c.statement != *candidates[0].statement {
			ordered = false
			continue
		}
		if best.sequence == nil || *c.sequence > *best.sequence {
			best = c
		}
	}
	if same {
		return candidates[0], true
	}
	return best, ordered
}

// BalanceHistory monta a série de saldo só com dado real: balance_after das movimentações
// (último do dia) e saldos de extratos. Sem saldo informado, a série calculada só é oferecida
// quando a conta tem saldo inicial cadastrado — e sai marcada como "computed".
func (r *Repository) BalanceHistory(ctx context.Context, scope db.Scope, accountID uuid.UUID,
	params BalanceHistoryParams) (*BalanceHistory, error) {
	history := &BalanceHistory{Data: []BalancePoint{}}
	history.Meta = BalanceHistoryMeta{FinancialAccountID: accountID, Granularity: params.Granularity,
		Timezone: txfilter.InstanceTimezone, UnreliableDates: []string{}}
	if params.DateFrom != "" {
		history.Meta.DateFrom = &params.DateFrom
	}
	if params.DateTo != "" {
		history.Meta.DateTo = &params.DateTo
	}

	byDay := map[string]BalancePoint{}
	put := func(p BalancePoint) {
		current, ok := byDay[p.Date]
		if !ok || balanceSourcePriority[p.Source] > balanceSourcePriority[current.Source] {
			byDay[p.Date] = p
		}
	}
	var computed []BalancePoint
	var hasOpening bool
	var ambiguous []string

	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var currency string
		var openingBalance, openingDate *string
		err := tx.QueryRow(ctx,
			`SELECT currency::text, opening_balance::text, opening_balance_date::text
			 FROM financial_accounts WHERE id = $1 AND deleted_at IS NULL`, accountID).
			Scan(&currency, &openingBalance, &openingDate)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		history.Meta.Currency = currency
		hasOpening = openingBalance != nil && openingDate != nil

		// Só as movimentações do último instante de cada dia concorrem ao saldo de fim de dia.
		rows, err := tx.Query(ctx,
			`SELECT day::text, balance, occurred_at, source_sequence, bank_statement_id, entry_order FROM (
				SELECT (m.occurred_at AT TIME ZONE $3)::date AS day, m.balance_after::text AS balance,
					m.occurred_at, m.source_sequence, m.bank_statement_id, s.entry_order, m.id,
					rank() OVER (PARTITION BY (m.occurred_at AT TIME ZONE $3)::date ORDER BY m.occurred_at DESC) AS pos
				FROM financial_movements m
				LEFT JOIN bank_statements s ON s.id = m.bank_statement_id
				WHERE m.financial_account_id = $1 AND m.currency = $2 AND m.balance_after IS NOT NULL
			 ) x WHERE pos = 1 ORDER BY day, id`, accountID, currency, txfilter.InstanceTimezone)
		if err != nil {
			return err
		}
		var days []string
		candidates := map[string][]dayCandidate{}
		for rows.Next() {
			var day string
			var c dayCandidate
			if err := rows.Scan(&day, &c.balance, &c.at, &c.sequence, &c.statement, &c.order); err != nil {
				rows.Close()
				return err
			}
			if _, ok := candidates[day]; !ok {
				days = append(days, day)
			}
			candidates[day] = append(candidates[day], c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, day := range days {
			last, ok := lastOfDay(candidates[day])
			if !ok {
				ambiguous = append(ambiguous, day)
				continue
			}
			at := last.at.UTC()
			put(BalancePoint{Date: day, Balance: last.balance, Currency: currency, Source: BalanceSourceMovement, AsOf: &at})
		}

		// Mais antigo primeiro: entre extratos com a mesma data, vale o importado por último.
		rows, err = tx.Query(ctx,
			`SELECT period_end::text, closing_balance::text, (period_start - 1)::text, opening_balance::text
			 FROM bank_statements
			 WHERE financial_account_id = $1 AND currency = $2 AND status = 'imported'
			 ORDER BY created_at, id`, accountID, currency)
		if err != nil {
			return err
		}
		var closings, openings []BalancePoint
		for rows.Next() {
			var periodEnd, closing, dayBefore, opening *string
			if err := rows.Scan(&periodEnd, &closing, &dayBefore, &opening); err != nil {
				rows.Close()
				return err
			}
			if periodEnd != nil && closing != nil {
				closings = append(closings, BalancePoint{Date: *periodEnd, Balance: *closing, Currency: currency,
					Source: BalanceSourceStatementClosing})
			}
			if dayBefore != nil && opening != nil {
				openings = append(openings, BalancePoint{Date: *dayBefore, Balance: *opening, Currency: currency,
					Source: BalanceSourceStatementOpening})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, group := range [][]BalancePoint{openings, closings} {
			latest := map[string]BalancePoint{}
			for _, p := range group {
				latest[p.Date] = p
			}
			for _, p := range latest {
				put(p)
			}
		}

		if len(byDay) > 0 || !hasOpening {
			return nil
		}
		rows, err = tx.Query(ctx,
			`SELECT day::text, net::text FROM (
				SELECT (m.occurred_at AT TIME ZONE $3)::date AS day,
					sum(CASE m.direction WHEN 'inflow' THEN m.amount ELSE -m.amount END) AS net
				FROM financial_movements m
				WHERE m.financial_account_id = $1 AND m.currency = $2
					AND (m.occurred_at AT TIME ZONE $3)::date >= $4::date
				GROUP BY 1
			 ) x ORDER BY day`, accountID, currency, txfilter.InstanceTimezone, *openingDate)
		if err != nil {
			return err
		}
		defer rows.Close()
		running, err := decimal.NewFromString(*openingBalance)
		if err != nil {
			return err
		}
		for rows.Next() {
			var day, net string
			if err := rows.Scan(&day, &net); err != nil {
				return err
			}
			delta, err := decimal.NewFromString(net)
			if err != nil {
				return err
			}
			running = running.Add(delta)
			computed = append(computed, BalancePoint{Date: day, Balance: running.StringFixed(6), Currency: currency,
				Source: BalanceSourceComputed})
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}

	reason := func(text string) *string { return &text }
	inRange := func(date string) bool {
		return (params.DateFrom == "" || date >= params.DateFrom) && (params.DateTo == "" || date <= params.DateTo)
	}
	// Dia ambíguo só deixa de ser lacuna se um extrato informar o saldo daquela data.
	for _, day := range ambiguous {
		if _, covered := byDay[day]; !covered && inRange(day) {
			history.Meta.UnreliableDates = append(history.Meta.UnreliableDates, day)
		}
	}
	const unreliableNote = " Em alguns dias há vários lançamentos com saldo no mesmo instante e o arquivo de origem " +
		"não permite saber qual é o último; o saldo desses dias não é presumido (veja unreliable_dates)."
	var points []BalancePoint
	switch {
	case len(byDay) > 0:
		for _, p := range byDay {
			points = append(points, p)
		}
		sort.Slice(points, func(i, j int) bool { return points[i].Date < points[j].Date })
		history.Meta.DataCompleteness = DataCompleteness{Status: "informed",
			Reason: reason("Série formada apenas por saldos informados em extratos e movimentações; dias sem saldo informado não aparecem.")}
	case len(computed) > 0:
		points = computed
		history.Meta.UnreliableDates = []string{}
		history.Meta.DataCompleteness = DataCompleteness{Status: "computed",
			Reason: reason("Nenhum extrato informa saldo. A série foi calculada a partir do saldo inicial cadastrado na conta " +
				"(considerado o saldo no início da data informada) e das movimentações importadas desde então; " +
				"só é correta se o extrato estiver completo.")}
	case len(ambiguous) > 0:
		history.Meta.DataCompleteness = DataCompleteness{Status: "unavailable",
			Reason: reason("As movimentações desta conta informam saldo, mas em todos os dias há vários lançamentos no mesmo " +
				"instante e o arquivo de origem não permite saber qual é o último. O saldo não é presumido.")}
	case hasOpening:
		history.Meta.DataCompleteness = DataCompleteness{Status: "unavailable",
			Reason: reason("Nenhum extrato informa saldo e não há movimentações importadas desde a data do saldo inicial cadastrado.")}
	default:
		history.Meta.DataCompleteness = DataCompleteness{Status: "unavailable",
			Reason: reason("Nenhum extrato ou movimentação desta conta informa saldo, e a conta não tem saldo inicial cadastrado.")}
	}

	total := len(points)
	filtered := points[:0:0]
	for _, p := range points {
		if !inRange(p.Date) {
			continue
		}
		filtered = append(filtered, p)
	}
	if params.Granularity == "month" {
		// Último saldo conhecido de cada mês; a data do ponto continua sendo a data real do saldo.
		monthly := filtered[:0:0]
		for _, p := range filtered {
			if n := len(monthly); n > 0 && monthly[n-1].Date[:7] == p.Date[:7] {
				monthly[n-1] = p
				continue
			}
			monthly = append(monthly, p)
		}
		filtered = monthly
	}
	if total > 0 && len(filtered) == 0 {
		history.Meta.DataCompleteness = DataCompleteness{Status: "unavailable",
			Reason: reason("Não há saldo informado no período solicitado.")}
	}
	if len(history.Meta.UnreliableDates) > 0 && history.Meta.DataCompleteness.Reason != nil && len(byDay) > 0 {
		history.Meta.DataCompleteness.Reason = reason(*history.Meta.DataCompleteness.Reason + unreliableNote)
	}
	if filtered != nil {
		history.Data = filtered
	}
	return history, nil
}
