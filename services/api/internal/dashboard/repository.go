package dashboard

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

type Repository struct {
	database *db.DB
}

func NewRepository(database *db.DB) *Repository {
	return &Repository{database: database}
}

// movementFilter traduz o filtro da tela para financial_movements. Só os filtros que existem nas
// duas tabelas se aplicam; os demais vêm em Unsupported, e o chamador marca o número como
// indisponível em vez de mostrar um valor que ignora filtro visível na tela.
type movementFilter struct {
	Where       string
	Args        []any
	Unsupported []string
}

func buildMovementFilter(f txfilter.Filter, alias string, firstArg int) movementFilter {
	var out movementFilter
	var conds []string
	next := func(value any) string {
		out.Args = append(out.Args, value)
		return fmt.Sprintf("$%d", firstArg+len(out.Args)-1)
	}
	col := func(name string) string { return alias + "." + name }
	if f.ClientID != nil {
		conds = append(conds, col("client_id")+" = "+next(*f.ClientID))
	}
	if f.CompanyID != nil {
		conds = append(conds, col("company_id")+" = "+next(*f.CompanyID))
	}
	if f.FinancialAccountID != nil {
		conds = append(conds, col("financial_account_id")+" = "+next(*f.FinancialAccountID))
	}
	if f.IngestionID != nil {
		conds = append(conds, col("ingestion_id")+" = "+next(*f.IngestionID))
	}
	if f.DateFrom != nil || f.DateTo != nil {
		if f.DateField != "" && f.DateField != "occurred_at" {
			out.Unsupported = append(out.Unsupported, "date_field")
		}
		if f.DateFrom != nil {
			conds = append(conds, col("occurred_at")+" >= "+next(f.DateFrom.UTC()))
		}
		if f.DateTo != nil {
			conds = append(conds, col("occurred_at")+" < "+next(f.DateTo.UTC()))
		}
	}
	if len(f.Directions) > 0 {
		conds = append(conds, col("direction")+" = ANY("+next(f.Directions)+"::text[])")
	}
	if len(f.SourceKinds) > 0 {
		conds = append(conds, col("source_kind")+" = ANY("+next(f.SourceKinds)+"::text[])")
	}
	if f.Currency != "" {
		conds = append(conds, col("currency")+" = "+next(f.Currency))
	}
	if len(f.Kinds) > 0 {
		out.Unsupported = append(out.Unsupported, "kind")
	}
	if len(f.Statuses) > 0 {
		out.Unsupported = append(out.Unsupported, "status")
	}
	if len(f.ReconciliationStatus) > 0 {
		out.Unsupported = append(out.Unsupported, "reconciliation_status")
	}
	if f.MinAmount != nil {
		out.Unsupported = append(out.Unsupported, "min_amount")
	}
	if f.MaxAmount != nil {
		out.Unsupported = append(out.Unsupported, "max_amount")
	}
	if f.Query != "" {
		out.Unsupported = append(out.Unsupported, "q")
	}
	if f.HasFee != nil {
		out.Unsupported = append(out.Unsupported, "has_fee")
	}
	out.Where = "TRUE"
	if len(conds) > 0 {
		out.Where = strings.Join(conds, " AND ")
	}
	return out
}

func (m movementFilter) unavailableReason() *string {
	if len(m.Unsupported) == 0 {
		return nil
	}
	return strPtr("Os filtros " + strings.Join(m.Unsupported, ", ") + " não existem em movimentações bancárias. " +
		"Remova-os para ver este número; ele não é exibido ignorando um filtro aplicado na tela.")
}

// movementDrilldownFilters devolve os filtros da listagem de movimentações que levam aos registros somados.
func movementDrilldownFilters(f txfilter.Filter, direction string) map[string]any {
	canonical := f.Canonical()
	out := map[string]any{}
	for _, key := range []string{"client_id", "company_id", "financial_account_id", "ingestion_id",
		"date_from", "date_to", "source_kind", "currency"} {
		if value, ok := canonical[key]; ok {
			out[key] = value
		}
	}
	out["direction"] = []string{direction}
	return out
}

// overview reúne o que toda resposta precisa para montar meta: contagens, última entrada de dado
// e os sinais de incompletude.
type overview struct {
	TxCount          int64
	MovementCount    int64
	MovementsApply   bool
	LastDataAt       *time.Time
	RevenueCount     int64
	RevenueNetKnown  int64
	RevenueFeeKnown  int64
	PendingByStatus  map[string]int64
	IdleAccountCount int64
	IdleAccountNames []string
}

func loadOverview(ctx context.Context, tx pgx.Tx, f txfilter.Filter) (overview, error) {
	out := overview{PendingByStatus: map[string]int64{}}

	where, args := f.Where("t", 1)
	rev := revenueComponent.cond("t")
	var last *time.Time
	err := tx.QueryRow(ctx, `
		SELECT count(*), max(t.created_at),
		       count(*) FILTER (WHERE `+rev+`),
		       count(t.net_amount) FILTER (WHERE `+rev+`),
		       count(t.fee_amount) FILTER (WHERE `+rev+`)
		FROM transactions t WHERE `+where, args...).
		Scan(&out.TxCount, &last, &out.RevenueCount, &out.RevenueNetKnown, &out.RevenueFeeKnown)
	if err != nil {
		return out, err
	}
	out.LastDataAt = last

	mf := buildMovementFilter(f, "m", 1)
	out.MovementsApply = len(mf.Unsupported) == 0
	if out.MovementsApply {
		var lastMovement *time.Time
		err := tx.QueryRow(ctx,
			`SELECT count(*), max(m.created_at) FROM financial_movements m WHERE `+mf.Where, mf.Args...).
			Scan(&out.MovementCount, &lastMovement)
		if err != nil {
			return out, err
		}
		if lastMovement != nil && (out.LastDataAt == nil || lastMovement.After(*out.LastDataAt)) {
			out.LastDataAt = lastMovement
		}
	}

	// Arquivos recebidos cujo conteúdo ainda não chegou ao núcleo. Não têm data de lançamento
	// conhecida, então contam para o recorte de cliente, empresa e conta, qualquer que seja o período.
	conds := []string{"i.status = ANY($1::text[])"}
	iargs := []any{pendingIngestionStatuses}
	add := func(column string, value any) {
		iargs = append(iargs, value)
		conds = append(conds, fmt.Sprintf("%s = $%d", column, len(iargs)))
	}
	if f.ClientID != nil {
		add("i.client_id", *f.ClientID)
	}
	if f.CompanyID != nil {
		add("i.company_id", *f.CompanyID)
	}
	if f.FinancialAccountID != nil {
		add("i.financial_account_id", *f.FinancialAccountID)
	}
	if f.IngestionID != nil {
		add("i.id", *f.IngestionID)
	}
	rows, err := tx.Query(ctx,
		`SELECT i.status, count(*) FROM ingestions i WHERE `+strings.Join(conds, " AND ")+` GROUP BY i.status`, iargs...)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var status string
		var count int64
		if err := rows.Scan(&status, &count); err != nil {
			rows.Close()
			return out, err
		}
		out.PendingByStatus[status] = count
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	// Contas ativas do recorte sem nenhuma transação nem movimentação no período.
	period := txfilter.Filter{DateField: f.DateField, DateFrom: f.DateFrom, DateTo: f.DateTo}
	if f.DateField == "competence_date" {
		// Os limites de competência são internos ao txfilter; reconstruí-los pelo próprio pacote.
		canonical := f.Canonical()
		subset := map[string]any{}
		for _, key := range []string{"date_field", "date_from", "date_to"} {
			if value, ok := canonical[key]; ok {
				subset[key] = value
			}
		}
		period, _ = txfilter.FromCanonical(subset)
	}
	aconds := []string{"fa.deleted_at IS NULL", "fa.status = 'active'"}
	var aargs []any
	addAccount := func(column string, value any) {
		aargs = append(aargs, value)
		aconds = append(aconds, fmt.Sprintf("%s = $%d", column, len(aargs)))
	}
	if f.ClientID != nil {
		addAccount("fa.client_id", *f.ClientID)
	}
	if f.CompanyID != nil {
		addAccount("fa.company_id", *f.CompanyID)
	}
	if f.FinancialAccountID != nil {
		addAccount("fa.id", *f.FinancialAccountID)
	}
	periodWhere, periodArgs := period.Where("t", len(aargs)+1)
	aargs = append(aargs, periodArgs...)
	movementPeriod := buildMovementFilter(txfilter.Filter{DateFrom: f.DateFrom, DateTo: f.DateTo}, "m", len(aargs)+1)
	aargs = append(aargs, movementPeriod.Args...)
	err = tx.QueryRow(ctx, `
		SELECT count(*), coalesce((array_agg(fa.display_name ORDER BY fa.display_name))[1:5], '{}')
		FROM financial_accounts fa
		WHERE `+strings.Join(aconds, " AND ")+`
		  AND NOT EXISTS (SELECT 1 FROM transactions t WHERE t.financial_account_id = fa.id AND `+periodWhere+`)
		  AND NOT EXISTS (SELECT 1 FROM financial_movements m WHERE m.financial_account_id = fa.id AND `+movementPeriod.Where+`)`,
		aargs...).Scan(&out.IdleAccountCount, &out.IdleAccountNames)
	return out, err
}

func (o overview) completeness() Completeness {
	var reasons []string
	empty := o.TxCount == 0 && o.MovementCount == 0
	if empty {
		reasons = append(reasons, "Nenhum registro encontrado para os filtros aplicados.")
	}

	var pending int64
	var parts []string
	for _, status := range pendingIngestionStatuses {
		if count := o.PendingByStatus[status]; count > 0 {
			pending += count
			parts = append(parts, fmt.Sprintf("%d %s", count, ingestionLabels[status]))
		}
	}
	if pending > 0 {
		reasons = append(reasons, fmt.Sprintf("%d arquivo(s) recebido(s) cujo conteúdo ainda não entrou no núcleo financeiro: %s.",
			pending, strings.Join(parts, "; ")))
	}
	if !empty {
		if unknown := o.RevenueCount - o.RevenueNetKnown; unknown > 0 {
			reasons = append(reasons, fmt.Sprintf("Valor líquido desconhecido em %d de %d registro(s) de receita: a receita líquida é parcial.",
				unknown, o.RevenueCount))
		}
		if unknown := o.RevenueCount - o.RevenueFeeKnown; unknown > 0 {
			reasons = append(reasons, fmt.Sprintf("Taxa desconhecida em %d de %d registro(s) de receita: taxa ausente não é taxa zero.",
				unknown, o.RevenueCount))
		}
		if o.IdleAccountCount > 0 {
			names := strings.Join(o.IdleAccountNames, ", ")
			if o.IdleAccountCount > int64(len(o.IdleAccountNames)) {
				names += fmt.Sprintf(" e mais %d", o.IdleAccountCount-int64(len(o.IdleAccountNames)))
			}
			reasons = append(reasons, fmt.Sprintf("%d conta(s) ativa(s) sem nenhum registro no período: %s.", o.IdleAccountCount, names))
		}
	}
	status := CompletenessComplete
	switch {
	case empty:
		status = CompletenessEmpty
	case len(reasons) > 0:
		status = CompletenessPartial
	}
	if reasons == nil {
		reasons = []string{}
	}
	return Completeness{Status: status, Reasons: reasons}
}

func buildMeta(f txfilter.Filter, o overview, now time.Time) Meta {
	canonical := f.Canonical()
	period := Period{DateField: f.DateField}
	if period.DateField == "" {
		period.DateField = "occurred_at"
	}
	if value, ok := canonical["date_from"].(string); ok {
		period.From = &value
	}
	if value, ok := canonical["date_to"].(string); ok {
		period.To = &value
	}
	return Meta{
		Period: period, Filters: canonical, Timezone: txfilter.InstanceTimezone,
		GeneratedAt: now.UTC(), LastDataAt: o.LastDataAt, DataCompleteness: o.completeness(),
	}
}

// Summary calcula os indicadores do recorte.
func (r *Repository) Summary(ctx context.Context, scope db.Scope, f txfilter.Filter, now time.Time) (*Summary, error) {
	var summary *Summary
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		over, err := loadOverview(ctx, tx, f)
		if err != nil {
			return err
		}
		indicators, err := transactionIndicatorValues(ctx, tx, f)
		if err != nil {
			return err
		}
		movements, err := movementIndicatorValues(ctx, tx, f)
		if err != nil {
			return err
		}
		indicators = append(indicators, movements...)
		for _, spec := range futureIndicators {
			indicators = append(indicators, Indicator{
				Key: spec.Key, Label: spec.Label, Definition: spec.Definition, Available: false,
				Values: []Value{}, Reason: strPtr(spec.Reason), Components: []Component{},
			})
		}
		divergent, err := phase6IndicatorValues(ctx, tx, f)
		if err != nil {
			return err
		}
		indicators = append(indicators, divergent...)
		phase7, err := phase7IndicatorValues(ctx, tx, f)
		if err != nil {
			return err
		}
		indicators = append(indicators, phase7...)
		summary = &Summary{Indicators: indicators, Meta: buildMeta(f, over, now)}
		return nil
	})
	return summary, err
}

func transactionIndicatorValues(ctx context.Context, tx pgx.Tx, f txfilter.Filter) ([]Indicator, error) {
	// Uma única passada: para cada componente, quantos registros, quantos com o valor conhecido e a soma.
	var selects []string
	var components []componentSpec
	for _, spec := range transactionIndicators {
		for _, component := range spec.Components {
			cond := component.cond("t")
			selects = append(selects,
				`count(*) FILTER (WHERE `+cond+`)`,
				`count(t.`+component.Field+`) FILTER (WHERE `+cond+`)`,
				`(sum(t.`+component.Field+`) FILTER (WHERE `+cond+`))::text`)
			components = append(components, component)
		}
	}
	where, args := f.Where("t", 1)
	rows, err := tx.Query(ctx, `SELECT t.currency::text, `+strings.Join(selects, ", ")+
		` FROM transactions t WHERE `+where+` GROUP BY t.currency ORDER BY t.currency`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	values := make([][]Value, len(components))
	for rows.Next() {
		var currency string
		records := make([]int64, len(components))
		known := make([]int64, len(components))
		sums := make([]*string, len(components))
		dest := []any{&currency}
		for i := range components {
			dest = append(dest, &records[i], &known[i], &sums[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		for i := range components {
			if records[i] == 0 {
				continue
			}
			values[i] = append(values[i], Value{Currency: currency, Amount: sums[i], RecordCount: records[i], KnownCount: known[i]})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var out []Indicator
	index := 0
	for _, spec := range transactionIndicators {
		indicator := Indicator{Key: spec.Key, Label: spec.Label, Definition: spec.Definition, Available: true,
			Values: []Value{}, Components: []Component{}}
		var parts []Component
		for _, component := range spec.Components {
			part := Component{Key: component.Key, Label: component.Label, Values: values[index]}
			if part.Values == nil {
				part.Values = []Value{}
			}
			if narrowed, ok := component.narrow(f); ok {
				part.Drilldown = &Drilldown{Resource: "transactions", Filters: narrowed.Canonical(), AmountField: component.Field}
			}
			parts = append(parts, part)
			index++
		}
		if len(parts) == 1 {
			indicator.Values, indicator.Drilldown = parts[0].Values, parts[0].Drilldown
		} else {
			// Indicador composto: o total é a soma das parcelas por moeda, e cada parcela tem o seu drilldown.
			total, err := sumComponents(parts)
			if err != nil {
				return nil, err
			}
			indicator.Values, indicator.Components = total, parts
		}
		out = append(out, indicator)
	}
	return out, nil
}

// sumComponents soma as parcelas por moeda com decimal exato. Parcela sem valor conhecido não
// contribui; se nenhuma tem valor conhecido, o total da moeda é nulo (desconhecido), nunca zero.
func sumComponents(parts []Component) ([]Value, error) {
	type acc struct {
		sum     decimal.Decimal
		hasSum  bool
		records int64
		known   int64
	}
	byCurrency := map[string]*acc{}
	for _, part := range parts {
		for _, value := range part.Values {
			a := byCurrency[value.Currency]
			if a == nil {
				a = &acc{}
				byCurrency[value.Currency] = a
			}
			a.records += value.RecordCount
			a.known += value.KnownCount
			if value.Amount != nil {
				amount, err := decimal.NewFromString(*value.Amount)
				if err != nil {
					return nil, fmt.Errorf("soma ilegível devolvida pelo banco: %w", err)
				}
				a.sum = a.sum.Add(amount)
				a.hasSum = true
			}
		}
	}
	currencies := make([]string, 0, len(byCurrency))
	for currency := range byCurrency {
		currencies = append(currencies, currency)
	}
	sort.Strings(currencies)
	out := make([]Value, 0, len(currencies))
	for _, currency := range currencies {
		a := byCurrency[currency]
		value := Value{Currency: currency, RecordCount: a.records, KnownCount: a.known}
		if a.hasSum {
			value.Amount = strPtr(a.sum.StringFixed(6))
		}
		out = append(out, value)
	}
	return out, nil
}

func movementIndicatorValues(ctx context.Context, tx pgx.Tx, f txfilter.Filter) ([]Indicator, error) {
	mf := buildMovementFilter(f, "m", 1)
	byDirection := map[string][]Value{}
	if len(mf.Unsupported) == 0 {
		rows, err := tx.Query(ctx, `
			SELECT m.direction, m.currency::text, count(*), sum(m.amount)::text
			FROM financial_movements m WHERE `+mf.Where+`
			GROUP BY m.direction, m.currency ORDER BY m.direction, m.currency`, mf.Args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var direction string
			var value Value
			if err := rows.Scan(&direction, &value.Currency, &value.RecordCount, &value.Amount); err != nil {
				return nil, err
			}
			value.KnownCount = value.RecordCount
			byDirection[direction] = append(byDirection[direction], value)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	var out []Indicator
	for _, spec := range movementIndicators {
		indicator := Indicator{Key: spec.Key, Label: spec.Label, Definition: spec.Definition,
			Values: []Value{}, Components: []Component{}}
		if reason := mf.unavailableReason(); reason != nil {
			indicator.Reason = reason
			out = append(out, indicator)
			continue
		}
		indicator.Available = true
		if values := byDirection[spec.Direction]; values != nil {
			indicator.Values = values
		}
		// Com a tela filtrando o sentido oposto, não há registro possível nem drilldown a oferecer.
		if len(f.Directions) == 0 || containsString(f.Directions, spec.Direction) {
			indicator.Drilldown = &Drilldown{Resource: "financial_movements",
				Filters: movementDrilldownFilters(f, spec.Direction), AmountField: "amount"}
		}
		out = append(out, indicator)
	}
	return out, nil
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

var errUnknownChart = errors.New("gráfico desconhecido")

// errTooManyPoints indica que a granularidade pedida produziria pontos demais para o período.
var errTooManyPoints = errors.New("pontos demais para a granularidade pedida")

const (
	maxTimePoints     = 400
	maxCategoryPoints = 100
)

var granularities = []string{"day", "week", "month"}

// measure é uma série de um gráfico: a soma de Field sobre os registros que satisfazem Cond.
type measure struct {
	Key   string
	Label string
	Field string
	Cond  string
}

// Chart calcula um gráfico. granularity vazio escolhe a mais fina que respeita o teto de pontos.
func (r *Repository) Chart(ctx context.Context, scope db.Scope, key string, f txfilter.Filter, granularity string, now time.Time) (*Chart, error) {
	for _, spec := range futureCharts {
		if spec.Key == key {
			chart := &Chart{Key: spec.Key, Label: spec.Label, Definition: spec.Definition, Kind: ChartTimeSeries,
				Available: false, Reason: strPtr(spec.Reason), Series: []Series{}}
			err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
				over, err := loadOverview(ctx, tx, f)
				chart.Meta = buildMeta(f, over, now)
				return err
			})
			return chart, err
		}
	}
	if key == divergencesChartKey {
		var chart *Chart
		err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			built, _, err := phase6Chart(ctx, tx, key, f, granularity)
			if err != nil {
				return err
			}
			over, err := loadOverview(ctx, tx, f)
			if err != nil {
				return err
			}
			built.Meta = buildMeta(f, over, now)
			chart = built
			return nil
		})
		return chart, err
	}
	for _, candidate := range phase7Charts {
		if candidate.Key != key {
			continue
		}
		var chart *Chart
		err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			built, _, err := phase7Chart(ctx, tx, key, f, granularity)
			if err != nil {
				return err
			}
			over, err := loadOverview(ctx, tx, f)
			if err != nil {
				return err
			}
			built.Meta = buildMeta(f, over, now)
			chart = built
			return nil
		})
		return chart, err
	}
	var spec *chartSpec
	for i := range chartSpecs {
		if chartSpecs[i].Key == key {
			spec = &chartSpecs[i]
		}
	}
	if spec == nil {
		return nil, errUnknownChart
	}

	chart := &Chart{Key: spec.Key, Label: spec.Label, Definition: spec.Definition, Kind: spec.Kind,
		Available: true, Series: []Series{}}
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		over, err := loadOverview(ctx, tx, f)
		if err != nil {
			return err
		}
		chart.Meta = buildMeta(f, over, now)

		where, args := f.Where("t", 1)
		rev := revenueComponent.cond("t")
		switch key {
		case "cash_flow":
			return timeSeries(ctx, tx, chart, transactionSource(f, where, args), granularity, []measure{
				{"inflow", "Entradas", "t.gross_amount", "t.direction = 'inflow'"},
				{"outflow", "Saídas", "t.gross_amount", "t.direction = 'outflow'"},
			})
		case "gross_vs_net":
			return timeSeries(ctx, tx, chart, transactionSource(f, where, args), granularity, []measure{
				{"gross", "Receita bruta", "t.gross_amount", rev},
				{"net", "Receita líquida conhecida", "t.net_amount", rev},
			})
		case "bank_movements":
			mf := buildMovementFilter(f, "m", 1)
			if reason := mf.unavailableReason(); reason != nil {
				chart.Available, chart.Reason = false, reason
				return nil
			}
			source := seriesSource{From: "financial_movements m", Where: mf.Where, Args: mf.Args,
				DateColumn: "m.occurred_at", Currency: "m.currency"}
			return timeSeries(ctx, tx, chart, source, granularity, []measure{
				{"inflow", "Entradas", "m.amount", "m.direction = 'inflow'"},
				{"outflow", "Saídas", "m.amount", "m.direction = 'outflow'"},
			})
		case "fees_by_account":
			return categories(ctx, tx, chart, categorySource{
				From:  "transactions t LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id",
				Where: where, Args: args,
				KeyExpr:   "t.financial_account_id::text",
				LabelExpr: "CASE WHEN fa.id IS NULL THEN 'Sem conta vinculada' ELSE fa.display_name || ' · ' || fa.institution_name END",
			}, []measure{
				{"embedded_fees", "Taxas informadas nas transações", "t.fee_amount", "t.kind <> 'fee'"},
				{"fee_transactions", "Lançamentos de taxa", "t.gross_amount", "t.kind = 'fee'"},
			}, nil)
		case "expenses_by_kind":
			expenses := expensesComponent.cond("t")
			return categories(ctx, tx, chart, categorySource{
				From: "transactions t", Where: where, Args: args, KeyExpr: "t.kind", LabelExpr: "t.kind",
			}, []measure{{"expenses", "Despesas", "t.gross_amount", expenses}}, kindLabels)
		case "by_client":
			return categories(ctx, tx, chart, categorySource{
				From:  "transactions t LEFT JOIN clients cl ON cl.id = t.client_id",
				Where: where, Args: args, KeyExpr: "t.client_id::text",
				LabelExpr: "coalesce(nullif(btrim(cl.trade_name), ''), cl.legal_name, 'Cliente não identificado')",
			}, []measure{{"volume", "Volume financeiro", "t.gross_amount", "TRUE"}}, nil)
		case "by_company":
			return categories(ctx, tx, chart, categorySource{
				From:  "transactions t LEFT JOIN companies co ON co.id = t.company_id",
				Where: where, Args: args, KeyExpr: "t.company_id::text",
				LabelExpr: "coalesce(nullif(btrim(co.trade_name), ''), co.legal_name, 'Empresa não identificada')",
			}, []measure{{"volume", "Volume financeiro", "t.gross_amount", "TRUE"}}, nil)
		}
		return errUnknownChart
	})
	if err != nil {
		return nil, err
	}
	return chart, nil
}

type seriesSource struct {
	From       string
	Where      string
	Args       []any
	DateColumn string
	Civil      bool // a coluna é data civil, sem fuso
	Currency   string
}

// transactionSource agrupa as transações pelo mesmo campo de data usado no filtro da tela.
func transactionSource(f txfilter.Filter, where string, args []any) seriesSource {
	source := seriesSource{From: "transactions t", Where: where, Args: args, DateColumn: "t.occurred_at", Currency: "t.currency"}
	switch f.DateField {
	case "settled_at":
		source.DateColumn = "t.settled_at"
		source.Where += " AND t.settled_at IS NOT NULL"
	case "competence_date":
		source.DateColumn = "t.competence_date"
		source.Civil = true
	}
	return source
}

// bucket devolve o início do período em que o registro cai, no fuso da instância: uma transação
// às 23:30 de São Paulo pertence àquele dia local, ainda que em UTC já seja o dia seguinte.
func (s seriesSource) bucket(granularity string) string {
	local := s.DateColumn + " AT TIME ZONE '" + txfilter.InstanceTimezone + "'"
	if s.Civil {
		local = s.DateColumn + "::timestamp"
	}
	return "to_char(date_trunc('" + granularity + "', " + local + "), 'YYYY-MM-DD')"
}

func timeSeries(ctx context.Context, tx pgx.Tx, chart *Chart, source seriesSource, granularity string, measures []measure) error {
	var first, last *string
	err := tx.QueryRow(ctx, `SELECT min(b), max(b) FROM (SELECT `+source.bucket("day")+` AS b FROM `+source.From+
		` WHERE `+source.Where+`) AS days`, source.Args...).Scan(&first, &last)
	if err != nil {
		return err
	}
	days := 0
	if first != nil && last != nil {
		start, errStart := time.Parse(time.DateOnly, *first)
		end, errEnd := time.Parse(time.DateOnly, *last)
		if errStart != nil || errEnd != nil {
			return fmt.Errorf("intervalo de datas ilegível: %s a %s", *first, *last)
		}
		days = int(end.Sub(start).Hours()/24) + 1
	}
	points := map[string]int{"day": days, "week": days/7 + 2, "month": days/28 + 2}
	if granularity == "" {
		granularity = "month"
		for _, candidate := range []struct {
			name string
			max  int
		}{{"day", 92}, {"week", 731}} {
			if days <= candidate.max {
				granularity = candidate.name
				break
			}
		}
	}
	if points[granularity] > maxTimePoints {
		return errTooManyPoints
	}
	chart.Granularity = &granularity
	if days == 0 {
		return nil
	}

	var selects []string
	for _, m := range measures {
		selects = append(selects,
			`count(*) FILTER (WHERE `+m.Cond+`)`,
			`count(`+m.Field+`) FILTER (WHERE `+m.Cond+`)`,
			`(sum(`+m.Field+`) FILTER (WHERE `+m.Cond+`))::text`)
	}
	rows, err := tx.Query(ctx, `SELECT `+source.bucket(granularity)+` AS bucket, `+source.Currency+`::text AS currency, `+
		strings.Join(selects, ", ")+` FROM `+source.From+` WHERE `+source.Where+
		` GROUP BY 1, 2 ORDER BY 1, 2`, source.Args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	builder := newSeriesBuilder(measures)
	for rows.Next() {
		var bucket, currency string
		records, known, sums, dest := builder.destinations()
		if err := rows.Scan(append([]any{&bucket, &currency}, dest...)...); err != nil {
			return err
		}
		x := bucket
		builder.add(currency, &x, nil, records, known, sums)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	chart.Series = builder.series()
	return nil
}

type categorySource struct {
	From      string
	Where     string
	Args      []any
	KeyExpr   string
	LabelExpr string
}

func categories(ctx context.Context, tx pgx.Tx, chart *Chart, source categorySource, measures []measure, labels map[string]string) error {
	var selects, having []string
	for _, m := range measures {
		selects = append(selects,
			`count(*) FILTER (WHERE `+m.Cond+`)`,
			`count(`+m.Field+`) FILTER (WHERE `+m.Cond+`)`,
			`(sum(`+m.Field+`) FILTER (WHERE `+m.Cond+`))::text`)
		having = append(having, `count(`+m.Field+`) FILTER (WHERE `+m.Cond+`) > 0`)
	}
	// As categorias com mais registros vêm primeiro; acima do teto a resposta é marcada como truncada.
	rows, err := tx.Query(ctx, `SELECT `+source.KeyExpr+` AS key, `+source.LabelExpr+` AS label, t.currency::text AS currency, `+
		strings.Join(selects, ", ")+` FROM `+source.From+` WHERE `+source.Where+
		` GROUP BY 1, 2, 3 HAVING `+strings.Join(having, " OR ")+
		fmt.Sprintf(` ORDER BY count(*) DESC, 2, 1, 3 LIMIT %d`, maxCategoryPoints+1), source.Args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	builder := newSeriesBuilder(measures)
	count := 0
	for rows.Next() {
		var key, label *string
		var currency string
		records, known, sums, dest := builder.destinations()
		if err := rows.Scan(append([]any{&key, &label, &currency}, dest...)...); err != nil {
			return err
		}
		count++
		if count > maxCategoryPoints {
			chart.Truncated = true
			break
		}
		if label != nil && labels != nil {
			if translated, ok := labels[*label]; ok {
				label = &translated
			}
		}
		builder.add(currency, key, label, records, known, sums)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	chart.Series = builder.series()
	return nil
}

// seriesBuilder distribui as linhas agregadas em séries por medida e moeda, preservando a ordem de chegada.
type seriesBuilder struct {
	measures []measure
	index    map[string]int
	out      []Series
}

func newSeriesBuilder(measures []measure) *seriesBuilder {
	return &seriesBuilder{measures: measures, index: map[string]int{}}
}

func (b *seriesBuilder) destinations() (records, known []int64, sums []*string, dest []any) {
	records = make([]int64, len(b.measures))
	known = make([]int64, len(b.measures))
	sums = make([]*string, len(b.measures))
	for i := range b.measures {
		dest = append(dest, &records[i], &known[i], &sums[i])
	}
	return records, known, sums, dest
}

func (b *seriesBuilder) add(currency string, x, label *string, records, known []int64, sums []*string) {
	for i, m := range b.measures {
		if records[i] == 0 {
			continue
		}
		id := m.Key + "|" + currency
		position, ok := b.index[id]
		if !ok {
			position = len(b.out)
			b.index[id] = position
			b.out = append(b.out, Series{Key: m.Key, Label: m.Label, Currency: currency, Points: []Point{}})
		}
		b.out[position].Points = append(b.out[position].Points,
			Point{X: x, Label: label, Amount: sums[i], RecordCount: records[i], KnownCount: known[i]})
	}
}

func (b *seriesBuilder) series() []Series {
	order := map[string]int{}
	for i, m := range b.measures {
		order[m.Key] = i
	}
	out := append([]Series{}, b.out...)
	sort.SliceStable(out, func(i, j int) bool {
		if order[out[i].Key] != order[out[j].Key] {
			return order[out[i].Key] < order[out[j].Key]
		}
		return out[i].Currency < out[j].Currency
	})
	return out
}

// Filters devolve as opções reais dos filtros da tela. clientID e companyID estreitam as listas dependentes.
func (r *Repository) Filters(ctx context.Context, scope db.Scope, f txfilter.Filter) (*FilterOptions, error) {
	out := &FilterOptions{
		Clients: []ClientOption{}, Companies: []CompanyOption{}, Accounts: []AccountOption{}, Currencies: []string{},
		Kinds: []Option{}, Statuses: []Option{}, Directions: []Option{}, ReconciliationStatuses: []Option{},
		SourceKinds: []Option{}, Timezone: txfilter.InstanceTimezone,
		Granularities: []Option{{"day", "Dia"}, {"week", "Semana"}, {"month", "Mês"}},
	}
	// Só cliente e empresa estreitam as opções: as demais listas precisam mostrar tudo que existe ali.
	narrow := txfilter.Filter{ClientID: f.ClientID, CompanyID: f.CompanyID}

	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id::text, coalesce(nullif(btrim(trade_name), ''), legal_name) FROM clients
			WHERE deleted_at IS NULL ORDER BY 2, 1 LIMIT 2000`)
		if err != nil {
			return err
		}
		if out.Clients, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (ClientOption, error) {
			var o ClientOption
			err := row.Scan(&o.ID, &o.Name)
			return o, err
		}); err != nil {
			return err
		}

		conds, args := []string{"deleted_at IS NULL"}, []any{}
		if narrow.ClientID != nil {
			args = append(args, *narrow.ClientID)
			conds = append(conds, fmt.Sprintf("client_id = $%d", len(args)))
		}
		rows, err = tx.Query(ctx, `
			SELECT id::text, client_id::text, coalesce(nullif(btrim(trade_name), ''), legal_name) FROM companies
			WHERE `+strings.Join(conds, " AND ")+` ORDER BY 3, 1 LIMIT 5000`, args...)
		if err != nil {
			return err
		}
		if out.Companies, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (CompanyOption, error) {
			var o CompanyOption
			err := row.Scan(&o.ID, &o.ClientID, &o.Name)
			return o, err
		}); err != nil {
			return err
		}

		if narrow.CompanyID != nil {
			args = append(args, *narrow.CompanyID)
			conds = append(conds, fmt.Sprintf("company_id = $%d", len(args)))
		}
		// O número da conta nunca sai daqui: só nome de exibição e instituição.
		rows, err = tx.Query(ctx, `
			SELECT id::text, client_id::text, company_id::text, display_name, institution_name, kind, currency::text
			FROM financial_accounts WHERE `+strings.Join(conds, " AND ")+` ORDER BY 4, 1 LIMIT 5000`, args...)
		if err != nil {
			return err
		}
		if out.Accounts, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (AccountOption, error) {
			var o AccountOption
			err := row.Scan(&o.ID, &o.ClientID, &o.CompanyID, &o.Name, &o.InstitutionName, &o.Kind, &o.Currency)
			return o, err
		}); err != nil {
			return err
		}

		where, targs := narrow.Where("t", 1)
		mf := buildMovementFilter(narrow, "m", len(targs)+1)
		all := append(append([]any{}, targs...), mf.Args...)
		var minTx, maxTx, minMv, maxMv *time.Time
		err = tx.QueryRow(ctx, `
			SELECT (SELECT min(t.occurred_at) FROM transactions t WHERE `+where+`),
			       (SELECT max(t.occurred_at) FROM transactions t WHERE `+where+`),
			       (SELECT min(m.occurred_at) FROM financial_movements m WHERE `+mf.Where+`),
			       (SELECT max(m.occurred_at) FROM financial_movements m WHERE `+mf.Where+`)`, all...).
			Scan(&minTx, &maxTx, &minMv, &maxMv)
		if err != nil {
			return err
		}
		out.DateRange.Min, out.DateRange.Max = minTx, maxTx
		if minMv != nil && (out.DateRange.Min == nil || minMv.Before(*out.DateRange.Min)) {
			out.DateRange.Min = minMv
		}
		if maxMv != nil && (out.DateRange.Max == nil || maxMv.After(*out.DateRange.Max)) {
			out.DateRange.Max = maxMv
		}

		rows, err = tx.Query(ctx, `
			SELECT DISTINCT 'currency', t.currency::text FROM transactions t WHERE `+where+`
			UNION SELECT DISTINCT 'currency', m.currency::text FROM financial_movements m WHERE `+mf.Where+`
			UNION SELECT DISTINCT 'kind', t.kind FROM transactions t WHERE `+where+`
			UNION SELECT DISTINCT 'status', t.status FROM transactions t WHERE `+where+`
			UNION SELECT DISTINCT 'direction', t.direction FROM transactions t WHERE `+where+`
			UNION SELECT DISTINCT 'direction', m.direction FROM financial_movements m WHERE `+mf.Where+`
			UNION SELECT DISTINCT 'reconciliation_status', t.reconciliation_status FROM transactions t WHERE `+where+`
			UNION SELECT DISTINCT 'source_kind', t.source_kind FROM transactions t WHERE `+where+`
			UNION SELECT DISTINCT 'source_kind', m.source_kind FROM financial_movements m WHERE `+mf.Where, all...)
		if err != nil {
			return err
		}
		present := map[string]map[string]bool{}
		for rows.Next() {
			var group, value string
			if err := rows.Scan(&group, &value); err != nil {
				rows.Close()
				return err
			}
			if present[group] == nil {
				present[group] = map[string]bool{}
			}
			present[group][value] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for currency := range present["currency"] {
			out.Currencies = append(out.Currencies, currency)
		}
		sort.Strings(out.Currencies)
		// A ordem das opções é a do domínio (a mesma do txfilter), não a alfabética.
		options := func(group string, order []string, labels map[string]string) []Option {
			list := []Option{}
			for _, key := range order {
				if present[group][key] {
					list = append(list, Option{Key: key, Label: labels[key]})
				}
			}
			return list
		}
		out.Kinds = options("kind", txfilter.Kinds, kindLabels)
		out.Statuses = options("status", txfilter.Statuses, statusLabels)
		out.Directions = options("direction", txfilter.Directions, directionLabels)
		out.ReconciliationStatuses = options("reconciliation_status", txfilter.ReconciliationStatuses, reconciliationLabels)
		out.SourceKinds = options("source_kind", txfilter.SourceKinds, sourceKindLabels)
		return nil
	})
	return out, err
}
