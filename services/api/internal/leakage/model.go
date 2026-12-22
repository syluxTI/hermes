// Package leakage é o motor de detecção de vazamento de receita (Fase 7, BR-060 a BR-065).
//
// Treze detectores identificados e versionados produzem achados. Cada achado ocupa exatamente um estágio
// por vez (BR-061), e os indicadores são sempre segregados por estágio, moeda e natureza do valor
// (apurado ou estimado): nenhuma soma cruza estágios nem moedas (BR-062), e valor estimado nunca é
// apresentado como recuperado (BR-063). Um registro financeiro pertence a no máximo um achado vigente;
// detectores correlatos agrupam-se no mesmo achado como sinais (BR-065).
package leakage

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const (
	QueueName     = "leakage"
	TaskType      = "leakage.detect"
	EngineVersion = "1.0.0"

	SettingReceiptGraceDays    = "leakage.receipt_grace_days"
	SettingRecurrenceMinMonths = "leakage.recurrence_min_months"
	SettingAmountTolerance     = "leakage.amount_tolerance"

	MaxPeriodDays = 731
)

// Os sete estágios de BR-061.
const (
	StageIdentified    = "identified"
	StageEstimated     = "estimated"
	StageUnderAnalysis = "under_analysis"
	StageValidated     = "validated"
	StageDisputed      = "disputed"
	StageRecovered     = "recovered"
	StageDismissed     = "dismissed"
)

// Stages na ordem de apresentação.
var Stages = []string{StageIdentified, StageEstimated, StageUnderAnalysis, StageValidated, StageDisputed,
	StageRecovered, StageDismissed}

var stageLabels = map[string]string{
	StageIdentified: "Identificado", StageEstimated: "Estimado", StageUnderAnalysis: "Em análise",
	StageValidated: "Validado", StageDisputed: "Em contestação", StageRecovered: "Recuperado",
	StageDismissed: "Descartado",
}

var DismissKinds = []string{"false_positive", "condition_cleared", "unrecoverable", "not_a_loss"}

const (
	RunQueued    = "queued"
	RunRunning   = "running"
	RunCompleted = "completed"
	RunFailed    = "failed"
)

var RunStatuses = []string{RunQueued, RunRunning, RunCompleted, RunFailed}

var (
	ErrNotFound      = errors.New("achado ou execução de vazamento não encontrado")
	errInvalidCursor = errors.New("cursor de paginação inválido")
)

type ConflictError struct{ Code, Detail string }

func (e *ConflictError) Error() string { return e.Detail }

func conflict(code, detail string) error { return &ConflictError{Code: code, Detail: detail} }

type RuleError struct{ Code, Field, Detail string }

func (e *RuleError) Error() string { return e.Detail }

func rule(code, field, detail string) error {
	return &RuleError{Code: code, Field: field, Detail: detail}
}

type validationError struct{ fields []httpx.FieldError }

func (e *validationError) Error() string { return "validação falhou" }

func invalid(field, code string) error {
	return &validationError{fields: []httpx.FieldError{{Field: field, Code: code}}}
}

type RequestInfo struct {
	RequestID string
	IP        string
	UserAgent string
}

type Settings interface {
	Decimal(ctx context.Context, key string) (decimal.Decimal, error)
	Int(ctx context.Context, key string) (int, error)
}

type Queue interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID, payload any, idempotencyKey string) (uuid.UUID, error)
	Notify(ctx context.Context, queue string)
}

type UserRef struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
}

// Ruleset são os parâmetros congelados em cada execução dos detectores.
type Ruleset struct {
	ReceiptGraceDays    int               `json:"receipt_grace_days"`
	RecurrenceMinMonths int               `json:"recurrence_min_months"`
	AmountTolerance     decimal.Decimal   `json:"amount_tolerance"`
	Timezone            string            `json:"timezone"`
	AsOf                string            `json:"as_of"`
	DetectorVersions    map[string]string `json:"detector_versions"`
}

// DetectorRun é o que um detector fez em uma execução. Indisponível vem com o motivo — nunca com zero.
type DetectorRun struct {
	Key        string `json:"key"`
	Version    string `json:"version"`
	Available  bool   `json:"available"`
	Reason     string `json:"reason,omitempty"`
	Candidates int    `json:"candidates"`
	Created    int    `json:"created"`
	Updated    int    `json:"updated"`
	Unchanged  int    `json:"unchanged"`
	Merged     int    `json:"merged"`
	Cleared    int    `json:"cleared"`
}

type Run struct {
	ID            uuid.UUID       `json:"id"`
	ClientID      uuid.UUID       `json:"client_id"`
	ClientName    string          `json:"client_name"`
	CompanyID     *uuid.UUID      `json:"company_id"`
	CompanyName   *string         `json:"company_name"`
	PeriodStart   string          `json:"period_start"`
	PeriodEnd     string          `json:"period_end"`
	EngineVersion string          `json:"engine_version"`
	Ruleset       json.RawMessage `json:"ruleset"`
	Status        string          `json:"status"`
	Detectors     json.RawMessage `json:"detectors"`
	Created       *int            `json:"created_count"`
	Updated       *int            `json:"updated_count"`
	Unchanged     *int            `json:"unchanged_count"`
	Merged        *int            `json:"merged_count"`
	Cleared       *int            `json:"cleared_count"`
	ResultHash    *string         `json:"result_hash"`
	FailureReason *string         `json:"failure_reason"`
	RequestedBy   UserRef         `json:"requested_by"`
	RequestedAt   time.Time       `json:"requested_at"`
	StartedAt     *time.Time      `json:"started_at"`
	FinishedAt    *time.Time      `json:"finished_at"`
}

type Finding struct {
	ID              uuid.UUID   `json:"id"`
	ClientID        uuid.UUID   `json:"client_id"`
	ClientName      string      `json:"client_name"`
	CompanyID       uuid.UUID   `json:"company_id"`
	CompanyName     string      `json:"company_name"`
	DetectorKey     string      `json:"detector_key"`
	DetectorVersion string      `json:"detector_version"`
	TransactionIDs  []uuid.UUID `json:"transaction_ids"`
	MovementIDs     []uuid.UUID `json:"movement_ids"`
	OccurredOn      string      `json:"occurred_on"`
	Stage           string      `json:"stage"`
	// Amount nulo: perda não quantificável com os dados disponíveis. Nunca zero.
	Amount           *string    `json:"amount"`
	Currency         string     `json:"currency"`
	AmountIsEstimate bool       `json:"amount_is_estimate"`
	EstimationMethod *string    `json:"estimation_method"`
	Confidence       string     `json:"confidence"`
	Rationale        string     `json:"rationale"`
	IsRecurring      bool       `json:"is_recurring"`
	AuditFindingID   *uuid.UUID `json:"audit_finding_id"`
	AuditID          *uuid.UUID `json:"audit_id"`
	// ConditionCleared: a condição que gerou o achado deixou de existir nos dados, mas ele já tinha
	// decisão humana e por isso não foi descartado automaticamente.
	ConditionCleared      bool       `json:"condition_cleared"`
	DismissKind           *string    `json:"dismiss_kind"`
	RecoveredAmount       *string    `json:"recovered_amount"`
	RecoveryTransactionID *uuid.UUID `json:"recovery_transaction_id"`
	RecoveryMovementID    *uuid.UUID `json:"recovery_movement_id"`
	RecoveryDocumentID    *uuid.UUID `json:"recovery_document_id"`
	RecoveryDisputeID     *uuid.UUID `json:"recovery_dispute_id"`
	CorrelatedDetectors   []string   `json:"correlated_detectors"`
	StageChangedAt        time.Time  `json:"stage_changed_at"`
	StageChangedBy        *UserRef   `json:"stage_changed_by"`
	DetectedAt            time.Time  `json:"detected_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

type Signal struct {
	ID              uuid.UUID       `json:"id"`
	DetectorKey     string          `json:"detector_key"`
	DetectorVersion string          `json:"detector_version"`
	IsPrimary       bool            `json:"is_primary"`
	Amount          *string         `json:"amount"`
	Currency        string          `json:"currency"`
	Rationale       string          `json:"rationale"`
	Details         json.RawMessage `json:"details"`
	Active          bool            `json:"active"`
	DetectedAt      time.Time       `json:"detected_at"`
}

type Event struct {
	ID            uuid.UUID       `json:"id"`
	EventType     string          `json:"event_type"`
	FromStage     *string         `json:"from_stage"`
	ToStage       *string         `json:"to_stage"`
	Justification *string         `json:"justification"`
	Details       json.RawMessage `json:"details"`
	Actor         *UserRef        `json:"actor"`
	ActorType     string          `json:"actor_type"`
	CreatedAt     time.Time       `json:"created_at"`
}

// Transition descreve um estágio de destino permitido a partir do atual e o que ele exige.
type Transition struct {
	TargetStage string   `json:"target_stage"`
	Label       string   `json:"label"`
	Requires    []string `json:"requires"`
}

type FindingDetail struct {
	Finding
	Signals     []Signal     `json:"signals"`
	Events      []Event      `json:"events"`
	Transitions []Transition `json:"transitions"`
}

// StageValue é o total de um estágio em uma moeda e uma natureza de valor. É a menor unidade somável:
// nada acima disso é somado.
type StageValue struct {
	Currency string `json:"currency"`
	// Estimated distingue valor estimado (com método de apuração no achado) de valor apurado nos registros.
	Estimated bool `json:"estimated"`
	// Amount nulo: nenhum achado do grupo tem valor quantificado.
	Amount       *string `json:"amount"`
	Count        int64   `json:"count"`
	UnknownCount int64   `json:"unknown_amount_count"`
	// AmountBasis diz o que foi somado: "amount" (valor do achado) ou "recovered_amount" (só em recovered).
	AmountBasis string `json:"amount_basis"`
}

type StageSummary struct {
	Stage  string       `json:"stage"`
	Label  string       `json:"label"`
	Count  int64        `json:"count"`
	Values []StageValue `json:"values"`
}

type DetectorSummary struct {
	Key          string         `json:"key"`
	Label        string         `json:"label"`
	Description  string         `json:"description"`
	Method       string         `json:"method"`
	Limitations  string         `json:"limitations"`
	Version      string         `json:"version"`
	Requires     string         `json:"requires"`
	Availability Availability   `json:"availability"`
	Stages       []StageSummary `json:"stages"`
}

// Availability diz se o detector tem os dados de que precisa. Status: available, unavailable ou
// unknown (nenhum cliente selecionado: a disponibilidade depende do cliente e do período).
type Availability struct {
	Status string  `json:"status"`
	Reason *string `json:"reason"`
}

type Summary struct {
	Stages    []StageSummary `json:"stages"`
	Recurring []StageSummary `json:"recurring"`
	Meta      SummaryMeta    `json:"meta"`
}

type SummaryMeta struct {
	Filters     map[string]any `json:"filters"`
	GeneratedAt time.Time      `json:"generated_at"`
	LastRunAt   *time.Time     `json:"last_run_at"`
	Notice      string         `json:"notice"`
}

type Filter struct {
	ClientID       *uuid.UUID
	CompanyID      *uuid.UUID
	Stages         []string
	DetectorKeys   []string
	Currency       string
	IsRecurring    *bool
	Estimated      *bool
	AuditFindingID *uuid.UUID
	DateFrom       *string
	DateTo         *string
	Limit          int
	Cursor         string
}

type RunFilter struct {
	ClientID *uuid.UUID
	Status   string
	Limit    int
	Cursor   string
}

type CreateRunRequest struct {
	ClientID    string `json:"client_id"`
	CompanyID   string `json:"company_id"`
	PeriodStart string `json:"period_start"`
	PeriodEnd   string `json:"period_end"`
}

type PromoteRequest struct {
	TargetStage   string `json:"target_stage"`
	Justification string `json:"justification"`
	// Amount e EstimationMethod: ao estimar (estimated) ou ao confirmar o valor (validated).
	Amount           *string `json:"amount"`
	EstimationMethod string  `json:"estimation_method"`
	DismissKind      string  `json:"dismiss_kind"`
	// Recuperação registrada fora de contestação: valor e comprovação (BR-064).
	RecoveredAmount    *string `json:"recovered_amount"`
	ProofTransactionID string  `json:"proof_transaction_id"`
	ProofMovementID    string  `json:"proof_movement_id"`
	ProofDocumentID    string  `json:"proof_document_id"`
}
