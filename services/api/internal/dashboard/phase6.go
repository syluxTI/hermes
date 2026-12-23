package dashboard

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

// Indicador e gráfico de divergências (conciliação, Fase 6).
//
// "Valor divergente" não é critério novo: é o que o motor de conciliação já registrou. O conjunto são
// os resultados VIGENTES (active) de reconciliation_items classificados como "divergent" (BR-025) ou
// "critical_inconsistency" (BR-030 — divergência material ou identidade de valores rompida, BR-004).
// O número é a soma, por moeda, do MÓDULO de amount_difference: a diferença é gravada com sinal
// (movimentação − valor esperado) e somá-la com sinal faria divergências opostas se anularem.
// Resultado encerrado (substituído, desfeito ou rejeitado) não entra; decisão humana de aprovar não
// retira o resultado do conjunto, porque o estado dele continua sendo divergente.

const (
	divergentIndicatorKey = "divergent_amounts"
	divergencesChartKey   = "divergences"
)

var divergentStatuses = []string{"divergent", "critical_inconsistency"}

var divergentStatusLabels = map[string]string{
	"divergent": "Divergente", "critical_inconsistency": "Inconsistência crítica",
}

const divergentDefinition = "Soma, em módulo, da diferença de valor registrada nos resultados vigentes da conciliação " +
	"classificados como divergente ou inconsistência crítica, pela data do registro conciliado. A diferença é a que o motor " +
	"gravou (movimentação menos valor esperado); resultados encerrados não entram."

var divergencesChart = chartSpec{divergencesChartKey, "Divergências",
	"Por período, a soma em módulo da diferença de valor dos resultados vigentes da conciliação, em séries separadas para " +
		"divergente e inconsistência crítica, pela data do registro conciliado.",
	ChartTimeSeries}

// divergenceDay é a data civil (fuso da instância) de um resultado: a da transação mais antiga que o
// compõe e, se não houver transação, a da movimentação mais antiga. O resultado em si não tem data
// de fato, só a de quando foi gravado.
var divergenceDay = `(SELECT (coalesce(min(t.occurred_at), min(m.occurred_at)) AT TIME ZONE '` + txfilter.InstanceTimezone + `')::date
	   FROM reconciliation_item_members mb
	   LEFT JOIN transactions t ON t.id = mb.transaction_id
	   LEFT JOIN financial_movements m ON m.id = mb.movement_id
	  WHERE mb.item_id = x.id)`

// memberExists reproduz o critério da listagem de resultados (reconciliation.ListItems): o resultado
// pertence à empresa ou à conta quando algum registro que o compõe pertence.
func memberExists(column, param string) string {
	return `EXISTS (SELECT 1 FROM reconciliation_item_members mb
		LEFT JOIN transactions t ON t.id = mb.transaction_id
		LEFT JOIN financial_movements m ON m.id = mb.movement_id
		WHERE mb.item_id = x.id AND (t.` + column + ` = ` + param + `::uuid OR m.` + column + ` = ` + param + `::uuid))`
}

// phase6Filter traduz o filtro da tela para os resultados da conciliação. Como na Fase 7, filtro que
// o resultado não tem torna o número indisponível em vez de ser ignorado.
type phase6Filter struct {
	ClientID, CompanyID, AccountID string
	Currency                       string
	DateFrom, DateTo               string
	Unsupported                    []string
}

func buildPhase6Filter(f txfilter.Filter) phase6Filter {
	var out phase6Filter
	canonical := f.Canonical()
	if f.ClientID != nil {
		out.ClientID = f.ClientID.String()
	}
	if f.CompanyID != nil {
		out.CompanyID = f.CompanyID.String()
	}
	if f.FinancialAccountID != nil {
		out.AccountID = f.FinancialAccountID.String()
	}
	out.Currency = f.Currency
	day := func(key string) string {
		raw, _ := canonical[key].(string)
		if raw == "" {
			return ""
		}
		if _, err := time.Parse(time.DateOnly, raw); err != nil {
			out.Unsupported = append(out.Unsupported, key+" com hora (use AAAA-MM-DD)")
			return ""
		}
		return raw
	}
	out.DateFrom, out.DateTo = day("date_from"), day("date_to")
	if (f.DateFrom != nil || f.DateTo != nil) && f.DateField != "" && f.DateField != "occurred_at" {
		out.Unsupported = append(out.Unsupported, "date_field")
	}
	for key, set := range map[string]bool{
		"ingestion_id": f.IngestionID != nil,
		"direction":    len(f.Directions) > 0, "kind": len(f.Kinds) > 0, "status": len(f.Statuses) > 0,
		"reconciliation_status": len(f.ReconciliationStatus) > 0, "source_kind": len(f.SourceKinds) > 0,
		"min_amount": f.MinAmount != nil, "max_amount": f.MaxAmount != nil, "q": f.Query != "", "has_fee": f.HasFee != nil,
	} {
		if set {
			out.Unsupported = append(out.Unsupported, key)
		}
	}
	sortStrings(out.Unsupported)
	return out
}

func (p phase6Filter) unavailableReason() *string {
	if len(p.Unsupported) == 0 {
		return nil
	}
	return strPtr("Os filtros " + strings.Join(p.Unsupported, ", ") + " não existem nos resultados da conciliação. " +
		"Remova-os para ver este número; ele não é exibido ignorando um filtro aplicado na tela.")
}

func (p phase6Filter) where() (string, []any) {
	conds := []string{"x.active", inList("x.status", divergentStatuses)}
	var args []any
	next := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if p.ClientID != "" {
		conds = append(conds, "x.client_id = "+next(p.ClientID)+"::uuid")
	}
	if p.CompanyID != "" {
		conds = append(conds, memberExists("company_id", next(p.CompanyID)))
	}
	if p.AccountID != "" {
		conds = append(conds, memberExists("financial_account_id", next(p.AccountID)))
	}
	if p.Currency != "" {
		conds = append(conds, "x.currency = "+next(p.Currency))
	}
	if p.DateFrom != "" {
		conds = append(conds, divergenceDay+" >= "+next(p.DateFrom)+"::date")
	}
	if p.DateTo != "" {
		conds = append(conds, divergenceDay+" <= "+next(p.DateTo)+"::date")
	}
	return strings.Join(conds, " AND "), args
}

// drilldown aponta para a listagem de resultados vigentes (GET /reconciliation/items). date_from e
// date_to vão junto para que a tela de destino saiba que o número tinha período: a listagem de
// resultados não filtra por data, e a tela avisa em vez de fingir que o recorte é o mesmo.
func (p phase6Filter) drilldown() *Drilldown {
	filters := map[string]any{"status": divergentStatuses}
	for key, value := range map[string]string{"client_id": p.ClientID, "company_id": p.CompanyID,
		"financial_account_id": p.AccountID, "currency": p.Currency, "date_from": p.DateFrom, "date_to": p.DateTo} {
		if value != "" {
			filters[key] = value
		}
	}
	return &Drilldown{Resource: "reconciliation/items", Filters: filters, AmountField: "amount_difference"}
}

func phase6IndicatorValues(ctx context.Context, tx pgx.Tx, f txfilter.Filter) ([]Indicator, error) {
	item := Indicator{Key: divergentIndicatorKey, Label: "Valores divergentes", Definition: divergentDefinition,
		Values: []Value{}, Components: []Component{}}
	filter := buildPhase6Filter(f)
	if reason := filter.unavailableReason(); reason != nil {
		item.Reason = reason
		return []Indicator{item}, nil
	}
	where, args := filter.where()
	rows, err := tx.Query(ctx, `SELECT x.currency::text, sum(abs(x.amount_difference))::text, count(*), count(x.amount_difference)
		FROM reconciliation_items x WHERE `+where+` GROUP BY 1 ORDER BY 1`, args...)
	if err != nil {
		return nil, fmt.Errorf("indicador %s: %w", divergentIndicatorKey, err)
	}
	defer rows.Close()
	for rows.Next() {
		var v Value
		if err := rows.Scan(&v.Currency, &v.Amount, &v.RecordCount, &v.KnownCount); err != nil {
			return nil, err
		}
		item.Values = append(item.Values, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	item.Available = true
	// Estado vazio não tem drilldown: não há registro a mostrar.
	if len(item.Values) > 0 {
		item.Drilldown = filter.drilldown()
	}
	return []Indicator{item}, nil
}

// phase6Chart calcula o gráfico de divergências; ok é falso quando a chave não é dele.
func phase6Chart(ctx context.Context, tx pgx.Tx, key string, f txfilter.Filter, granularity string) (*Chart, bool, error) {
	if key != divergencesChartKey {
		return nil, false, nil
	}
	spec := divergencesChart
	chart := &Chart{Key: spec.Key, Label: spec.Label, Definition: spec.Definition, Kind: spec.Kind, Series: []Series{}}
	filter := buildPhase6Filter(f)
	if reason := filter.unavailableReason(); reason != nil {
		chart.Reason = reason
		return chart, true, nil
	}
	chart.Available = true
	if granularity == "" {
		granularity = "month"
	}
	chart.Granularity = &granularity
	where, args := filter.where()
	// granularity já foi validada contra a lista fixa (day, week, month) pelo handler.
	rows, err := tx.Query(ctx, `SELECT x.status, x.currency::text,
			to_char(date_trunc('`+granularity+`', (`+divergenceDay+`)::timestamp), 'YYYY-MM-DD') AS bucket,
			sum(abs(x.amount_difference))::text, count(*), count(x.amount_difference)
		FROM reconciliation_items x WHERE `+where+` GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, args...)
	if err != nil {
		return nil, true, fmt.Errorf("gráfico %s: %w", key, err)
	}
	defer rows.Close()
	var current *Series
	for rows.Next() {
		var status, currency string
		var point Point
		if err := rows.Scan(&status, &currency, &point.X, &point.Amount, &point.RecordCount, &point.KnownCount); err != nil {
			return nil, true, err
		}
		if current == nil || current.Key != status || current.Currency != currency {
			chart.Series = append(chart.Series, Series{Key: status, Label: divergentStatusLabels[status], Currency: currency, Points: []Point{}})
			current = &chart.Series[len(chart.Series)-1]
		}
		current.Points = append(current.Points, point)
		if len(current.Points) > maxTimePoints {
			return nil, true, errTooManyPoints
		}
	}
	return chart, true, rows.Err()
}
