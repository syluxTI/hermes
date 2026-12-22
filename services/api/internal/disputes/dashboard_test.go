package disputes

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/dashboard"
	"github.com/sylux/hermes/services/api/internal/leakage"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

// Os indicadores da Fase 7 no dashboard: cada número é reproduzido pelo seu drilldown, aplicado pela
// rota de listagem como o frontend faria (BR-113), e nenhum soma estágios diferentes (BR-062).
func TestDashboardIndicatorsAreReproducedByDrilldown(t *testing.T) {
	w := build(t, true)
	ctx := w.ctx()
	w.leakageRun()
	// A: enviada e parcialmente recuperada (10,00 de 15,00). B: enviada, sem recuperação.
	first := w.submitted(w.a)
	if _, fields, err := w.svc.RecordRecovery(ctx, w.preparer, first.ID, RecoveryRequest{Amount: "10.00", ReceivedOn: w.svc.today(),
		EvidenceDocumentID: w.Document(w.f, "receipt").String()}, "dash-1", info); err != nil || len(fields) > 0 {
		t.Fatalf("recuperação: %v %+v", err, fields)
	}
	w.submitted(w.b)
	// Um achado de vazamento validado e ainda não contestado: é o "potencialmente recuperável".
	validated := w.leakageOf(w.noEvidence)
	if _, fields, err := w.leak.Promote(ctx, w.f.Scope(), validated.ID, leakage.PromoteRequest{TargetStage: leakage.StageValidated,
		Justification: "Cobrança em duplicidade conferida no extrato."}, leakage.RequestInfo{RequestID: "teste"}); err != nil || len(fields) > 0 {
		t.Fatalf("validação do vazamento: %v %+v", err, fields)
	}

	repo := dashboard.NewRepository(w.App)
	router := w.router(principal(w.f.UserID, w.f.ClientID, true, allPermissions...))
	summary := func(query url.Values) map[string]dashboard.Indicator {
		t.Helper()
		filter, errs := txfilter.FromQuery(query)
		if len(errs) > 0 {
			t.Fatalf("filtro: %+v", errs)
		}
		got, err := repo.Summary(ctx, w.f.Scope(), filter, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]dashboard.Indicator{}
		for _, item := range got.Indicators {
			out[item.Key] = item
		}
		return out
	}
	// drill aplica os filtros do drilldown na rota de listagem e soma o campo indicado, por moeda.
	drill := func(d *dashboard.Drilldown) (map[string]decimal.Decimal, map[string]int64) {
		t.Helper()
		query := url.Values{"limit": {"200"}}
		for key, value := range d.Filters {
			switch v := value.(type) {
			case []string:
				query.Set(key, strings.Join(v, ","))
			default:
				query.Set(key, fmt.Sprint(v))
			}
		}
		r := call(t, router, "GET", "/"+d.Resource+"?"+query.Encode(), nil).expect(t, "drilldown "+d.Resource, http.StatusOK, "")
		sums, counts := map[string]decimal.Decimal{}, map[string]int64{}
		items, _ := r.body["data"].([]any)
		for _, raw := range items {
			item := raw.(map[string]any)
			currency := item["currency"].(string)
			counts[currency]++
			if text, ok := item[d.AmountField].(string); ok {
				sums[currency] = sums[currency].Add(decimal.RequireFromString(text))
			}
		}
		return sums, counts
	}
	check := func(name string, item dashboard.Indicator, want string, records int64) {
		t.Helper()
		if !item.Available || item.Reason != nil || item.Label == "" || item.Definition == "" {
			t.Fatalf("%s deveria estar disponível: %+v", name, item)
		}
		if want == "" {
			if len(item.Values) != 0 || item.Drilldown != nil {
				t.Fatalf("%s deveria estar vazio, sem zero e sem drilldown: %+v", name, item.Values)
			}
			return
		}
		if len(item.Values) != 1 || item.Values[0].Currency != "BRL" || item.Values[0].Amount == nil || item.Values[0].RecordCount != records {
			t.Fatalf("%s: %+v", name, item.Values)
		}
		money(t, name, *item.Values[0].Amount, want)
		if item.Drilldown == nil {
			t.Fatalf("%s tem valor mas não tem drilldown", name)
		}
		sums, counts := drill(item.Drilldown)
		if len(sums) != 1 || counts["BRL"] != records || !sums["BRL"].Equal(decimal.RequireFromString(want)) {
			t.Fatalf("%s: o drilldown (%s %v) não reproduz o indicador %s/%d — soma %v, registros %v", name, item.Drilldown.Resource,
				item.Drilldown.Filters, want, records, sums, counts)
		}
	}

	all := summary(nil)
	check("auditado", all["audited_amounts"], "125.00", 5)       // 35 + 40 + 20 + 21 + 9
	check("em contestação", all["disputed_amounts"], "35.00", 2) // 15 + 20 reclamados
	check("potencialmente recuperável", all["potentially_recoverable_amounts"], *validated.Amount, 1)
	check("recuperado", all["recovered_amounts"], "10.00", 1)
	// Os dois achados em contestação/recuperados não entram no "potencialmente recuperável".
	if a, b := w.leakageOf(w.a), w.leakageOf(w.b); a.Stage != leakage.StageRecovered || b.Stage != leakage.StageDisputed {
		t.Fatalf("estágios do vazamento: %s %s", a.Stage, b.Stage)
	}

	// Período: o auditado filtra pela data do fato; contestações enviadas hoje ficam fora de março.
	march := summary(url.Values{"date_from": {"2026-03-10"}, "date_to": {"2026-03-10"}, "client_id": {w.f.ClientID.String()}})
	check("auditado em 10/03", march["audited_amounts"], "35.00", 1)
	check("em contestação em 10/03", march["disputed_amounts"], "", 0)
	check("recuperado em 10/03", march["recovered_amounts"], "", 0)
	today := summary(url.Values{"date_from": {w.svc.today()}, "date_to": {w.svc.today()}})
	check("em contestação hoje", today["disputed_amounts"], "35.00", 2)
	check("recuperado hoje", today["recovered_amounts"], "10.00", 1)
	check("auditado hoje", today["audited_amounts"], "", 0)
	// Moeda sem registro: vazio, nunca zero.
	usd := summary(url.Values{"currency": {"USD"}})
	for _, key := range []string{"audited_amounts", "disputed_amounts", "potentially_recoverable_amounts", "recovered_amounts"} {
		check(key+" em USD", usd[key], "", 0)
	}
	// Filtro que não existe nesses registros: indisponível com motivo, não um número que o ignora.
	byKind := summary(url.Values{"kind": {"sale"}})
	for _, key := range []string{"audited_amounts", "disputed_amounts", "potentially_recoverable_amounts", "recovered_amounts"} {
		item := byKind[key]
		if item.Available || item.Reason == nil || !strings.Contains(*item.Reason, "kind") || len(item.Values) != 0 {
			t.Fatalf("%s com filtro de tipo deveria ficar indisponível: %+v", key, item)
		}
	}

	// Gráficos.
	chart := func(key string, query url.Values) *dashboard.Chart {
		t.Helper()
		filter, _ := txfilter.FromQuery(query)
		got, err := repo.Chart(ctx, w.f.Scope(), key, filter, "", time.Now())
		if err != nil {
			t.Fatalf("gráfico %s: %v", key, err)
		}
		if !got.Available || got.Label == "" || got.Definition == "" {
			t.Fatalf("gráfico %s deveria estar disponível: %+v", key, got)
		}
		return got
	}
	auditsChart := chart("audits", nil)
	if len(auditsChart.Series) != 1 || auditsChart.Series[0].Currency != "BRL" || auditsChart.Kind != dashboard.ChartCategory {
		t.Fatalf("gráfico de auditorias: %+v", auditsChart.Series)
	}
	byClass := map[string]dashboard.Point{}
	for _, point := range auditsChart.Series[0].Points {
		byClass[*point.X] = point
	}
	above := byClass["above_contracted_rate"]
	if above.RecordCount != 2 || above.Amount == nil || above.Label == nil || *above.Label != "Acima da taxa contratada" {
		t.Fatalf("classificação acima da taxa contratada: %+v", above)
	}
	money(t, "impacto acima da taxa", *above.Amount, "35.00")
	if byClass["regular"].RecordCount != 1 || len(byClass) != 4 {
		t.Fatalf("classificações no gráfico: %+v", byClass)
	}
	recovery := chart("recovery", nil)
	series := map[string]dashboard.Series{}
	for _, s := range recovery.Series {
		series[s.Key] = s
	}
	if len(series) != 2 || len(series["recovered"].Points) != 1 || len(series["potentially_recoverable"].Points) != 1 ||
		recovery.Granularity == nil || *recovery.Granularity != "month" {
		t.Fatalf("gráfico de recuperação — séries separadas: %+v", recovery.Series)
	}
	money(t, "série recuperado", *series["recovered"].Points[0].Amount, "10.00")
	money(t, "série potencialmente recuperável", *series["potentially_recoverable"].Points[0].Amount, *validated.Amount)
	if *series["potentially_recoverable"].Points[0].X != "2026-03-01" {
		t.Fatalf("o ponto é o início do mês do fato: %s", *series["potentially_recoverable"].Points[0].X)
	}
	if recurring := chart("recurring_losses", nil); len(recurring.Series) != 0 {
		t.Fatalf("sem perda recorrente a série é vazia, nunca zero: %+v", recurring.Series)
	}
	if empty := chart("audits", url.Values{"currency": {"USD"}}); len(empty.Series) != 0 {
		t.Fatalf("sem dado a série é vazia: %+v", empty.Series)
	}
	filter, _ := txfilter.FromQuery(url.Values{"kind": {"sale"}})
	if got, err := repo.Chart(ctx, w.f.Scope(), "recovery", filter, "", time.Now()); err != nil || got.Available || got.Reason == nil {
		t.Fatalf("gráfico com filtro inexistente deveria ficar indisponível: %v %+v", err, got)
	}
}
