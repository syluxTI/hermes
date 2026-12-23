// Package reconciliation correlaciona transactions (o que deveria acontecer) com financial_movements
// (o que aconteceu no banco). O subpacote engine decide, sem tocar banco nem relógio; este pacote
// carrega a entrada, grava os resultados na mesma transação em que mantém
// transactions.reconciliation_status coerente, e trata as decisões humanas.
package reconciliation

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const (
	// QueueName é a fila das execuções de conciliação.
	QueueName = "reconciliation"
	// TaskType é o tipo da tarefa que executa uma conciliação. Payload: {"run_id": "<uuid>"}.
	TaskType = "reconciliation.run"

	RunQueued    = "queued"
	RunRunning   = "running"
	RunCompleted = "completed"
	RunFailed    = "failed"

	OriginEngine = "engine"
	OriginManual = "manual"

	ReviewNone     = "none"
	ReviewPending  = "pending"
	ReviewApproved = "approved"
	ReviewRejected = "rejected"

	EndSuperseded = "superseded"
	EndReplaced   = "replaced"
	EndUnmatched  = "unmatched"
	EndRejected   = "rejected"

	KindTransaction = "transaction"
	KindMovement    = "movement"

	// Motivos que só nascem de decisão humana.
	ReasonSuggestionApproved = "suggestion_approved"
	ReasonManualMatch        = "manual_match"
	ReasonCandidatesRejected = "candidates_rejected"

	// MaxPeriodDays limita o período de uma execução.
	MaxPeriodDays = 366
	// MaxManualMembers limita os registros de uma associação manual.
	MaxManualMembers = 200

	minJustification = 5
	maxJustification = 2000
)

// Chaves de instance_settings lidas ao congelar o ruleset de uma execução.
const (
	settingToleranceAbsolute  = "reconciliation.amount_tolerance_absolute"
	settingToleranceRelative  = "reconciliation.amount_tolerance_relative"
	settingDateWindow         = "reconciliation.date_window_days"
	settingSettlementWindow   = "reconciliation.settlement_window_days"
	settingAutoConfidence     = "reconciliation.auto_match_confidence"
	settingReviewFloor        = "reconciliation.review_confidence_floor"
	settingMaterialDifference = "reconciliation.material_difference"
)

var (
	// ErrNotFound cobre o recurso inexistente e o que a RLS não mostra ao escopo.
	ErrNotFound = errors.New("recurso de conciliação não encontrado")

	errInvalidCursor = errors.New("cursor inválido")

	// Statuses são os sete estados de BUSINESS_RULES §3.2.
	Statuses = []string{"auto_reconciled", "reconciled_with_remarks", "divergent", "duplicate", "unmatched",
		"awaiting_review", "critical_inconsistency"}
	RunStatuses  = []string{RunQueued, RunRunning, RunCompleted, RunFailed}
	ReviewStates = []string{ReviewNone, ReviewPending, ReviewApproved, ReviewRejected}
	MatchTypes   = []string{"exact", "approximate", "manual", "none"}
	Origins      = []string{OriginEngine, OriginManual}
)

// ConflictError é uma recusa por estado: vira 409 com o código informado.
type ConflictError struct {
	Code   string
	Detail string
}

func (e *ConflictError) Error() string { return e.Detail }

func conflict(code, detail string) error { return &ConflictError{Code: code, Detail: detail} }

// Settings é o leitor das configurações da instância (satisfeito por *ops.Settings).
type Settings interface {
	Decimal(ctx context.Context, key string) (decimal.Decimal, error)
	Int(ctx context.Context, key string) (int, error)
}

// Queue é a fila de tarefas (satisfeita por *jobs.Queue).
type Queue interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID,
		payload any, idempotencyKey string) (uuid.UUID, error)
	Notify(ctx context.Context, queue string)
}

// RequestInfo carrega o contexto da requisição para a trilha de auditoria.
type RequestInfo struct {
	RequestID string
	IP        string
	UserAgent string
}

type UserRef struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
}

// RunCounts são as contagens de uma execução concluída.
type RunCounts struct {
	Transactions          int `json:"transactions"`
	Movements             int `json:"movements"`
	Items                 int `json:"items"`
	AutoReconciled        int `json:"auto_reconciled"`
	ReconciledWithRemarks int `json:"reconciled_with_remarks"`
	Divergent             int `json:"divergent"`
	Duplicate             int `json:"duplicate"`
	Unmatched             int `json:"unmatched"`
	AwaitingReview        int `json:"awaiting_review"`
	CriticalInconsistency int `json:"critical_inconsistency"`
	RequiresReview        int `json:"requires_review"`
	// Preserved: resultados vigentes que a execução não refez (decisão humana ou fora do alcance).
	Preserved int `json:"preserved"`
	// Superseded: resultados de execuções anteriores substituídos por esta.
	Superseded int `json:"superseded"`
}

// Run é uma execução versionada da conciliação.
type Run struct {
	ID                 uuid.UUID       `json:"id"`
	ClientID           uuid.UUID       `json:"client_id"`
	ClientName         string          `json:"client_name"`
	CompanyID          *uuid.UUID      `json:"company_id"`
	CompanyName        *string         `json:"company_name"`
	FinancialAccountID *uuid.UUID      `json:"financial_account_id"`
	AccountName        *string         `json:"account_name"`
	PeriodStart        string          `json:"period_start"`
	PeriodEnd          string          `json:"period_end"`
	EngineVersion      string          `json:"engine_version"`
	RulesetVersion     string          `json:"ruleset_version"`
	Ruleset            json.RawMessage `json:"ruleset"`
	InputHash          *string         `json:"input_hash"`
	ResultHash         *string         `json:"result_hash"`
	Status             string          `json:"status"`
	// Counts é null enquanto a execução não termina: contagem desconhecida não é zero.
	Counts        *RunCounts `json:"counts"`
	FailureReason *string    `json:"failure_reason"`
	RequestedBy   UserRef    `json:"requested_by"`
	RequestedAt   time.Time  `json:"requested_at"`
	StartedAt     *time.Time `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
	DurationMs    *int64     `json:"duration_ms"`
}

// CreateRunRequest é o pedido de uma execução.
type CreateRunRequest struct {
	ClientID           string
	CompanyID          string
	FinancialAccountID string
	PeriodStart        string
	PeriodEnd          string
}

// RecordRef é um registro (transação ou movimentação) como aparece ao lado de um resultado.
type RecordRef struct {
	Kind                 string     `json:"kind"`
	ID                   uuid.UUID  `json:"id"`
	CompanyID            uuid.UUID  `json:"company_id"`
	CompanyName          string     `json:"company_name"`
	FinancialAccountID   *uuid.UUID `json:"financial_account_id"`
	AccountName          *string    `json:"account_name"`
	InstitutionName      *string    `json:"institution_name"`
	Direction            string     `json:"direction"`
	Currency             string     `json:"currency"`
	Amount               string     `json:"amount"`
	NetAmount            *string    `json:"net_amount"`
	FeeAmount            *string    `json:"fee_amount"`
	OccurredAt           time.Time  `json:"occurred_at"`
	SettledAt            *time.Time `json:"settled_at"`
	Description          string     `json:"description"`
	CounterpartyName     *string    `json:"counterparty_name"`
	CounterpartyTaxID    *string    `json:"counterparty_tax_id"`
	SourceSystem         string     `json:"source_system"`
	SourceRecordID       string     `json:"source_record_id"`
	ExternalReference    *string    `json:"external_reference"`
	DocumentNumber       *string    `json:"document_number"`
	InstallmentNumber    *int       `json:"installment_number"`
	InstallmentTotal     *int       `json:"installment_total"`
	TransactionKind      *string    `json:"transaction_kind"`
	Status               *string    `json:"status"`
	ReconciliationStatus *string    `json:"reconciliation_status"`
	RawRecordID          uuid.UUID  `json:"raw_record_id"`
	IngestionID          *uuid.UUID `json:"ingestion_id"`
	// MemberAmount é o valor do registro considerado no resultado (bruto ou líquido, conforme a base).
	MemberAmount *string `json:"member_amount,omitempty"`
}

// Item é um resultado da conciliação.
type Item struct {
	ID                       uuid.UUID       `json:"id"`
	ClientID                 uuid.UUID       `json:"client_id"`
	ClientName               string          `json:"client_name"`
	RunID                    *uuid.UUID      `json:"run_id"`
	Seq                      int             `json:"seq"`
	Origin                   string          `json:"origin"`
	Status                   string          `json:"status"`
	MatchType                string          `json:"match_type"`
	Cardinality              string          `json:"cardinality"`
	ReasonCode               string          `json:"reason_code"`
	Confidence               *string         `json:"confidence"`
	Criteria                 json.RawMessage `json:"criteria"`
	MatchedCriteria          []string        `json:"matched_criteria"`
	Currency                 string          `json:"currency"`
	TransactionAmount        *string         `json:"transaction_amount"`
	MovementAmount           *string         `json:"movement_amount"`
	AmountBasis              *string         `json:"amount_basis"`
	AmountDifference         *string         `json:"amount_difference"`
	DateDifferenceDays       *int            `json:"date_difference_days"`
	Justification            string          `json:"justification"`
	Remarks                  *string         `json:"remarks"`
	DuplicateOfTransactionID *uuid.UUID      `json:"duplicate_of_transaction_id"`
	DuplicateOfMovementID    *uuid.UUID      `json:"duplicate_of_movement_id"`
	ReviewState              string          `json:"review_state"`
	ReviewedBy               *UserRef        `json:"reviewed_by"`
	ReviewedAt               *time.Time      `json:"reviewed_at"`
	ReviewNotes              *string         `json:"review_notes"`
	Active                   bool            `json:"active"`
	EndedAt                  *time.Time      `json:"ended_at"`
	EndedBy                  *UserRef        `json:"ended_by"`
	EndKind                  *string         `json:"end_kind"`
	EndReason                *string         `json:"end_reason"`
	SupersededByRunID        *uuid.UUID      `json:"superseded_by_run_id"`
	ReplacedByItemID         *uuid.UUID      `json:"replaced_by_item_id"`
	PreviousItemID           *uuid.UUID      `json:"previous_item_id"`
	CreatedBy                *UserRef        `json:"created_by"`
	CreatedAt                time.Time       `json:"created_at"`
	Transactions             []RecordRef     `json:"transactions"`
	Movements                []RecordRef     `json:"movements"`
	CandidateCount           int             `json:"candidate_count"`
}

// ActiveItemRef resume o resultado vigente de um registro.
type ActiveItemRef struct {
	ID          uuid.UUID `json:"id"`
	Status      string    `json:"status"`
	Origin      string    `json:"origin"`
	ReviewState string    `json:"review_state"`
	TwoSided    bool      `json:"two_sided"`
}

// Candidate é uma contraparte possível, com a explicação critério a critério.
type Candidate struct {
	ID                 *uuid.UUID      `json:"id"`
	Rank               int             `json:"rank"`
	Record             RecordRef       `json:"record"`
	MatchType          string          `json:"match_type"`
	Confidence         string          `json:"confidence"`
	Criteria           json.RawMessage `json:"criteria"`
	MatchedCriteria    []string        `json:"matched_criteria"`
	ValueAgrees        bool            `json:"value_agrees"`
	AmountBasis        *string         `json:"amount_basis"`
	AmountDifference   *string         `json:"amount_difference"`
	DateDifferenceDays *int            `json:"date_difference_days"`
	Decision           string          `json:"decision"`
	DecidedBy          *UserRef        `json:"decided_by"`
	DecidedAt          *time.Time      `json:"decided_at"`
	DecisionNotes      *string         `json:"decision_notes"`
	// ActiveItem é o resultado vigente da contraparte agora; null se ela está livre.
	ActiveItem *ActiveItemRef `json:"active_item"`
	// Available: a contraparte pode ser associada sem antes desfazer outra associação.
	Available bool `json:"available"`
	// Rejected: uma pessoa já declarou que este par não se corresponde.
	Rejected bool `json:"rejected"`
}

// Event é uma decisão humana registrada sobre um resultado.
type Event struct {
	ID            uuid.UUID       `json:"id"`
	ItemID        uuid.UUID       `json:"item_id"`
	EventType     string          `json:"event_type"`
	Actor         UserRef         `json:"actor"`
	Justification string          `json:"justification"`
	Details       json.RawMessage `json:"details"`
	CreatedAt     time.Time       `json:"created_at"`
}

// ItemDetail é o resultado com candidatos e histórico.
type ItemDetail struct {
	Item
	Candidates []Candidate `json:"candidates"`
	Events     []Event     `json:"events"`
}

// RecordCandidates é a resposta da busca de candidatos de um registro.
type RecordCandidates struct {
	Record         RecordRef       `json:"record"`
	ActiveItem     *ActiveItemRef  `json:"active_item"`
	EngineVersion  string          `json:"engine_version"`
	RulesetVersion string          `json:"ruleset_version"`
	Ruleset        json.RawMessage `json:"ruleset"`
	// Truncated: a janela tinha mais contrapartes do que o limite avaliado.
	Truncated  bool        `json:"truncated"`
	Candidates []Candidate `json:"candidates"`
}

// RecordHistory é tudo o que já foi decidido sobre um registro, do mais recente para o mais antigo.
type RecordHistory struct {
	Record RecordRef    `json:"record"`
	Items  []ItemDetail `json:"items"`
}

// StatusTotal é uma contagem por estado e moeda. Moedas nunca são somadas entre si.
type StatusTotal struct {
	Status   string `json:"status"`
	Currency string `json:"currency"`
	Count    int    `json:"count"`
	Amount   string `json:"amount"`
}

// AccountTotal é uma contagem de movimentações por conta, estado e moeda.
type AccountTotal struct {
	FinancialAccountID uuid.UUID `json:"financial_account_id"`
	AccountName        string    `json:"account_name"`
	InstitutionName    *string   `json:"institution_name"`
	Status             string    `json:"status"`
	Currency           string    `json:"currency"`
	Count              int       `json:"count"`
	Amount             string    `json:"amount"`
}

// Summary é o resumo por estado. "unreconciled" é o registro que nenhuma execução alcançou ainda.
type Summary struct {
	Transactions  []StatusTotal  `json:"transactions"`
	Movements     []StatusTotal  `json:"movements"`
	Accounts      []AccountTotal `json:"accounts"`
	ReviewPending int            `json:"review_pending"`
}

// ItemFilter filtra a listagem de resultados.
type ItemFilter struct {
	ClientID           *uuid.UUID
	CompanyID          *uuid.UUID
	FinancialAccountID *uuid.UUID
	RunID              *uuid.UUID
	TransactionID      *uuid.UUID
	MovementID         *uuid.UUID
	Statuses           []string
	ReviewState        string
	MatchType          string
	Origin             string
	ReasonCode         string
	Currency           string
	// Active: nil lista vigentes e encerrados.
	Active *bool
	Limit  int
	Cursor string
}

// RunFilter filtra a listagem de execuções.
type RunFilter struct {
	ClientID *uuid.UUID
	Status   string
	Limit    int
	Cursor   string
}

// SummaryFilter filtra o resumo por estado.
type SummaryFilter struct {
	ClientID           *uuid.UUID
	CompanyID          *uuid.UUID
	FinancialAccountID *uuid.UUID
	From               *time.Time
	To                 *time.Time
}

// Repository guarda a conexão; as consultas ficam junto dos casos de uso.
type Repository struct {
	database *db.DB
}

func NewRepository(database *db.DB) *Repository {
	return &Repository{database: database}
}
