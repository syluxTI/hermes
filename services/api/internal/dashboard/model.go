// Package dashboard serve o dashboard executivo.
//
// Todo número sai de registro real, agregado em SQL com NUMERIC e lido como texto decimal (BR-110).
// Sem registro, o indicador vem disponível com values vazio — a tela mostra estado vazio, nunca zero.
// Indicador que depende de fase futura vem indisponível, com o motivo. Não há cache: cada resposta
// é calculada na hora, dentro do escopo de clientes de quem pede (RLS).
package dashboard

import (
	"time"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

// Value é o valor de um indicador numa moeda. Moedas nunca são somadas entre si (BR-002).
// Amount nulo significa que nenhum dos registros tinha o valor conhecido — desconhecido, não zero.
// KnownCount menor que RecordCount sinaliza soma parcial.
type Value struct {
	Currency    string  `json:"currency"`
	Amount      *string `json:"amount"`
	RecordCount int64   `json:"record_count"`
	KnownCount  int64   `json:"known_count"`
}

// Drilldown leva aos registros que compõem o número (BR-113): aplicar Filters na listagem de
// Resource e somar AmountField, onde conhecido, reproduz o valor.
type Drilldown struct {
	Resource    string         `json:"resource"`
	Filters     map[string]any `json:"filters"`
	AmountField string         `json:"amount_field"`
}

// Component é uma parcela de um indicador composto (por exemplo, taxas embutidas e lançamentos de taxa).
type Component struct {
	Key       string     `json:"key"`
	Label     string     `json:"label"`
	Values    []Value    `json:"values"`
	Drilldown *Drilldown `json:"drilldown"`
}

type Indicator struct {
	Key        string      `json:"key"`
	Label      string      `json:"label"`
	Definition string      `json:"definition"`
	Available  bool        `json:"available"`
	Values     []Value     `json:"values"`
	Reason     *string     `json:"reason"`
	Drilldown  *Drilldown  `json:"drilldown"`
	Components []Component `json:"components"`
}

type Period struct {
	From      *string `json:"from"`
	To        *string `json:"to"`
	DateField string  `json:"date_field"`
}

const (
	CompletenessComplete = "complete"
	CompletenessPartial  = "partial"
	CompletenessEmpty    = "empty"
)

// Completeness rotula dado parcial e diz por quê (BR-115).
type Completeness struct {
	Status  string   `json:"status"`
	Reasons []string `json:"reasons"`
}

// Meta acompanha toda resposta do dashboard (BR-111).
type Meta struct {
	Period           Period         `json:"period"`
	Filters          map[string]any `json:"filters"`
	Timezone         string         `json:"timezone"`
	GeneratedAt      time.Time      `json:"generated_at"`
	LastDataAt       *time.Time     `json:"last_data_at"`
	DataCompleteness Completeness   `json:"data_completeness"`
}

type Summary struct {
	Indicators []Indicator `json:"indicators"`
	Meta       Meta        `json:"meta"`
}

// Point é um ponto de série. Em série temporal, X é o início do período (AAAA-MM-DD, fuso da
// instância) e Label é nulo; em série por categoria, X é o identificador da categoria (nulo quando
// o registro não tem a categoria) e Label é o nome. Períodos sem registro não geram ponto.
type Point struct {
	X           *string `json:"x"`
	Label       *string `json:"label"`
	Amount      *string `json:"amount"`
	RecordCount int64   `json:"record_count"`
	KnownCount  int64   `json:"known_count"`
}

type Series struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Currency string  `json:"currency"`
	Points   []Point `json:"points"`
}

const (
	ChartTimeSeries = "time_series"
	ChartCategory   = "category"
)

type Chart struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Definition  string   `json:"definition"`
	Kind        string   `json:"kind"`
	Available   bool     `json:"available"`
	Reason      *string  `json:"reason"`
	Granularity *string  `json:"granularity"`
	Series      []Series `json:"series"`
	Truncated   bool     `json:"truncated"`
	Meta        Meta     `json:"meta"`
}

type Option struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

type ClientOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type CompanyOption struct {
	ID       string `json:"id"`
	ClientID string `json:"client_id"`
	Name     string `json:"name"`
}

type AccountOption struct {
	ID              string `json:"id"`
	ClientID        string `json:"client_id"`
	CompanyID       string `json:"company_id"`
	Name            string `json:"name"`
	InstitutionName string `json:"institution_name"`
	Kind            string `json:"kind"`
	Currency        string `json:"currency"`
}

type DateRange struct {
	Min *time.Time `json:"min"`
	Max *time.Time `json:"max"`
}

// FilterOptions são as opções reais dos filtros da tela, no escopo de quem pede.
// Listas de valores presentes só trazem o que existe de fato nos dados.
type FilterOptions struct {
	Clients                []ClientOption  `json:"clients"`
	Companies              []CompanyOption `json:"companies"`
	Accounts               []AccountOption `json:"accounts"`
	Currencies             []string        `json:"currencies"`
	DateRange              DateRange       `json:"date_range"`
	Kinds                  []Option        `json:"kinds"`
	Statuses               []Option        `json:"statuses"`
	Directions             []Option        `json:"directions"`
	ReconciliationStatuses []Option        `json:"reconciliation_statuses"`
	SourceKinds            []Option        `json:"source_kinds"`
	Granularities          []Option        `json:"granularities"`
	Timezone               string          `json:"timezone"`
}

var (
	directionLabels = map[string]string{"inflow": "Entrada", "outflow": "Saída"}
	kindLabels      = map[string]string{
		"sale": "Venda", "charge": "Cobrança", "payment": "Pagamento", "refund": "Estorno",
		"chargeback": "Chargeback", "transfer": "Transferência", "fee": "Taxa", "tax": "Imposto",
		"advance": "Antecipação", "settlement": "Liquidação", "adjustment": "Ajuste", "other": "Outro",
	}
	statusLabels = map[string]string{
		"pending": "Pendente", "settled": "Liquidada", "canceled": "Cancelada",
		"refunded": "Estornada", "disputed": "Contestada",
	}
	reconciliationLabels = map[string]string{
		"unreconciled": "Não conciliada", "auto_reconciled": "Conciliada automaticamente",
		"reconciled_with_remarks": "Conciliada com ressalvas", "divergent": "Divergente",
		"duplicate": "Duplicada", "unmatched": "Sem correspondência",
		"awaiting_review": "Aguardando revisão", "critical_inconsistency": "Inconsistência crítica",
	}
	sourceKindLabels = map[string]string{"integration": "Integração", "file": "Arquivo", "manual": "Manual"}
	ingestionLabels  = map[string]string{
		"uploaded": "recebido", "parsing": "em leitura", "awaiting_mapping": "aguardando mapeamento",
		"validating": "em validação", "staged": "em staging, aguardando importação", "failed": "com falha de leitura",
	}
)

// pendingIngestionStatuses são os estados em que um arquivo já entrou mas seu conteúdo ainda não
// está no núcleo financeiro: enquanto existirem, o recorte está incompleto.
var pendingIngestionStatuses = []string{"uploaded", "parsing", "awaiting_mapping", "validating", "staged", "failed"}

func strPtr(value string) *string { return &value }

func except(all []string, excluded ...string) []string {
	out := make([]string, 0, len(all))
	for _, item := range all {
		skip := false
		for _, e := range excluded {
			if item == e {
				skip = true
			}
		}
		if !skip {
			out = append(out, item)
		}
	}
	return out
}

var (
	revenueKinds        = []string{"sale", "charge", "payment"}
	notCanceledStatuses = except(txfilter.Statuses, "canceled")
)
