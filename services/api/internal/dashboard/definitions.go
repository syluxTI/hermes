package dashboard

import (
	"sort"
	"strings"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

// componentSpec define uma soma sobre transações: o campo somado e as restrições que delimitam o
// conjunto. As restrições são sempre expressas nos termos do txfilter, para que o drilldown leve
// exatamente aos mesmos registros.
type componentSpec struct {
	Key        string
	Label      string
	Field      string
	Directions []string
	Kinds      []string
	Statuses   []string
	// DrillHasFee restringe o drilldown aos registros com taxa informada. Não entra na contagem do
	// conjunto, para que known_count < record_count continue sinalizando taxa desconhecida.
	DrillHasFee bool
}

type indicatorSpec struct {
	Key        string
	Label      string
	Definition string
	Components []componentSpec
}

func inList(column string, values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	return column + " IN (" + strings.Join(quoted, ", ") + ")"
}

// cond devolve a condição SQL do componente. Os valores são constantes do código, nunca entrada do usuário.
func (c componentSpec) cond(alias string) string {
	var parts []string
	if len(c.Directions) > 0 {
		parts = append(parts, inList(alias+".direction", c.Directions))
	}
	if len(c.Kinds) > 0 {
		parts = append(parts, inList(alias+".kind", c.Kinds))
	}
	if len(c.Statuses) > 0 {
		parts = append(parts, inList(alias+".status", c.Statuses))
	}
	if len(parts) == 0 {
		return "TRUE"
	}
	return strings.Join(parts, " AND ")
}

// narrow combina o filtro da tela com as restrições do componente. ok é falso quando a combinação
// é impossível (por exemplo, a tela filtra saídas e o componente só considera entradas).
func (c componentSpec) narrow(f txfilter.Filter) (txfilter.Filter, bool) {
	ok := true
	intersect := func(current, required []string) []string {
		if len(required) == 0 {
			return current
		}
		if len(current) == 0 {
			out := append([]string{}, required...)
			sort.Strings(out)
			return out
		}
		var out []string
		for _, item := range current {
			for _, r := range required {
				if item == r {
					out = append(out, item)
				}
			}
		}
		if len(out) == 0 {
			ok = false
		}
		return out
	}
	f.Directions = intersect(f.Directions, c.Directions)
	f.Kinds = intersect(f.Kinds, c.Kinds)
	f.Statuses = intersect(f.Statuses, c.Statuses)
	if c.DrillHasFee && f.HasFee == nil {
		yes := true
		f.HasFee = &yes
	}
	return f, ok
}

var revenueComponent = componentSpec{Directions: []string{"inflow"}, Kinds: revenueKinds, Statuses: notCanceledStatuses}

func revenue(field string) componentSpec {
	c := revenueComponent
	c.Field = field
	return c
}

var expensesComponent = componentSpec{Field: "gross_amount", Directions: []string{"outflow"},
	Kinds: except(txfilter.Kinds, "transfer", "refund", "chargeback"), Statuses: notCanceledStatuses}

// transactionIndicators são os indicadores da Seção 14 calculáveis nesta fase, a partir de transactions.
// Todos somam magnitudes por moeda; nenhum mistura moedas nem converte.
var transactionIndicators = []indicatorSpec{
	{
		Key: "gross_revenue", Label: "Receita bruta",
		Definition: "Soma do valor bruto das entradas dos tipos venda, cobrança e pagamento, exceto as canceladas. " +
			"Estornos e chargebacks não são abatidos: aparecem como transações próprias.",
		Components: []componentSpec{revenue("gross_amount")},
	},
	{
		Key: "net_revenue", Label: "Receita líquida",
		Definition: "Soma do valor líquido das mesmas transações da receita bruta, apenas onde o líquido é conhecido. " +
			"known_count menor que record_count indica soma parcial: líquido ausente é desconhecido, não zero.",
		Components: []componentSpec{revenue("net_amount")},
	},
	{
		Key: "financial_volume", Label: "Volume financeiro",
		Definition: "Soma do valor bruto de todas as transações do recorte, entradas e saídas, de qualquer tipo e situação. " +
			"Mede movimentação, não resultado.",
		Components: []componentSpec{{Field: "gross_amount"}},
	},
	{
		Key: "total_received", Label: "Total recebido",
		Definition: "Soma do valor bruto das entradas com situação liquidada. O valor efetivamente creditado em conta " +
			"depende da conciliação com o extrato (Fase 6).",
		Components: []componentSpec{{Field: "gross_amount", Directions: []string{"inflow"}, Statuses: []string{"settled"}}},
	},
	{
		Key: "total_paid", Label: "Total pago",
		Definition: "Soma do valor bruto das saídas com situação liquidada.",
		Components: []componentSpec{{Field: "gross_amount", Directions: []string{"outflow"}, Statuses: []string{"settled"}}},
	},
	{
		Key: "fees", Label: "Taxas",
		Definition: "Soma de duas parcelas que não se sobrepõem: (1) a taxa informada em transações que não são do tipo " +
			"taxa, onde conhecida; (2) o valor bruto das transações do tipo taxa. Taxa ausente é desconhecida, não zero: " +
			"known_count menor que record_count indica que parte das transações não informa taxa.",
		Components: []componentSpec{
			{Key: "embedded_fees", Label: "Taxas informadas nas transações", Field: "fee_amount",
				Kinds: except(txfilter.Kinds, "fee"), DrillHasFee: true},
			{Key: "fee_transactions", Label: "Lançamentos de taxa", Field: "gross_amount", Kinds: []string{"fee"}},
		},
	},
	{
		Key: "taxes", Label: "Impostos identificados",
		Definition: "Soma de duas parcelas que não se sobrepõem: (1) o imposto informado em transações que não são do " +
			"tipo imposto, onde conhecido; (2) o valor bruto das transações do tipo imposto. É o que os dados " +
			"identificam, não uma apuração tributária.",
		Components: []componentSpec{
			{Key: "embedded_taxes", Label: "Impostos informados nas transações", Field: "tax_amount",
				Kinds: except(txfilter.Kinds, "tax")},
			{Key: "tax_transactions", Label: "Lançamentos de imposto", Field: "gross_amount", Kinds: []string{"tax"}},
		},
	},
	{
		Key: "expenses", Label: "Despesas",
		Definition: "Soma do valor bruto das saídas, exceto transferências, estornos e chargebacks (que não são despesa) " +
			"e exceto as canceladas. Inclui lançamentos de taxa e de imposto. Não há classificação por categoria " +
			"contábil nesta fase.",
		Components: []componentSpec{expensesComponent},
	},
}

type movementIndicatorSpec struct {
	Key        string
	Label      string
	Definition string
	Direction  string
}

// movementIndicators são a movimentação bancária: entradas e saídas dos extratos, nunca compensadas entre si.
var movementIndicators = []movementIndicatorSpec{
	{Key: "bank_inflows", Label: "Movimentação bancária · entradas", Direction: "inflow",
		Definition: "Soma das entradas dos extratos das contas financeiras (financial_movements), pela data do lançamento."},
	{Key: "bank_outflows", Label: "Movimentação bancária · saídas", Direction: "outflow",
		Definition: "Soma das saídas dos extratos das contas financeiras (financial_movements), pela data do lançamento."},
}

type futureSpec struct {
	Key        string
	Label      string
	Definition string
	Reason     string
}

// futureIndicators dependem de motores que ainda não existem. Saem indisponíveis, com o motivo,
// e nunca com zero: zero afirmaria que não há divergência nem valor a recuperar.
var futureIndicators = []futureSpec{
	{"divergent_amounts", "Valores divergentes",
		"Soma das diferenças entre registros que deveriam coincidir, apontadas pela conciliação.",
		"Depende do motor de conciliação (Fase 6)."},
	{"audited_amounts", "Valores auditados",
		"Soma dos valores cobertos por auditoria concluída.",
		"Depende do motor de auditoria (Fase 7)."},
	{"disputed_amounts", "Valores em contestação",
		"Soma dos valores com contestação aberta junto ao provedor.",
		"Depende do fluxo de contestações (Fase 7)."},
	{"potentially_recoverable_amounts", "Valores potencialmente recuperáveis",
		"Estimativa dos valores apontados pela auditoria como recuperáveis; nunca somada ao efetivamente recuperado.",
		"Depende dos achados de auditoria e dos detectores de vazamento (Fase 7)."},
	{"recovered_amounts", "Valores efetivamente recuperados",
		"Soma dos valores cuja devolução foi confirmada por registro financeiro.",
		"Depende do fluxo de contestações e recuperação (Fase 7)."},
}

var futureCharts = []futureSpec{
	{"divergences", "Divergências", "Evolução das divergências apontadas pela conciliação.",
		"Depende do motor de conciliação (Fase 6)."},
	{"audits", "Auditorias", "Achados de auditoria por classificação.",
		"Depende do motor de auditoria (Fase 7)."},
	{"recovery", "Recuperação financeira", "Valores potencialmente recuperáveis e efetivamente recuperados, sempre separados.",
		"Depende do fluxo de contestações e recuperação (Fase 7)."},
	{"recurring_losses", "Perdas recorrentes", "Padrões de perda que se repetem ao longo do tempo.",
		"Depende dos detectores de vazamento (Fase 7)."},
}

type chartSpec struct {
	Key        string
	Label      string
	Definition string
	Kind       string
}

var chartSpecs = []chartSpec{
	{"cash_flow", "Evolução financeira",
		"Soma do valor bruto das transações por período, entradas e saídas em séries separadas, de qualquer tipo e situação.",
		ChartTimeSeries},
	{"gross_vs_net", "Receita bruta × líquida",
		"Por período, a receita bruta e a receita líquida conhecida (mesmas definições dos indicadores). " +
			"Ponto de líquido com known_count menor que record_count é soma parcial.",
		ChartTimeSeries},
	{"fees_by_account", "Taxas por instituição",
		"Taxas por conta financeira, em duas séries: taxas informadas nas transações e lançamentos de taxa. " +
			"Só aparecem contas com alguma taxa conhecida.",
		ChartCategory},
	{"expenses_by_kind", "Despesas por tipo",
		"Despesas (mesma definição do indicador) agrupadas pelo tipo da transação. Não há categoria contábil nesta fase.",
		ChartCategory},
	{"bank_movements", "Movimentações bancárias",
		"Soma das entradas e das saídas dos extratos das contas financeiras por período, em séries separadas.",
		ChartTimeSeries},
	{"by_client", "Desempenho por cliente",
		"Volume financeiro (valor bruto de todas as transações do recorte) por cliente da carteira de quem consulta.",
		ChartCategory},
	{"by_company", "Volume por empresa",
		"Volume financeiro (valor bruto de todas as transações do recorte) por empresa.",
		ChartCategory},
}

// IndicatorKeys e ChartKeys expõem as chaves na ordem de exibição.
func IndicatorKeys() []string {
	var keys []string
	for _, spec := range transactionIndicators {
		keys = append(keys, spec.Key)
	}
	for _, spec := range movementIndicators {
		keys = append(keys, spec.Key)
	}
	for _, spec := range futureIndicators {
		keys = append(keys, spec.Key)
	}
	return keys
}

func ChartKeys() []string {
	var keys []string
	for _, spec := range chartSpecs {
		keys = append(keys, spec.Key)
	}
	for _, spec := range futureCharts {
		keys = append(keys, spec.Key)
	}
	return keys
}
