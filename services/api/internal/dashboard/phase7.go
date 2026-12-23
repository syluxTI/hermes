package dashboard

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

// Indicadores e gráficos da Fase 7 (auditoria, contestação e vazamento).
//
// Cada indicador é a soma de UMA coluna sobre UM conjunto de registros, por moeda, e leva a um
// drilldown que reproduz o número (BR-113). Nenhum deles soma estágios de vazamento diferentes
// (BR-062): "potencialmente recuperável" é só o estágio "validado", e "recuperado" é só o valor
// comprovado em contestação.

// phase7Source é um conjunto de registros da Fase 7. O alias da tabela é sempre x.
type phase7Source struct {
	From string
	// Cond delimita o conjunto; constante do código, nunca entrada do usuário.
	Cond string
	// Date é a expressão de data civil (fuso da instância) pela qual o período filtra.
	Date string
}

type phase7Indicator struct {
	Key        string
	Label      string
	Definition string
	Source     phase7Source
	Amount     string
	// Drilldown: recurso, campo somado, filtros fixos e os nomes dos filtros de data na listagem.
	Resource    string
	AmountField string
	Fixed       map[string]any
	DateFromKey string
	DateToKey   string
}

var recoveredOn = "(x.recovered_at AT TIME ZONE '" + txfilter.InstanceTimezone + "')::date"

var disputedStatuses = []string{"submitted", "in_progress", "partially_recovered", "rejected"}

var phase7Indicators = []phase7Indicator{
	{Key: "audited_amounts", Label: "Valores auditados",
		Definition: "Soma do valor cobrado nos achados vigentes de auditorias aprovadas ou encerradas, pela data do fato. " +
			"É o quanto foi examinado, não o quanto está errado.",
		Source: phase7Source{From: "audit_findings x JOIN audits au ON au.id = x.audit_id",
			Cond: "x.active AND au.status IN ('approved', 'closed')", Date: "x.occurred_on"},
		Amount: "x.charged_value", Resource: "findings", AmountField: "charged_value",
		Fixed:       map[string]any{"audit_status": []string{"approved", "closed"}},
		DateFromKey: "date_from", DateToKey: "date_to"},
	{Key: "disputed_amounts", Label: "Valores em contestação",
		Definition: "Soma do valor reclamado nas contestações com envio registrado e ainda não encerradas nem integralmente " +
			"recuperadas, pela data do envio.",
		Source: phase7Source{From: "disputes x", Cond: inList("x.status", disputedStatuses), Date: "x.sent_on"},
		Amount: "x.claimed_amount", Resource: "disputes", AmountField: "claimed_amount",
		Fixed:       map[string]any{"status": disputedStatuses},
		DateFromKey: "sent_from", DateToKey: "sent_to"},
	{Key: "potentially_recoverable_amounts", Label: "Valores potencialmente recuperáveis",
		Definition: "Soma do valor dos achados de vazamento no estágio \"validado\" (perda confirmada por revisão humana e ainda " +
			"não contestada), pela data do fato. Nunca somada a outro estágio nem ao efetivamente recuperado.",
		Source: phase7Source{From: "leakage_findings x", Cond: "x.active AND x.stage = 'validated'", Date: "x.occurred_on"},
		Amount: "x.amount", Resource: "leakage/findings", AmountField: "amount",
		Fixed:       map[string]any{"stage": []string{"validated"}},
		DateFromKey: "date_from", DateToKey: "date_to"},
	{Key: "recovered_amounts", Label: "Valores efetivamente recuperados",
		Definition: "Soma do valor recuperado e comprovado (crédito identificado ou documento) nas contestações, pela data da " +
			"primeira recuperação registrada em cada uma. Recuperação estornada não entra.",
		Source: phase7Source{From: "disputes x", Cond: "x.recovered_amount > 0", Date: recoveredOn},
		Amount: "x.recovered_amount", Resource: "disputes", AmountField: "recovered_amount",
		Fixed:       map[string]any{"has_recovery": true},
		DateFromKey: "recovered_from", DateToKey: "recovered_to"},
}

var phase7Charts = []chartSpec{
	{"audits", "Auditorias",
		"Achados vigentes de auditoria por classificação, pela data do fato: quantidade e impacto financeiro apurado. " +
			"Achado sem impacto apurado conta em record_count e não em known_count.",
		ChartCategory},
	{"recovery", "Recuperação financeira",
		"Por período, em séries separadas e nunca somadas: valores potencialmente recuperáveis (vazamento validado, pela data do " +
			"fato) e efetivamente recuperados (comprovados em contestação, pela data da primeira recuperação).",
		ChartTimeSeries},
	{"recurring_losses", "Perdas recorrentes",
		"Achados de vazamento recorrentes por período, uma série por estágio (descartados ficam de fora). Estágios diferentes " +
			"não são somados; no estágio recuperado o valor é o comprovado.",
		ChartTimeSeries},
}

var classificationLabels = map[string]string{
	"regular": "Regular", "divergence_identified": "Divergência identificada", "possibly_undue": "Possivelmente indevida",
	"duplicated": "Duplicada", "above_contracted_rate": "Acima da taxa contratada",
	"no_documentary_basis_found": "Sem base documental", "possible_tax_inconsistency": "Possível inconsistência tributária",
	"requires_specialist_review": "Requer revisão especializada", "irregular_confirmed": "Irregularidade confirmada",
}

var leakageStageLabels = map[string]string{
	"identified": "Identificado", "estimated": "Estimado", "under_analysis": "Em análise", "validated": "Validado",
	"disputed": "Em contestação", "recovered": "Recuperado",
}

// phase7Filter traduz o filtro da tela para os registros da Fase 7. Filtro que esses registros não
// têm torna o número indisponível: ele não é exibido ignorando um filtro aplicado na tela.
type phase7Filter struct {
	ClientID, CompanyID string
	Currency            string
	DateFrom, DateTo    string
	Unsupported         []string
}

func buildPhase7Filter(f txfilter.Filter) phase7Filter {
	var out phase7Filter
	canonical := f.Canonical()
	if f.ClientID != nil {
		out.ClientID = f.ClientID.String()
	}
	if f.CompanyID != nil {
		out.CompanyID = f.CompanyID.String()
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
		"financial_account_id": f.FinancialAccountID != nil, "ingestion_id": f.IngestionID != nil,
		"direction": len(f.Directions) > 0, "kind": len(f.Kinds) > 0, "status": len(f.Statuses) > 0,
		"reconciliation_status": len(f.ReconciliationStatus) > 0, "source_kind": len(f.SourceKinds) > 0,
		"min_amount": f.MinAmount != nil, "max_amount": f.MaxAmount != nil, "q": f.Query != "", "has_fee": f.HasFee != nil,
	} {
		if set {
			out.Unsupported = append(out.Unsupported, key)
		}
	}
	// A ordem do mapa não é estável: o motivo exibido tem de ser.
	sortStrings(out.Unsupported)
	return out
}

func sortStrings(list []string) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j] < list[j-1]; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

func (p phase7Filter) unavailableReason() *string {
	if len(p.Unsupported) == 0 {
		return nil
	}
	return strPtr("Os filtros " + strings.Join(p.Unsupported, ", ") + " não existem em auditorias, contestações e vazamento. " +
		"Remova-os para ver este número; ele não é exibido ignorando um filtro aplicado na tela.")
}

// where monta a condição SQL do conjunto com os filtros da tela.
func (p phase7Filter) where(source phase7Source) (string, []any) {
	conds := []string{source.Cond}
	var args []any
	next := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if p.ClientID != "" {
		conds = append(conds, "x.client_id = "+next(p.ClientID)+"::uuid")
	}
	if p.CompanyID != "" {
		conds = append(conds, "x.company_id = "+next(p.CompanyID)+"::uuid")
	}
	if p.Currency != "" {
		conds = append(conds, "x.currency = "+next(p.Currency))
	}
	if p.DateFrom != "" {
		conds = append(conds, source.Date+" >= "+next(p.DateFrom)+"::date")
	}
	if p.DateTo != "" {
		conds = append(conds, source.Date+" <= "+next(p.DateTo)+"::date")
	}
	return strings.Join(conds, " AND "), args
}

func (p phase7Filter) drilldown(spec phase7Indicator) *Drilldown {
	filters := map[string]any{}
	for key, value := range spec.Fixed {
		filters[key] = value
	}
	for key, value := range map[string]string{"client_id": p.ClientID, "company_id": p.CompanyID, "currency": p.Currency,
		spec.DateFromKey: p.DateFrom, spec.DateToKey: p.DateTo} {
		if value != "" {
			filters[key] = value
		}
	}
	return &Drilldown{Resource: spec.Resource, Filters: filters, AmountField: spec.AmountField}
}

func phase7IndicatorValues(ctx context.Context, tx pgx.Tx, f txfilter.Filter) ([]Indicator, error) {
	filter := buildPhase7Filter(f)
	out := make([]Indicator, 0, len(phase7Indicators))
	for _, spec := range phase7Indicators {
		item := Indicator{Key: spec.Key, Label: spec.Label, Definition: spec.Definition, Values: []Value{}, Components: []Component{}}
		if reason := filter.unavailableReason(); reason != nil {
			item.Reason = reason
			out = append(out, item)
			continue
		}
		where, args := filter.where(spec.Source)
		rows, err := tx.Query(ctx, `SELECT x.currency::text, sum(`+spec.Amount+`)::text, count(*), count(`+spec.Amount+`)
			FROM `+spec.Source.From+` WHERE `+where+` GROUP BY 1 ORDER BY 1`, args...)
		if err != nil {
			return nil, fmt.Errorf("indicador %s: %w", spec.Key, err)
		}
		for rows.Next() {
			var v Value
			if err := rows.Scan(&v.Currency, &v.Amount, &v.RecordCount, &v.KnownCount); err != nil {
				rows.Close()
				return nil, err
			}
			item.Values = append(item.Values, v)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		item.Available = true
		// Estado vazio não tem drilldown: não há registro a mostrar.
		if len(item.Values) > 0 {
			item.Drilldown = filter.drilldown(spec)
		}
		out = append(out, item)
	}
	return out, nil
}

// phase7Series é uma série de gráfico: Key e Label fixos, ou tirados de uma coluna (SeriesColumn).
type phase7Series struct {
	Key, Label   string
	SeriesColumn string
	Labels       map[string]string
	Source       phase7Source
	Amount       string
	// X é a expressão da categoria; vazio em série temporal.
	X       string
	XLabels map[string]string
}

func phase7ChartSeries(key string) []phase7Series {
	leakage := func(cond string) phase7Source {
		return phase7Source{From: "leakage_findings x", Cond: cond, Date: "x.occurred_on"}
	}
	switch key {
	case "audits":
		return []phase7Series{{Key: "financial_impact", Label: "Impacto financeiro apurado",
			Source: phase7Source{From: "audit_findings x", Cond: "x.active", Date: "x.occurred_on"},
			Amount: "x.financial_impact", X: "x.classification", XLabels: classificationLabels}}
	case "recovery":
		return []phase7Series{
			{Key: "potentially_recoverable", Label: "Potencialmente recuperável (vazamento validado)",
				Source: leakage("x.active AND x.stage = 'validated'"), Amount: "x.amount"},
			{Key: "recovered", Label: "Efetivamente recuperado (comprovado em contestação)",
				Source: phase7Source{From: "disputes x", Cond: "x.recovered_amount > 0", Date: recoveredOn}, Amount: "x.recovered_amount"},
		}
	case "recurring_losses":
		return []phase7Series{{SeriesColumn: "x.stage", Labels: leakageStageLabels,
			Source: leakage("x.active AND x.is_recurring AND x.stage <> 'dismissed'"),
			Amount: "CASE WHEN x.stage = 'recovered' THEN x.recovered_amount ELSE x.amount END"}}
	}
	return nil
}

// phase7Chart calcula um gráfico da Fase 7; ok é falso quando a chave não é dela.
func phase7Chart(ctx context.Context, tx pgx.Tx, key string, f txfilter.Filter, granularity string) (*Chart, bool, error) {
	var spec *chartSpec
	for i := range phase7Charts {
		if phase7Charts[i].Key == key {
			spec = &phase7Charts[i]
		}
	}
	if spec == nil {
		return nil, false, nil
	}
	chart := &Chart{Key: spec.Key, Label: spec.Label, Definition: spec.Definition, Kind: spec.Kind, Series: []Series{}}
	filter := buildPhase7Filter(f)
	if reason := filter.unavailableReason(); reason != nil {
		chart.Reason = reason
		return chart, true, nil
	}
	chart.Available = true
	if spec.Kind == ChartTimeSeries {
		if granularity == "" {
			granularity = "month"
		}
		chart.Granularity = &granularity
	}
	for _, series := range phase7ChartSeries(key) {
		x := series.X
		if spec.Kind == ChartTimeSeries {
			x = "to_char(date_trunc('" + granularity + "', (" + series.Source.Date + ")::timestamp), 'YYYY-MM-DD')"
		}
		seriesKey := "''"
		if series.SeriesColumn != "" {
			seriesKey = series.SeriesColumn
		}
		where, args := filter.where(series.Source)
		rows, err := tx.Query(ctx, `SELECT `+seriesKey+`::text AS series, x.currency::text AS currency, `+x+`::text AS bucket,
			sum(`+series.Amount+`)::text, count(*), count(`+series.Amount+`)
			FROM `+series.Source.From+` WHERE `+where+` GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, args...)
		if err != nil {
			return nil, true, fmt.Errorf("gráfico %s: %w", key, err)
		}
		var current *Series
		for rows.Next() {
			var name, currency string
			var point Point
			if err := rows.Scan(&name, &currency, &point.X, &point.Amount, &point.RecordCount, &point.KnownCount); err != nil {
				rows.Close()
				return nil, true, err
			}
			seriesName, label := series.Key, series.Label
			if series.SeriesColumn != "" {
				seriesName, label = name, series.Labels[name]
				if label == "" {
					label = name
				}
			}
			if current == nil || current.Key != seriesName || current.Currency != currency {
				chart.Series = append(chart.Series, Series{Key: seriesName, Label: label, Currency: currency, Points: []Point{}})
				current = &chart.Series[len(chart.Series)-1]
			}
			if spec.Kind == ChartCategory && point.X != nil {
				text := series.XLabels[*point.X]
				if text == "" {
					text = *point.X
				}
				point.Label = &text
			}
			current.Points = append(current.Points, point)
			if len(current.Points) > maxTimePoints {
				rows.Close()
				return nil, true, errTooManyPoints
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, true, err
		}
	}
	return chart, true, nil
}
