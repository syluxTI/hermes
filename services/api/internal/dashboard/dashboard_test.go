package dashboard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

type env struct {
	t     *testing.T
	app   *db.DB
	admin *pgxpool.Pool
	repo  *Repository
}

func newEnv(t *testing.T) *env {
	t.Helper()
	app := dbtest.App(t)
	return &env{t: t, app: app, admin: dbtest.Admin(t), repo: NewRepository(app)}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	return ctx
}

type txSeed struct {
	Direction, Kind, Gross, Currency, Status string
	Net, Fee, Tax                            *string
	At                                       time.Time
	AccountID                                *uuid.UUID
	Deleted                                  bool
}

func str(value string) *string { return &value }

var defaultAt = time.Date(2026, 9, 15, 15, 0, 0, 0, time.UTC)

func (e *env) raw(clientID uuid.UUID) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO raw_records (client_id, source_kind, provider_key, record_type, payload, payload_hash)
		VALUES ($1, 'manual', 'teste', 'transaction', '{}'::jsonb, repeat('b', 64)) RETURNING id`, clientID).Scan(&id)
	if err != nil {
		e.t.Fatalf("raw_record: %v", err)
	}
	return id
}

func (e *env) tx(f dbtest.Fixture, s txSeed) uuid.UUID {
	e.t.Helper()
	if s.Direction == "" {
		s.Direction = "inflow"
	}
	if s.Kind == "" {
		s.Kind = "sale"
	}
	if s.Currency == "" {
		s.Currency = "BRL"
	}
	if s.Status == "" {
		s.Status = "settled"
	}
	if s.At.IsZero() {
		s.At = defaultAt
	}
	var deleted *time.Time
	if s.Deleted {
		now := time.Now()
		deleted = &now
	}
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO transactions (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, raw_record_id, direction, kind, gross_amount, net_amount, fee_amount, tax_amount,
		        currency, occurred_at, competence_date, status, idempotency_key, justification, deleted_at)
		VALUES ($1, $2, $3, 'manual', 'teste', $4, $5, $6, $7, $8::numeric, $9::numeric, $10::numeric, $11::numeric,
		        $12, $13, ($13::timestamptz AT TIME ZONE 'America/Sao_Paulo')::date, $14, $15, 'massa de teste', $16)
		RETURNING id`,
		f.ClientID, f.CompanyID, s.AccountID, "reg-"+uuid.NewString(), e.raw(f.ClientID), s.Direction, s.Kind,
		s.Gross, s.Net, s.Fee, s.Tax, s.Currency, s.At, s.Status, uuid.NewString(), deleted).Scan(&id)
	if err != nil {
		e.t.Fatalf("transação: %v", err)
	}
	return id
}

func (e *env) movement(f dbtest.Fixture, direction, amount, currency string, at time.Time) {
	e.t.Helper()
	_, err := e.admin.Exec(context.Background(), `
		INSERT INTO financial_movements (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, direction, amount, currency, occurred_at, raw_record_id, idempotency_key)
		VALUES ($1, $2, $3, 'manual', 'teste', $4, $5, $6::numeric, $7, $8, $9, $10)`,
		f.ClientID, f.CompanyID, f.AccountID, "mov-"+uuid.NewString(), direction, amount, currency, at,
		e.raw(f.ClientID), uuid.NewString())
	if err != nil {
		e.t.Fatalf("movimentação: %v", err)
	}
}

func (e *env) ingestion(f dbtest.Fixture, status string) {
	e.t.Helper()
	sum := sha256.Sum256([]byte(uuid.NewString()))
	_, err := e.admin.Exec(context.Background(), `
		INSERT INTO ingestions (client_id, company_id, target, file_name, file_size, storage_key, checksum_sha256, status)
		VALUES ($1, $2, 'transactions', 'pendente.csv', 1, 'sha256/x', $3, $4)`,
		f.ClientID, f.CompanyID, hex.EncodeToString(sum[:]), status)
	if err != nil {
		e.t.Fatalf("ingestão: %v", err)
	}
}

func filterOf(t *testing.T, query url.Values) txfilter.Filter {
	t.Helper()
	filter, errs := txfilter.FromQuery(query)
	if len(errs) > 0 {
		t.Fatalf("filtro inválido: %+v", errs)
	}
	return filter
}

func (e *env) summary(scope db.Scope, query url.Values) *Summary {
	e.t.Helper()
	summary, err := e.repo.Summary(ctxT(e.t), scope, filterOf(e.t, query), time.Now())
	if err != nil {
		e.t.Fatalf("summary falhou: %v", err)
	}
	return summary
}

func (e *env) chart(scope db.Scope, key string, query url.Values, granularity string) *Chart {
	e.t.Helper()
	chart, err := e.repo.Chart(ctxT(e.t), scope, key, filterOf(e.t, query), granularity, time.Now())
	if err != nil {
		e.t.Fatalf("gráfico %s falhou: %v", key, err)
	}
	return chart
}

func indicator(t *testing.T, s *Summary, key string) Indicator {
	t.Helper()
	for _, item := range s.Indicators {
		if item.Key == key {
			return item
		}
	}
	t.Fatalf("indicador %s ausente", key)
	return Indicator{}
}

// assertValues confere moeda, soma exata, registros e registros com valor conhecido.
// want: "BRL=123.450000/3/2"; soma "null" significa valor desconhecido.
func assertValues(t *testing.T, name string, got []Value, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d moedas, esperadas %d: %s", name, len(got), len(want), describe(got))
	}
	for i, expected := range want {
		if actual := describe(got[i : i+1]); actual != expected {
			t.Fatalf("%s: %s; esperado %s", name, actual, expected)
		}
	}
}

func describe(values []Value) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		amount := "null"
		if value.Amount != nil {
			amount = *value.Amount
		}
		parts = append(parts, value.Currency+"="+amount+"/"+jsonText(value.RecordCount)+"/"+jsonText(value.KnownCount))
	}
	return strings.Join(parts, " ")
}

func jsonText(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestSummaryWithoutDataIsEmptyNeverZero(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)

	summary := e.summary(fx.Scope(), url.Values{"date_from": {"2026-01-01"}, "date_to": {"2026-12-31"}})
	if len(summary.Indicators) != len(IndicatorKeys()) {
		t.Fatalf("esperados %d indicadores, vieram %d", len(IndicatorKeys()), len(summary.Indicators))
	}
	future := map[string]bool{}
	for _, spec := range futureIndicators {
		future[spec.Key] = true
	}
	for i, item := range summary.Indicators {
		if item.Key != IndicatorKeys()[i] {
			t.Fatalf("ordem dos indicadores: posição %d é %s", i, item.Key)
		}
		if item.Label == "" || item.Definition == "" {
			t.Fatalf("indicador %s sem rótulo ou definição", item.Key)
		}
		if len(item.Values) != 0 {
			t.Fatalf("indicador %s sem dado devolveu valores: %s", item.Key, describe(item.Values))
		}
		if future[item.Key] {
			if item.Available || item.Reason == nil || !strings.Contains(*item.Reason, "Fase") || item.Drilldown != nil {
				t.Fatalf("indicador de fase futura %s deveria estar indisponível com motivo: %+v", item.Key, item)
			}
			continue
		}
		if !item.Available || item.Reason != nil {
			t.Fatalf("indicador %s deveria estar disponível (com estado vazio): %+v", item.Key, item)
		}
	}
	meta := summary.Meta
	if meta.DataCompleteness.Status != CompletenessEmpty || len(meta.DataCompleteness.Reasons) == 0 {
		t.Fatalf("completude deveria ser empty com motivo: %+v", meta.DataCompleteness)
	}
	if meta.LastDataAt != nil {
		t.Fatalf("last_data_at deveria ser nulo sem dado")
	}
	if deref(meta.Period.From) != "2026-01-01" || deref(meta.Period.To) != "2026-12-31" || meta.Period.DateField != "occurred_at" ||
		meta.Filters["date_from"] != "2026-01-01" || meta.GeneratedAt.IsZero() {
		t.Fatalf("meta incompleto: %+v", meta)
	}

	// Nenhum zero decorativo em parte alguma da resposta.
	body := jsonText(summary)
	for _, forbidden := range []string{`"amount":"0`, `"amount":0`, `"values":null`, `"reasons":null`, `"indicators":null`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("resposta vazia contém %s: %s", forbidden, body)
		}
	}
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func seedPortfolio(e *env, fx dbtest.Fixture) {
	// Receita: três entradas BRL (uma sem líquido nem taxa), uma USD, uma cancelada.
	e.tx(fx, txSeed{Gross: "1000.000000", Net: str("970.000000"), Fee: str("30.000000"), Tax: str("5.500000"), AccountID: &fx.AccountID})
	e.tx(fx, txSeed{Gross: "0.000001", Net: str("0.000001"), Fee: str("0"), Kind: "charge", Status: "pending"})
	e.tx(fx, txSeed{Gross: "250.250000", Kind: "payment"})
	e.tx(fx, txSeed{Gross: "500.000000", Net: str("480.000000"), Fee: str("20.000000"), Currency: "USD"})
	e.tx(fx, txSeed{Gross: "77.000000", Net: str("77.000000"), Status: "canceled"})
	// Entrada que não é receita.
	e.tx(fx, txSeed{Gross: "300.000000", Kind: "transfer"})
	// Saídas: despesa comum, taxa, imposto, transferência (não é despesa), pendente e cancelada.
	e.tx(fx, txSeed{Gross: "400.000000", Direction: "outflow", Kind: "payment"})
	e.tx(fx, txSeed{Gross: "12.340000", Direction: "outflow", Kind: "fee", Fee: str("99.000000"), AccountID: &fx.AccountID})
	e.tx(fx, txSeed{Gross: "45.000000", Direction: "outflow", Kind: "tax", Tax: str("88.000000")})
	e.tx(fx, txSeed{Gross: "150.000000", Direction: "outflow", Kind: "transfer"})
	e.tx(fx, txSeed{Gross: "60.000000", Direction: "outflow", Kind: "other", Status: "pending"})
	e.tx(fx, txSeed{Gross: "9.000000", Direction: "outflow", Kind: "other", Status: "canceled"})
	// Excluída logicamente: não entra em nada.
	e.tx(fx, txSeed{Gross: "5000.000000", Net: str("5000.000000"), Deleted: true})

	e.movement(fx, "inflow", "970.000000", "BRL", defaultAt)
	e.movement(fx, "inflow", "30.000001", "BRL", defaultAt.Add(time.Hour))
	e.movement(fx, "outflow", "412.340000", "BRL", defaultAt)
	e.movement(fx, "inflow", "480.000000", "USD", defaultAt)
}

func TestSummaryExactSumsNullsAndCurrencies(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	seedPortfolio(e, fx)
	// Dados de outra carteira nunca entram (RLS).
	e.tx(other, txSeed{Gross: "999999.000000", Net: str("999999.000000"), Fee: str("1.000000")})
	e.movement(other, "inflow", "999999.000000", "BRL", defaultAt)

	summary := e.summary(fx.Scope(), nil)
	get := func(key string) Indicator { return indicator(t, summary, key) }

	assertValues(t, "gross_revenue", get("gross_revenue").Values, "BRL=1250.250001/3/3", "USD=500.000000/1/1")
	// Líquido conhecido em 2 de 3 registros BRL: soma parcial, sinalizada em known_count.
	assertValues(t, "net_revenue", get("net_revenue").Values, "BRL=970.000001/3/2", "USD=480.000000/1/1")
	assertValues(t, "financial_volume", get("financial_volume").Values, "BRL=2303.590001/11/11", "USD=500.000000/1/1")
	assertValues(t, "total_received", get("total_received").Values, "BRL=1550.250000/3/3", "USD=500.000000/1/1")
	assertValues(t, "total_paid", get("total_paid").Values, "BRL=607.340000/4/4")
	assertValues(t, "expenses", get("expenses").Values, "BRL=517.340000/4/4")
	assertValues(t, "bank_inflows", get("bank_inflows").Values, "BRL=1000.000001/2/2", "USD=480.000000/1/1")
	assertValues(t, "bank_outflows", get("bank_outflows").Values, "BRL=412.340000/1/1")

	// Taxas: parcela embutida (30 + 0 conhecidas, taxa do lançamento de taxa não conta duas vezes)
	// mais o bruto do lançamento de taxa.
	fees := get("fees")
	if len(fees.Components) != 2 || fees.Drilldown != nil {
		t.Fatalf("taxas deveria ter duas parcelas e drilldown só nas parcelas: %+v", fees)
	}
	assertValues(t, "fees.embedded", fees.Components[0].Values, "BRL=30.000000/10/2", "USD=20.000000/1/1")
	assertValues(t, "fees.fee_transactions", fees.Components[1].Values, "BRL=12.340000/1/1")
	assertValues(t, "fees", fees.Values, "BRL=42.340000/11/3", "USD=20.000000/1/1")

	taxes := get("taxes")
	assertValues(t, "taxes.embedded", taxes.Components[0].Values, "BRL=5.500000/10/1", "USD=null/1/0")
	assertValues(t, "taxes.tax_transactions", taxes.Components[1].Values, "BRL=45.000000/1/1")
	// USD não tem nenhum imposto conhecido: o total é desconhecido (null), nunca zero.
	assertValues(t, "taxes", taxes.Values, "BRL=50.500000/11/2", "USD=null/1/0")

	meta := summary.Meta
	if meta.DataCompleteness.Status != CompletenessPartial {
		t.Fatalf("completude deveria ser partial: %+v", meta.DataCompleteness)
	}
	reasons := strings.Join(meta.DataCompleteness.Reasons, " | ")
	for _, expected := range []string{"Valor líquido desconhecido em 1 de 4 registro(s) de receita",
		"Taxa desconhecida em 1 de 4 registro(s) de receita"} {
		if !strings.Contains(reasons, expected) {
			t.Fatalf("motivo ausente %q em: %s", expected, reasons)
		}
	}
	if meta.LastDataAt == nil || time.Since(*meta.LastDataAt) > 10*time.Minute {
		t.Fatalf("last_data_at deveria refletir a entrada recente dos dados: %v", meta.LastDataAt)
	}

	// Valor de borda somado sem perda.
	edge := dbtest.NewFixture(t, e.admin)
	e.tx(edge, txSeed{Gross: "99999999999999.999999", Net: str("99999999999999.999999")})
	e.tx(edge, txSeed{Gross: "0.000001", Net: str("0.000001")})
	edgeSummary := e.summary(edge.Scope(), nil)
	assertValues(t, "borda", indicator(t, edgeSummary, "gross_revenue").Values, "BRL=100000000000000.000000/2/2")
	assertValues(t, "borda líquida", indicator(t, edgeSummary, "net_revenue").Values, "BRL=100000000000000.000000/2/2")

	// Filtros da tela valem para os indicadores.
	usd := e.summary(fx.Scope(), url.Values{"currency": {"USD"}})
	assertValues(t, "receita USD", indicator(t, usd, "gross_revenue").Values, "USD=500.000000/1/1")
	assertValues(t, "despesas USD", indicator(t, usd, "expenses").Values)
	assertValues(t, "movimentação USD", indicator(t, usd, "bank_inflows").Values, "USD=480.000000/1/1")

	// Filtro que não existe em movimentações: o número fica indisponível, não é mostrado ignorando o filtro.
	byKind := e.summary(fx.Scope(), url.Values{"kind": {"sale"}})
	bank := indicator(t, byKind, "bank_inflows")
	if bank.Available || bank.Reason == nil || !strings.Contains(*bank.Reason, "kind") || len(bank.Values) != 0 {
		t.Fatalf("movimentação com filtro de tipo deveria ficar indisponível: %+v", bank)
	}
	assertValues(t, "receita só vendas", indicator(t, byKind, "gross_revenue").Values, "BRL=1000.000000/1/1", "USD=500.000000/1/1")

	// Filtro de saída: receita não tem registro possível — estado vazio, sem drilldown.
	outflow := indicator(t, e.summary(fx.Scope(), url.Values{"direction": {"outflow"}}), "gross_revenue")
	if !outflow.Available || len(outflow.Values) != 0 || outflow.Drilldown != nil {
		t.Fatalf("receita com filtro de saída deveria vir vazia: %+v", outflow)
	}
}

func TestDrilldownReproducesEveryNumber(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	seedPortfolio(e, fx)

	for name, query := range map[string]url.Values{
		"sem filtro":   nil,
		"com período":  {"date_from": {"2026-09-01"}, "date_to": {"2026-09-30"}, "company_id": {fx.CompanyID.String()}},
		"com situação": {"status": {"settled,pending"}, "kind": {"sale,charge,fee,payment,tax"}},
	} {
		t.Run(name, func(t *testing.T) {
			e.t = t
			summary := e.summary(fx.Scope(), query)
			checked := 0
			check := func(label string, values []Value, drill *Drilldown) {
				if drill == nil {
					if len(values) > 0 {
						t.Fatalf("%s tem valor mas não tem drilldown", label)
					}
					return
				}
				got := e.sumByDrilldown(fx.Scope(), drill)
				// O drilldown de taxas embutidas restringe aos registros com taxa informada: o conjunto é
				// menor que o do indicador, mas a soma é a mesma.
				sameSet := drill.Filters["has_fee"] == nil
				if sameSet && len(got) != len(values) {
					t.Fatalf("%s: drilldown devolve %d moedas, indicador %d", label, len(got), len(values))
				}
				for _, value := range values {
					row := got[value.Currency]
					if sameSet && row.records != value.RecordCount {
						t.Fatalf("%s %s: drilldown com %d registros, indicador com %d", label, value.Currency, row.records, value.RecordCount)
					}
					switch {
					case value.Amount == nil && row.sum != nil:
						t.Fatalf("%s %s: indicador desconhecido, drilldown soma %s", label, value.Currency, *row.sum)
					case value.Amount != nil && (row.sum == nil || !decimal.RequireFromString(*row.sum).Equal(decimal.RequireFromString(*value.Amount))):
						t.Fatalf("%s %s: indicador %s, drilldown %v", label, value.Currency, *value.Amount, deref(row.sum))
					}
					checked++
				}
			}
			for _, item := range summary.Indicators {
				if !item.Available {
					continue
				}
				if len(item.Components) == 0 {
					check(item.Key, item.Values, item.Drilldown)
					continue
				}
				for _, part := range item.Components {
					check(item.Key+"."+part.Key, part.Values, part.Drilldown)
				}
			}
			if checked < 8 {
				t.Fatalf("poucos números conferidos pelo drilldown: %d", checked)
			}
		})
	}
}

type drillRow struct {
	records int64
	sum     *string
}

// sumByDrilldown aplica os filtros do drilldown pelo caminho da listagem e soma o campo indicado.
func (e *env) sumByDrilldown(scope db.Scope, drill *Drilldown) map[string]drillRow {
	e.t.Helper()
	// Ida e volta por JSON, como o frontend faria.
	var filters map[string]any
	if err := json.Unmarshal([]byte(jsonText(drill.Filters)), &filters); err != nil {
		e.t.Fatal(err)
	}
	filter, errs := txfilter.FromCanonical(filters)
	if len(errs) > 0 {
		e.t.Fatalf("filtros de drilldown inválidos: %+v", errs)
	}
	var query string
	var args []any
	switch drill.Resource {
	case "transactions":
		where, a := filter.Where("t", 1)
		query, args = `SELECT t.currency::text, count(*), sum(t.`+drill.AmountField+`)::text FROM transactions t WHERE `+where+` GROUP BY 1`, a
	case "financial_movements":
		mf := buildMovementFilter(filter, "m", 1)
		if len(mf.Unsupported) > 0 {
			e.t.Fatalf("drilldown de movimentações com filtro não suportado: %v", mf.Unsupported)
		}
		query, args = `SELECT m.currency::text, count(*), sum(m.`+drill.AmountField+`)::text FROM financial_movements m WHERE `+mf.Where+` GROUP BY 1`, mf.Args
	default:
		e.t.Fatalf("recurso de drilldown desconhecido: %s", drill.Resource)
	}
	out := map[string]drillRow{}
	err := e.app.InScope(ctxT(e.t), scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var currency string
			var row drillRow
			if err := rows.Scan(&currency, &row.records, &row.sum); err != nil {
				return err
			}
			out[currency] = row
		}
		return rows.Err()
	})
	if err != nil {
		e.t.Fatalf("consulta de drilldown falhou: %v", err)
	}
	return out
}

func TestCompletenessStates(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)

	// Só um arquivo pendente, nenhum dado: vazio, com o motivo do arquivo.
	e.ingestion(fx, "awaiting_mapping")
	empty := e.summary(fx.Scope(), nil).Meta.DataCompleteness
	if empty.Status != CompletenessEmpty || !strings.Contains(strings.Join(empty.Reasons, " "), "1 aguardando mapeamento") {
		t.Fatalf("vazio com arquivo pendente: %+v", empty)
	}

	// Dado completo numa conta, mas há arquivo pendente: parcial.
	e.tx(fx, txSeed{Gross: "10.000000", Net: str("9.000000"), Fee: str("1.000000"), AccountID: &fx.AccountID})
	partial := e.summary(fx.Scope(), nil).Meta.DataCompleteness
	if partial.Status != CompletenessPartial || len(partial.Reasons) != 1 {
		t.Fatalf("parcial por arquivo pendente: %+v", partial)
	}

	// Arquivo importado deixa de contar; tudo conhecido e conta com registro: completo.
	if _, err := e.admin.Exec(context.Background(),
		`UPDATE ingestions SET status = 'imported', imported_at = now() WHERE client_id = $1`, fx.ClientID); err != nil {
		t.Fatal(err)
	}
	complete := e.summary(fx.Scope(), nil).Meta.DataCompleteness
	if complete.Status != CompletenessComplete || len(complete.Reasons) != 0 {
		t.Fatalf("completo: %+v", complete)
	}

	// Num período em que a conta não tem registro, mas a empresa tem: conta sem cobertura.
	e.tx(fx, txSeed{Gross: "10.000000", Net: str("9.000000"), Fee: str("1.000000"), At: defaultAt.AddDate(0, 1, 0)})
	idle := e.summary(fx.Scope(), url.Values{"date_from": {"2026-10-01"}, "date_to": {"2026-10-31"}}).Meta.DataCompleteness
	if idle.Status != CompletenessPartial || !strings.Contains(strings.Join(idle.Reasons, " "), "1 conta(s) ativa(s) sem nenhum registro no período: Conta Teste") {
		t.Fatalf("conta sem registro no período: %+v", idle)
	}
}

func seriesOf(t *testing.T, chart *Chart, key, currency string) Series {
	t.Helper()
	for _, series := range chart.Series {
		if series.Key == key && series.Currency == currency {
			return series
		}
	}
	t.Fatalf("série %s/%s ausente em %s: %s", key, currency, chart.Key, jsonText(chart.Series))
	return Series{}
}

func points(series Series) string {
	parts := make([]string, 0, len(series.Points))
	for _, p := range series.Points {
		amount := "null"
		if p.Amount != nil {
			amount = *p.Amount
		}
		x := deref(p.X)
		if p.Label != nil {
			x = *p.Label
		}
		parts = append(parts, x+"="+amount+"/"+jsonText(p.RecordCount)+"/"+jsonText(p.KnownCount))
	}
	return strings.Join(parts, " ")
}

func assertPoints(t *testing.T, chart *Chart, key, currency, want string) {
	t.Helper()
	if got := points(seriesOf(t, chart, key, currency)); got != want {
		t.Fatalf("%s %s/%s: %s; esperado %s", chart.Key, key, currency, got, want)
	}
}

func TestChartsGroupByLocalDayAndUseOnlyRealData(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)

	// 23:30 de 10/11 em São Paulo é 02:30 UTC de 11/11: o ponto pertence ao dia 10 local.
	lateNight := time.Date(2026, 11, 11, 2, 30, 0, 0, time.UTC)
	nextMorning := time.Date(2026, 11, 11, 13, 0, 0, 0, time.UTC)
	e.tx(fx, txSeed{Gross: "100.000000", Net: str("95.000000"), Fee: str("5.000000"), At: lateNight, AccountID: &fx.AccountID})
	e.tx(fx, txSeed{Gross: "40.000000", At: nextMorning})
	e.tx(fx, txSeed{Gross: "10.000000", Direction: "outflow", Kind: "fee", At: nextMorning, AccountID: &fx.AccountID})
	e.tx(fx, txSeed{Gross: "25.000000", Direction: "outflow", Kind: "payment", At: nextMorning})
	e.tx(fx, txSeed{Gross: "7.000000", Currency: "USD", At: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)})
	e.movement(fx, "inflow", "95.000000", "BRL", lateNight)
	e.movement(fx, "outflow", "35.000000", "BRL", nextMorning)
	e.tx(other, txSeed{Gross: "5000.000000", At: nextMorning})

	scope := fx.Scope()
	november := url.Values{"date_from": {"2026-11-01"}, "date_to": {"2026-11-30"}}

	cash := e.chart(scope, "cash_flow", november, "day")
	if cash.Kind != ChartTimeSeries || deref(cash.Granularity) != "day" || !cash.Available {
		t.Fatalf("cash_flow: %+v", cash)
	}
	assertPoints(t, cash, "inflow", "BRL", "2026-11-10=100.000000/1/1 2026-11-11=40.000000/1/1")
	assertPoints(t, cash, "outflow", "BRL", "2026-11-11=35.000000/2/2")
	assertPoints(t, cash, "inflow", "USD", "2026-11-20=7.000000/1/1")
	if len(cash.Series) != 3 {
		t.Fatalf("cash_flow deveria ter 3 séries (sem série vazia para saída em USD): %s", jsonText(cash.Series))
	}

	// Semana começa na segunda-feira (09/11/2026); mês em 01/11.
	assertPoints(t, e.chart(scope, "cash_flow", november, "week"), "inflow", "BRL", "2026-11-09=140.000000/2/2")
	assertPoints(t, e.chart(scope, "cash_flow", november, "month"), "inflow", "BRL", "2026-11-01=140.000000/2/2")
	if auto := e.chart(scope, "cash_flow", november, ""); deref(auto.Granularity) != "day" {
		t.Fatalf("granularidade automática para 11 dias de dado deveria ser day: %v", deref(auto.Granularity))
	}

	gross := e.chart(scope, "gross_vs_net", november, "day")
	assertPoints(t, gross, "gross", "BRL", "2026-11-10=100.000000/1/1 2026-11-11=40.000000/1/1")
	// No dia 11 o líquido é desconhecido: ponto com amount nulo e known_count zero, nunca zero.
	assertPoints(t, gross, "net", "BRL", "2026-11-10=95.000000/1/1 2026-11-11=null/1/0")

	bank := e.chart(scope, "bank_movements", november, "day")
	assertPoints(t, bank, "inflow", "BRL", "2026-11-10=95.000000/1/1")
	assertPoints(t, bank, "outflow", "BRL", "2026-11-11=35.000000/1/1")
	if filtered := e.chart(scope, "bank_movements", url.Values{"status": {"settled"}}, ""); filtered.Available || filtered.Reason == nil {
		t.Fatalf("bank_movements com filtro de situação deveria ficar indisponível: %+v", filtered)
	}

	fees := e.chart(scope, "fees_by_account", november, "")
	if fees.Kind != ChartCategory || fees.Granularity != nil {
		t.Fatalf("fees_by_account: %+v", fees)
	}
	embedded := seriesOf(t, fees, "embedded_fees", "BRL")
	if len(embedded.Points) != 1 || deref(embedded.Points[0].X) != fx.AccountID.String() ||
		!strings.Contains(deref(embedded.Points[0].Label), "Banco Teste") || deref(embedded.Points[0].Amount) != "5.000000" {
		t.Fatalf("taxas embutidas por conta: %s", jsonText(embedded))
	}
	if entries := seriesOf(t, fees, "fee_transactions", "BRL"); deref(entries.Points[0].Amount) != "10.000000" {
		t.Fatalf("lançamentos de taxa por conta: %s", jsonText(entries))
	}

	expenses := e.chart(scope, "expenses_by_kind", november, "")
	assertPoints(t, expenses, "expenses", "BRL", "Taxa=10.000000/1/1 Pagamento=25.000000/1/1")

	// Restrito à carteira: só o próprio cliente; o volume do outro cliente não aparece.
	byClient := e.chart(scope, "by_client", november, "")
	volume := seriesOf(t, byClient, "volume", "BRL")
	if len(volume.Points) != 1 || deref(volume.Points[0].X) != fx.ClientID.String() || deref(volume.Points[0].Amount) != "175.000000" {
		t.Fatalf("by_client não respeitou a carteira: %s", jsonText(volume))
	}
	both := db.Scope{UserID: scope.UserID, ClientIDs: []uuid.UUID{fx.ClientID, other.ClientID}}
	if two := seriesOf(t, e.chart(both, "by_client", november, ""), "volume", "BRL"); len(two.Points) != 2 {
		t.Fatalf("by_client com dois clientes na carteira: %s", jsonText(two))
	}
	byCompany := seriesOf(t, e.chart(scope, "by_company", november, ""), "volume", "BRL")
	if len(byCompany.Points) != 1 || deref(byCompany.Points[0].X) != fx.CompanyID.String() {
		t.Fatalf("by_company: %s", jsonText(byCompany))
	}

	// Sem dado no recorte: série vazia, nunca pontos com zero.
	for _, key := range []string{"cash_flow", "gross_vs_net", "fees_by_account", "expenses_by_kind", "bank_movements", "by_client", "by_company"} {
		chart := e.chart(scope, key, url.Values{"date_from": {"2020-01-01"}, "date_to": {"2020-01-31"}}, "")
		if !chart.Available || len(chart.Series) != 0 || !strings.Contains(jsonText(chart), `"series":[]`) ||
			chart.Meta.DataCompleteness.Status != CompletenessEmpty || chart.Label == "" || chart.Definition == "" {
			t.Fatalf("gráfico %s sem dado deveria vir com series vazia: %s", key, jsonText(chart))
		}
	}

	// Gráficos de fases futuras: indisponíveis com motivo.
	for _, spec := range futureCharts {
		chart := e.chart(scope, spec.Key, november, "")
		if chart.Available || chart.Reason == nil || !strings.Contains(*chart.Reason, "Fase") || len(chart.Series) != 0 {
			t.Fatalf("gráfico futuro %s deveria estar indisponível: %+v", spec.Key, chart)
		}
	}

	// Teto de pontos: dois anos por dia não cabem.
	e.tx(fx, txSeed{Gross: "1.000000", At: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)})
	if _, err := e.repo.Chart(ctxT(t), scope, "cash_flow", txfilter.Filter{}, "day", time.Now()); err != errTooManyPoints {
		t.Fatalf("esperado errTooManyPoints, veio %v", err)
	}
	if auto := e.chart(scope, "cash_flow", nil, ""); deref(auto.Granularity) != "month" {
		t.Fatalf("granularidade automática para quase três anos deveria ser month: %v", deref(auto.Granularity))
	}
	if _, err := e.repo.Chart(ctxT(t), scope, "inexistente", txfilter.Filter{}, "", time.Now()); err != errUnknownChart {
		t.Fatalf("esperado errUnknownChart, veio %v", err)
	}
}

func (e *env) router(principal *identity.Principal) http.Handler {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/api/v1", func(c *gin.Context) { c.Set("principal", principal) })
	NewHandler(e.repo).Register(group)
	return engine
}

func get(handler http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil))
	return rec
}

func TestHTTPDashboard(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)
	seedPortfolio(e, fx)
	e.tx(other, txSeed{Gross: "1.000000", Currency: "EUR", Kind: "refund", Status: "disputed"})

	analyst := e.router(&identity.Principal{UserID: fx.UserID, Status: "active",
		Permissions: []string{"transactions.read"}, ClientIDs: []uuid.UUID{fx.ClientID}})
	noPermission := e.router(&identity.Principal{UserID: fx.UserID, Status: "active",
		Permissions: []string{"reports.read"}, ClientIDs: []uuid.UUID{fx.ClientID}})

	for _, path := range []string{"/dashboard/summary", "/dashboard/charts/cash_flow", "/dashboard/filters"} {
		if rec := get(noPermission, path); rec.Code != http.StatusForbidden {
			t.Fatalf("%s sem transactions.read = %d", path, rec.Code)
		}
	}

	rec := get(analyst, "/dashboard/summary?date_from=2026-09-01&date_to=2026-09-30&currency=brl")
	if rec.Code != http.StatusOK {
		t.Fatalf("summary = %d %s", rec.Code, rec.Body.String())
	}
	var summary Summary
	if err := json.Unmarshal(rec.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	assertValues(t, "gross_revenue via HTTP", indicator(t, &summary, "gross_revenue").Values, "BRL=1250.250001/3/3")
	if summary.Meta.Filters["currency"] != "BRL" || deref(summary.Meta.Period.To) != "2026-09-30" {
		t.Fatalf("meta via HTTP: %+v", summary.Meta)
	}
	// O valor trafega como string decimal, nunca como número JSON.
	if !strings.Contains(rec.Body.String(), `"amount":"1250.250001"`) {
		t.Fatalf("amount deveria ser string decimal: %s", rec.Body.String())
	}

	// O escopo vem do token: pedir o cliente de outra carteira devolve estado vazio, não os dados dele.
	foreign := get(analyst, "/dashboard/summary?client_id="+other.ClientID.String())
	var foreignSummary Summary
	if err := json.Unmarshal(foreign.Body.Bytes(), &foreignSummary); err != nil || foreign.Code != http.StatusOK {
		t.Fatalf("summary de outra carteira = %d", foreign.Code)
	}
	if foreignSummary.Meta.DataCompleteness.Status != CompletenessEmpty || len(indicator(t, &foreignSummary, "financial_volume").Values) != 0 {
		t.Fatalf("dados de outra carteira vazaram: %s", foreign.Body.String())
	}

	for path, want := range map[string]int{
		"/dashboard/summary?date_from=ontem":                   http.StatusUnprocessableEntity,
		"/dashboard/summary?direction=lateral":                 http.StatusUnprocessableEntity,
		"/dashboard/charts/cash_flow?granularity=year":         http.StatusUnprocessableEntity,
		"/dashboard/charts/nao_existe":                         http.StatusNotFound,
		"/dashboard/charts/cash_flow?granularity=month":        http.StatusOK,
		"/dashboard/charts/recovery":                           http.StatusOK,
		"/dashboard/charts/by_client?date_from=2026-09-01":     http.StatusOK,
		"/dashboard/filters?client_id=" + fx.ClientID.String(): http.StatusOK,
	} {
		if rec := get(analyst, path); rec.Code != want {
			t.Fatalf("%s = %d; esperado %d: %s", path, rec.Code, want, rec.Body.String())
		}
	}

	rec = get(analyst, "/dashboard/filters")
	var options FilterOptions
	if err := json.Unmarshal(rec.Body.Bytes(), &options); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("filters = %d %s", rec.Code, rec.Body.String())
	}
	if len(options.Clients) != 1 || options.Clients[0].ID != fx.ClientID.String() || options.Clients[0].Name == "" {
		t.Fatalf("clientes deveriam ser só os da carteira: %+v", options.Clients)
	}
	if len(options.Companies) != 1 || options.Companies[0].ID != fx.CompanyID.String() ||
		len(options.Accounts) != 1 || options.Accounts[0].ID != fx.AccountID.String() || options.Accounts[0].InstitutionName != "Banco Teste" {
		t.Fatalf("empresas e contas: %+v %+v", options.Companies, options.Accounts)
	}
	if strings.Join(options.Currencies, ",") != "BRL,USD" {
		t.Fatalf("moedas presentes: %v (EUR é de outra carteira)", options.Currencies)
	}
	keys := func(list []Option) string {
		out := make([]string, 0, len(list))
		for _, item := range list {
			if item.Label == "" {
				t.Fatalf("opção %s sem rótulo", item.Key)
			}
			out = append(out, item.Key)
		}
		return strings.Join(out, ",")
	}
	// Só o que existe nos dados da carteira, na ordem do domínio (refund e disputed são de outro cliente).
	if got := keys(options.Kinds); got != "sale,charge,payment,transfer,fee,tax,other" {
		t.Fatalf("tipos presentes: %s", got)
	}
	if got := keys(options.Statuses); got != "pending,settled,canceled" {
		t.Fatalf("situações presentes: %s", got)
	}
	if got := keys(options.Directions); got != "inflow,outflow" {
		t.Fatalf("sentidos presentes: %s", got)
	}
	if options.DateRange.Min == nil || !options.DateRange.Min.Equal(defaultAt) || !options.DateRange.Max.Equal(defaultAt.Add(time.Hour)) {
		t.Fatalf("intervalo de datas com dado: %+v", options.DateRange)
	}
	if strings.Contains(rec.Body.String(), "account_number") {
		t.Fatalf("opções de filtro expõem número de conta")
	}

	// Carteira sem nenhum dado: listas vazias (nunca null) e intervalo nulo.
	nobody := e.router(&identity.Principal{UserID: fx.UserID, Status: "active", Permissions: []string{"transactions.read"}})
	empty := get(nobody, "/dashboard/filters").Body.String()
	for _, expected := range []string{`"clients":[]`, `"companies":[]`, `"accounts":[]`, `"currencies":[]`, `"kinds":[]`, `"min":null`, `"max":null`} {
		if !strings.Contains(empty, expected) {
			t.Fatalf("opções vazias deveriam conter %s: %s", expected, empty)
		}
	}
}
