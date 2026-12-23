// Package engine é o motor de conciliação: recebe transações e movimentações já carregadas e devolve
// os resultados. Não toca banco, relógio nem gerador aleatório — a mesma entrada com o mesmo ruleset
// produz sempre a mesma saída (BR-015). Toda ordenação é total: instante do fato, posição no arquivo
// de origem (source_sequence) e, por último, o id do registro.
package engine

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	// Version identifica o algoritmo. Muda quando a forma de decidir muda.
	Version = "1.0.0"
	// RulesetVersion identifica o conjunto de pesos e regras de classificação de BUSINESS_RULES §3.
	// As tolerâncias vêm das configurações da instância e são congeladas junto, em cada execução.
	RulesetVersion = "1.0.0"
)

// Os treze critérios de BUSINESS_RULES §3.1.
const (
	CriterionTransactionID     = "transaction_id"
	CriterionChargeID          = "charge_id"
	CriterionExternalReference = "external_reference"
	CriterionGrossAmount       = "gross_amount"
	CriterionNetAmount         = "net_amount"
	CriterionOccurredDate      = "occurred_date"
	CriterionSettlementDate    = "settlement_date"
	CriterionTaxID             = "counterparty_tax_id"
	CriterionCustomer          = "counterparty_name"
	CriterionInstallment       = "installment"
	CriterionFee               = "fee"
	CriterionInstitution       = "institution"
	CriterionDescription       = "description"
)

// Resultado da avaliação de um critério.
const (
	OutcomeMet           = "met"
	OutcomePartial       = "partial"
	OutcomeNotMet        = "not_met"
	OutcomeNotApplicable = "not_applicable"
)

// Os sete estados de BUSINESS_RULES §3.2.
const (
	StatusAutoReconciled        = "auto_reconciled"
	StatusReconciledWithRemarks = "reconciled_with_remarks"
	StatusDivergent             = "divergent"
	StatusDuplicate             = "duplicate"
	StatusUnmatched             = "unmatched"
	StatusAwaitingReview        = "awaiting_review"
	StatusCriticalInconsistency = "critical_inconsistency"
)

const (
	MatchExact       = "exact"
	MatchApproximate = "approximate"
	MatchManual      = "manual"
	MatchNone        = "none"
)

const (
	CardinalityOneToOne  = "1:1"
	CardinalityOneToMany = "1:N"
	CardinalityManyToOne = "N:1"
	CardinalityNone      = "none"
)

// Motivo do resultado, em código estável.
const (
	ReasonExactMatch         = "exact_match"
	ReasonApproximateMatch   = "approximate_match"
	ReasonConfidenceBand     = "confidence_between_floor_and_auto"
	ReasonDateDivergence     = "date_divergence_within_window"
	ReasonGroupSum           = "group_sum"
	ReasonGroupIdentifier    = "group_identifier"
	ReasonAmountMismatch     = "amount_mismatch"
	ReasonMaterialDivergence = "material_divergence"
	ReasonIdentityBreak      = "identity_break"
	ReasonDuplicate          = "duplicate"
	ReasonAmbiguous          = "ambiguous"
	ReasonLowConfidence      = "low_confidence"
	ReasonMissingMovement    = "missing_movement"
	ReasonPendingSettlement  = "pending_settlement"
	ReasonMissingTransaction = "missing_transaction"
)

const (
	BasisGross = "gross"
	BasisNet   = "net"
)

// Weight é o peso de um critério na pontuação de confiança.
type Weight struct {
	Key    string          `json:"key"`
	Weight decimal.Decimal `json:"weight"`
}

// Ruleset é o conjunto de pesos e tolerâncias de uma execução. É gravado inteiro em
// reconciliation_runs.ruleset no momento do pedido e nunca relido das configurações depois.
type Ruleset struct {
	Version                 string          `json:"version"`
	Weights                 []Weight        `json:"weights"`
	AmountToleranceAbsolute decimal.Decimal `json:"amount_tolerance_absolute"`
	AmountToleranceRelative decimal.Decimal `json:"amount_tolerance_relative"`
	DateWindowDays          int             `json:"date_window_days"`
	SettlementWindowDays    int             `json:"settlement_window_days"`
	AutoMatchConfidence     decimal.Decimal `json:"auto_match_confidence"`
	ReviewConfidenceFloor   decimal.Decimal `json:"review_confidence_floor"`
	// CandidateFloor é o piso de BR-026: abaixo dele o par nem é candidato.
	CandidateFloor decimal.Decimal `json:"candidate_floor"`
	// MaterialDifference é o valor a partir do qual uma divergência é material (BR-030).
	MaterialDifference decimal.Decimal `json:"material_difference"`
	// MaxCandidates limita os candidatos gravados para a revisão humana.
	MaxCandidates int `json:"max_candidates"`
	// Timezone define a data civil usada nas janelas e na detecção de duplicidade.
	Timezone string `json:"timezone"`
}

// DefaultWeights devolve os pesos de BUSINESS_RULES §3.1, na ordem da tabela.
func DefaultWeights() []Weight {
	w := func(key, value string) Weight { return Weight{Key: key, Weight: decimal.RequireFromString(value)} }
	return []Weight{
		w(CriterionTransactionID, "0.40"),
		w(CriterionChargeID, "0.35"),
		w(CriterionExternalReference, "0.25"),
		w(CriterionGrossAmount, "0.20"),
		w(CriterionNetAmount, "0.15"),
		w(CriterionOccurredDate, "0.15"),
		w(CriterionSettlementDate, "0.10"),
		w(CriterionTaxID, "0.15"),
		w(CriterionCustomer, "0.10"),
		w(CriterionInstallment, "0.08"),
		w(CriterionFee, "0.05"),
		w(CriterionInstitution, "0.05"),
		w(CriterionDescription, "0.05"),
	}
}

// CandidateFloorDefault é o 0,50 de BR-026.
var CandidateFloorDefault = decimal.RequireFromString("0.50")

// DefaultMaxCandidates é quantos candidatos a revisão humana recebe por registro.
const DefaultMaxCandidates = 5

// Transaction é o lado "o que deveria acontecer". Ponteiro nulo é valor desconhecido (BR-005).
type Transaction struct {
	ID                uuid.UUID
	CompanyID         uuid.UUID
	AccountID         *uuid.UUID
	SourceSystem      string
	SourceRecordID    string
	ExternalID        string
	ChargeID          string
	ExternalReference string
	Direction         string
	Status            string
	Currency          string
	Gross             decimal.Decimal
	Net               *decimal.Decimal
	Fee               *decimal.Decimal
	Tax               *decimal.Decimal
	Discount          *decimal.Decimal
	OccurredAt        time.Time
	SettledAt         *time.Time
	CounterpartyName  string
	CounterpartyTaxID string
	Description       string
	InstallmentNumber *int
	InstallmentTotal  *int
	Institution       string
	SourceSequence    *int64
	// Primary: o registro está dentro do período e do escopo da execução. Registro de margem só
	// existe para servir de contraparte a um registro primário e nunca recebe resultado de ausência.
	Primary bool
	// Locked: o registro está em um resultado que a execução não pode refazer (decisão humana, ou
	// resultado que envolve registro fora do alcance desta execução).
	Locked bool
	// NotDuplicate: uma pessoa já decidiu que este registro não é duplicidade.
	NotDuplicate bool

	derived
}

// Movement é o lado "o que aconteceu no banco".
type Movement struct {
	ID                uuid.UUID
	CompanyID         uuid.UUID
	AccountID         uuid.UUID
	SourceSystem      string
	SourceRecordID    string
	ExternalID        string
	ChargeID          string
	ExternalReference string
	DocumentNumber    string
	Direction         string
	Currency          string
	Amount            decimal.Decimal
	OccurredAt        time.Time
	CounterpartyName  string
	CounterpartyTaxID string
	Description       string
	Institution       string
	SourceSequence    *int64
	Primary           bool
	Locked            bool
	NotDuplicate      bool

	derived
}

// derived guarda o que é calculado uma vez por registro antes da correspondência.
type derived struct {
	day         int
	settledDay  int
	hasSettled  bool
	nameTokens  []string
	descTokens  []string
	taxDigits   string
	identifiers map[string]bool
	installment *installmentRef
	matched     bool
}

type installmentRef struct {
	number int
	total  int
}

// Pair identifica um par transação × movimentação.
type Pair struct {
	TransactionID uuid.UUID
	MovementID    uuid.UUID
}

// Input é tudo o que o motor enxerga.
type Input struct {
	Ruleset      Ruleset
	Transactions []Transaction
	Movements    []Movement
	// RejectedPairs são pares que uma pessoa declarou que não se correspondem.
	RejectedPairs map[Pair]bool
}

// Criterion é a contribuição de um critério para a confiança de um par.
type Criterion struct {
	Key              string  `json:"key"`
	Weight           string  `json:"weight"`
	Outcome          string  `json:"outcome"`
	Contribution     string  `json:"contribution"`
	TransactionValue *string `json:"transaction_value"`
	MovementValue    *string `json:"movement_value"`
	Note             string  `json:"note"`
}

// Evaluation é a avaliação completa de um par (ou de um grupo).
type Evaluation struct {
	Criteria []Criterion
	Matched  []string
	// Confidence tem quatro casas, truncadas: a confiança gravada nunca é maior que a calculada.
	Confidence    decimal.Decimal
	IdentifierMet bool
	ValueAgrees   bool
	Exact         bool
	Basis         string
	Expected      decimal.Decimal
	// Difference é o valor da movimentação menos o valor esperado.
	Difference decimal.Decimal
	// DateDiff é a data da movimentação menos a data de referência da transação, em dias.
	DateDiff int
}

// Candidate é uma contraparte possível de um registro que aguarda revisão.
type Candidate struct {
	TransactionID *uuid.UUID
	MovementID    *uuid.UUID
	MatchType     string
	Evaluation    Evaluation
}

// Item é um resultado de primeira classe da conciliação.
type Item struct {
	Status             string
	MatchType          string
	Cardinality        string
	ReasonCode         string
	TransactionIDs     []uuid.UUID
	TransactionAmounts []decimal.Decimal
	MovementIDs        []uuid.UUID
	MovementAmounts    []decimal.Decimal
	Confidence         *decimal.Decimal
	Criteria           []Criterion
	Matched            []string
	Currency           string
	TransactionAmount  *decimal.Decimal
	MovementAmount     *decimal.Decimal
	AmountBasis        string
	AmountDifference   *decimal.Decimal
	DateDifferenceDays *int
	Justification      string
	Remarks            string
	DuplicateOfTx      *uuid.UUID
	DuplicateOfMov     *uuid.UUID
	// ReviewPending: o resultado entra na fila de revisão humana.
	ReviewPending bool
	Candidates    []Candidate

	sortSide  int
	sortIndex int
}

// Result é a saída de uma execução.
type Result struct {
	Items []Item
}
