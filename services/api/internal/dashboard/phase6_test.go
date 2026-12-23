package dashboard

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/reconciliation"
)

type itemSeed struct {
	Status, Currency string
	// Difference nulo grava amount_difference NULL (diferença desconhecida).
	Difference *string
	Inactive   bool
	At         time.Time
	// MovementOnly compõe o resultado só com uma movimentação (sem transação).
	MovementOnly bool
}

func (e *env) movementID(f dbtest.Fixture, amount, currency string, at time.Time) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO financial_movements (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, direction, amount, currency, occurred_at, raw_record_id, idempotency_key)
		VALUES ($1, $2, $3, 'manual', 'teste', $4, 'inflow', $5::numeric, $6, $7, $8, $9) RETURNING id`,
		f.ClientID, f.CompanyID, f.AccountID, "mov-"+uuid.NewString(), amount, currency, at,
		e.raw(f.ClientID), uuid.NewString()).Scan(&id)
	if err != nil {
		e.t.Fatalf("movimentação: %v", err)
	}
	return id
}

// reconciliationItem grava um resultado de conciliação e o registro que o compõe, como o motor faria.
func (e *env) reconciliationItem(f dbtest.Fixture, s itemSeed) uuid.UUID {
	e.t.Helper()
	if s.Currency == "" {
		s.Currency = "BRL"
	}
	if s.At.IsZero() {
		s.At = defaultAt
	}
	var endedAt *time.Time
	var endKind *string
	if s.Inactive {
		now := time.Now()
		endedAt, endKind = &now, str("superseded")
	}
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO reconciliation_items (client_id, origin, status, match_type, cardinality, reason_code, confidence,
		        currency, amount_difference, justification, active, ended_at, end_kind)
		VALUES ($1, 'engine', $2, 'approximate', '1:1', 'teste', 0.9, $3, $4::numeric, 'massa de teste', $5, $6, $7)
		RETURNING id`,
		f.ClientID, s.Status, s.Currency, s.Difference, !s.Inactive, endedAt, endKind).Scan(&id)
	if err != nil {
		e.t.Fatalf("resultado de conciliação: %v", err)
	}
	account := f.AccountID
	if s.MovementOnly {
		movement := e.movementID(f, "50.000000", s.Currency, s.At)
		_, err = e.admin.Exec(context.Background(), `
			INSERT INTO reconciliation_item_members (client_id, item_id, side, movement_id, amount, active)
			VALUES ($1, $2, 'movement', $3, 50, $4)`, f.ClientID, id, movement, !s.Inactive)
	} else {
		transaction := e.tx(f, txSeed{Gross: "50.000000", Currency: s.Currency, At: s.At, AccountID: &account})
		_, err = e.admin.Exec(context.Background(), `
			INSERT INTO reconciliation_item_members (client_id, item_id, side, transaction_id, amount, active)
			VALUES ($1, $2, 'transaction', $3, 50, $4)`, f.ClientID, id, transaction, !s.Inactive)
	}
	if err != nil {
		e.t.Fatalf("membro do resultado: %v", err)
	}
	return id
}

func seedDivergences(e *env, fx dbtest.Fixture) {
	september := time.Date(2026, 9, 15, 15, 0, 0, 0, time.UTC)
	october := time.Date(2026, 10, 3, 15, 0, 0, 0, time.UTC)
	e.reconciliationItem(fx, itemSeed{Status: "divergent", Difference: str("-10.500000"), At: september})
	e.reconciliationItem(fx, itemSeed{Status: "critical_inconsistency", Difference: str("200.000000"), At: october})
	e.reconciliationItem(fx, itemSeed{Status: "divergent", Currency: "USD", Difference: str("3.250000"), At: september})
	// Diferença desconhecida, resultado só com movimentação: conta como registro, não como valor.
	e.reconciliationItem(fx, itemSeed{Status: "divergent", At: time.Date(2026, 9, 10, 15, 0, 0, 0, time.UTC), MovementOnly: true})
	// Fora do conjunto: encerrado e conciliado.
	e.reconciliationItem(fx, itemSeed{Status: "divergent", Difference: str("99.000000"), Inactive: true, At: september})
	e.reconciliationItem(fx, itemSeed{Status: "auto_reconciled", Difference: str("0.010000"), At: september})
}

// sumDivergencesByListing reproduz o número pelo caminho real da listagem de resultados
// (GET /reconciliation/items), com os filtros do drilldown que a listagem aceita.
func (e *env) sumDivergencesByListing(scope db.Scope, drill *Drilldown, currency string) (decimal.Decimal, int) {
	e.t.Helper()
	if drill == nil || drill.Resource != "reconciliation/items" || drill.AmountField != "amount_difference" {
		e.t.Fatalf("drilldown inesperado: %+v", drill)
	}
	active := true
	filter := reconciliation.ItemFilter{Active: &active, Limit: 200, Currency: currency}
	statuses, _ := drill.Filters["status"].([]string)
	filter.Statuses = statuses
	for key, target := range map[string]**uuid.UUID{"client_id": &filter.ClientID, "company_id": &filter.CompanyID,
		"financial_account_id": &filter.FinancialAccountID} {
		if raw, ok := drill.Filters[key].(string); ok {
			id := uuid.MustParse(raw)
			*target = &id
		}
	}
	service := reconciliation.NewService(reconciliation.NewRepository(e.app), nil, nil)
	items, page, err := service.ListItems(ctxT(e.t), scope, filter)
	if err != nil {
		e.t.Fatalf("listagem de resultados falhou: %v", err)
	}
	if page != nil && page.HasMore {
		e.t.Fatal("a massa de teste não deveria paginar")
	}
	total := decimal.Zero
	for _, item := range items {
		if item.AmountDifference != nil {
			total = total.Add(decimal.RequireFromString(*item.AmountDifference).Abs())
		}
	}
	return total, len(items)
}

func TestDivergentAmountsComeFromReconciliationByCurrency(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	seedDivergences(e, fx)
	e.reconciliationItem(other, itemSeed{Status: "divergent", Difference: str("777.000000")})

	item := indicator(t, e.summary(fx.Scope(), nil), "divergent_amounts")
	if !item.Available || item.Reason != nil {
		t.Fatalf("indicador deveria estar disponível: %+v", item)
	}
	// Módulo da diferença, por moeda, sem o encerrado, o conciliado e o do outro cliente.
	assertValues(t, "divergent_amounts", item.Values, "BRL=210.500000/3/2", "USD=3.250000/1/1")
	for _, value := range item.Values {
		sum, records := e.sumDivergencesByListing(fx.Scope(), item.Drilldown, value.Currency)
		if !sum.Equal(decimal.RequireFromString(*value.Amount)) || int64(records) != value.RecordCount {
			t.Fatalf("%s: indicador %s em %d registros, listagem soma %s em %d", value.Currency, *value.Amount,
				value.RecordCount, sum, records)
		}
	}

	// Isolamento: o outro cliente só vê o que é dele, e o escopo irrestrito filtrado por cliente não mistura.
	assertValues(t, "outro cliente", indicator(t, e.summary(other.Scope(), nil), "divergent_amounts").Values, "BRL=777.000000/1/1")
	scoped := indicator(t, e.summary(fx.Unrestricted(), url.Values{"client_id": {fx.ClientID.String()}}), "divergent_amounts")
	assertValues(t, "irrestrito por cliente", scoped.Values, "BRL=210.500000/3/2", "USD=3.250000/1/1")
	if scoped.Drilldown.Filters["client_id"] != fx.ClientID.String() {
		t.Fatalf("drilldown sem o cliente filtrado: %+v", scoped.Drilldown)
	}
	leaked := indicator(t, e.summary(fx.Scope(), url.Values{"client_id": {other.ClientID.String()}}), "divergent_amounts")
	if len(leaked.Values) != 0 || leaked.Drilldown != nil {
		t.Fatalf("escopo restrito leu divergência de outro cliente: %+v", leaked)
	}

	// Período (data do registro conciliado), moeda, empresa e conta.
	september := url.Values{"date_from": {"2026-09-01"}, "date_to": {"2026-09-30"}}
	period := indicator(t, e.summary(fx.Scope(), september), "divergent_amounts")
	assertValues(t, "setembro", period.Values, "BRL=10.500000/2/1", "USD=3.250000/1/1")
	if period.Drilldown.Filters["date_from"] != "2026-09-01" || period.Drilldown.Filters["date_to"] != "2026-09-30" {
		t.Fatalf("drilldown sem o período: %+v", period.Drilldown)
	}
	narrowed := url.Values{"currency": {"USD"}, "company_id": {fx.CompanyID.String()}, "financial_account_id": {fx.AccountID.String()}}
	assertValues(t, "moeda, empresa e conta", indicator(t, e.summary(fx.Scope(), narrowed), "divergent_amounts").Values, "USD=3.250000/1/1")
	elsewhere := url.Values{"company_id": {other.CompanyID.String()}}
	if got := indicator(t, e.summary(fx.Scope(), elsewhere), "divergent_amounts"); len(got.Values) != 0 {
		t.Fatalf("empresa de outro cliente não deveria ter valores: %s", describe(got.Values))
	}

	// Filtro que o resultado de conciliação não tem: indisponível com motivo, nunca ignorado.
	unsupported := indicator(t, e.summary(fx.Scope(), url.Values{"kind": {"sale"}}), "divergent_amounts")
	if unsupported.Available || unsupported.Reason == nil || !strings.Contains(*unsupported.Reason, "kind") ||
		len(unsupported.Values) != 0 || unsupported.Drilldown != nil {
		t.Fatalf("filtro sem correspondência deveria tornar o indicador indisponível: %+v", unsupported)
	}
}

func TestDivergentAmountsWithoutDataIsEmptyNeverZero(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	// Só resultados fora do conjunto: o indicador fica vazio, não zero.
	e.reconciliationItem(fx, itemSeed{Status: "auto_reconciled", Difference: str("0.000000")})

	item := indicator(t, e.summary(fx.Scope(), nil), "divergent_amounts")
	if !item.Available || len(item.Values) != 0 || item.Drilldown != nil || item.Reason != nil {
		t.Fatalf("sem divergência o indicador deveria vir disponível e vazio: %+v", item)
	}
	chart := e.chart(fx.Scope(), "divergences", nil, "")
	if !chart.Available || len(chart.Series) != 0 || !strings.Contains(jsonText(chart), `"series":[]`) {
		t.Fatalf("gráfico sem divergência deveria vir com series vazia: %s", jsonText(chart))
	}
	for _, body := range []string{jsonText(item), jsonText(chart)} {
		if strings.Contains(body, `"amount":"0`) || strings.Contains(body, `"amount":0`) {
			t.Fatalf("zero decorativo na resposta: %s", body)
		}
	}
}

func TestDivergencesChartSeparatesStatusAndCurrency(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	seedDivergences(e, fx)
	e.reconciliationItem(other, itemSeed{Status: "divergent", Difference: str("777.000000")})

	chart := e.chart(fx.Scope(), "divergences", nil, "")
	if !chart.Available || chart.Kind != ChartTimeSeries || deref(chart.Granularity) != "month" || len(chart.Series) != 3 {
		t.Fatalf("gráfico inesperado: %s", jsonText(chart))
	}
	assertPoints(t, chart, "divergent", "BRL", "2026-09-01=10.500000/2/1")
	assertPoints(t, chart, "critical_inconsistency", "BRL", "2026-10-01=200.000000/1/1")
	assertPoints(t, chart, "divergent", "USD", "2026-09-01=3.250000/1/1")
	if label := seriesOf(t, chart, "critical_inconsistency", "BRL").Label; label != "Inconsistência crítica" {
		t.Fatalf("rótulo da série: %q", label)
	}

	daily := e.chart(fx.Scope(), "divergences", url.Values{"date_from": {"2026-09-01"}, "date_to": {"2026-09-30"}, "currency": {"BRL"}}, "day")
	if len(daily.Series) != 1 {
		t.Fatalf("setembro em BRL deveria ter uma série: %s", jsonText(daily))
	}
	// O ponto de 10/09 só tem diferença desconhecida: amount nulo, nunca zero.
	assertPoints(t, daily, "divergent", "BRL", "2026-09-10=null/1/0 2026-09-15=10.500000/1/1")

	unsupported := e.chart(fx.Scope(), "divergences", url.Values{"direction": {"inflow"}}, "")
	if unsupported.Available || unsupported.Reason == nil || len(unsupported.Series) != 0 {
		t.Fatalf("filtro sem correspondência deveria tornar o gráfico indisponível: %s", jsonText(unsupported))
	}
}
