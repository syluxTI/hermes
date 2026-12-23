// Package audits é a auditoria por evidências (Fase 7): compara o valor cobrado de cada taxa, tarifa,
// multa, juro ou encargo com o valor esperado segundo a hierarquia de fontes (BR-040, §4.1), grava o
// achado com os doze campos da Seção 10 e conduz a classificação humana, com evidências e aprovação.
//
// O motor só constata: regular, divergência identificada, sem base documental ou revisão especializada.
// Irregularidade confirmada exige evidência documental, revisão humana e aprovação por outra pessoa —
// garantido aqui e no banco (BR-044).
package audits

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/contracts"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const (
	QueueName = "audits"
	TaskType  = "audits.run"

	// SettingAmountTolerance é a diferença absoluta até a qual cobrado e esperado coincidem.
	SettingAmountTolerance = "audits.amount_tolerance"

	// ClauseUseEntity é o entity_type com que os achados registram o uso de cláusulas (BR-075).
	ClauseUseEntity = "audit_finding"

	// MaxPeriodDays limita o período de uma auditoria.
	MaxPeriodDays = 366
)

const (
	StatusDraft     = "draft"
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusInReview  = "in_review"
	StatusValidated = "validated"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusClosed    = "closed"
	StatusFailed    = "failed"
)

const (
	FindingPending   = "pending_review"
	FindingNoReview  = "no_review_needed"
	FindingReviewed  = "reviewed"
	FindingApproved  = "approved"
	FindingRejected  = "rejected"
	originEngine     = "engine"
	originHuman      = "human"
	minRationaleSize = 10
)

var (
	Statuses        = []string{StatusDraft, StatusQueued, StatusRunning, StatusInReview, StatusValidated, StatusApproved, StatusRejected, StatusClosed, StatusFailed}
	FindingStatuses = []string{FindingPending, FindingNoReview, FindingReviewed, FindingApproved, FindingRejected}
	Categories      = []string{"all", "acquiring_fees", "anticipation", "bank_tariffs", "interest_penalties", "other_charges"}
	Priorities      = []string{"low", "normal", "high", "critical"}
	ExpectedSources = []string{"contract_clause", "contract_amendment", "fee_table", "provider_doc", "legal_rule", "none"}
	EvidenceTypes   = []string{"contract_clause", "fee_table", "statement_line", "invoice", "receipt", "provider_doc",
		"legal_rule", "calculation", "external_file", "raw_record", "reconciliation_result", "market_reference"}
	// ClassificationBases são os fundamentos que quem classifica pode declarar. Comparação com o
	// mercado é contexto e nunca fundamenta classificação adversa (BR-043).
	ClassificationBases = []string{"contract_clause", "fee_table", "provider_doc", "legal_rule", "document", "market_comparison"}
)

// categoryFeeTypes diz quais tipos de taxa cada categoria de auditoria cobre.
var categoryFeeTypes = map[string][]string{
	"all":                {"mdr", "anticipation", "installment", "bank_tariff", "gateway", "processing", "interest", "penalty", "other"},
	"acquiring_fees":     {"mdr", "gateway", "processing", "installment"},
	"anticipation":       {"anticipation"},
	"bank_tariffs":       {"bank_tariff"},
	"interest_penalties": {"interest", "penalty"},
	"other_charges":      {"other"},
}

var (
	ErrNotFound      = errors.New("auditoria ou achado não encontrado")
	errInvalidCursor = errors.New("cursor de paginação inválido")
)

// ConflictError é o conflito de estado devolvido como 409.
type ConflictError struct{ Code, Detail string }

func (e *ConflictError) Error() string { return e.Detail }

func conflict(code, detail string) error { return &ConflictError{Code: code, Detail: detail} }

// RuleError é a recusa por regra de negócio devolvida como 422, com o código da regra violada.
type RuleError struct {
	Code   string
	Detail string
	Field  string
}

func (e *RuleError) Error() string { return e.Detail }

func rule(code, field, detail string) error {
	return &RuleError{Code: code, Field: field, Detail: detail}
}

type validationError struct{ fields []httpx.FieldError }

func (e *validationError) Error() string { return "validação falhou" }

func invalid(field, code string) error {
	return &validationError{fields: []httpx.FieldError{{Field: field, Code: code}}}
}

// RequestInfo carrega o contexto da requisição para a trilha.
type RequestInfo struct {
	RequestID string
	IP        string
	UserAgent string
}

// Settings e Queue são o que o serviço precisa da plataforma.
type Settings interface {
	Decimal(ctx context.Context, key string) (decimal.Decimal, error)
}

type Queue interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID, payload any, idempotencyKey string) (uuid.UUID, error)
	Notify(ctx context.Context, queue string)
}

type UserRef struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
}

// CurrencyTotals são os valores de uma auditoria em uma moeda. Moedas nunca são somadas (BR-002).
// compared_charged_amount, expected_amount e difference_amount cobrem só os achados com valor esperado
// conhecido, para que cobrado − esperado = diferença; analyzed_amount cobre tudo o que foi analisado.
type CurrencyTotals struct {
	Currency              string  `json:"currency"`
	FindingCount          int64   `json:"finding_count"`
	AnalyzedAmount        string  `json:"analyzed_amount"`
	ComparedCount         int64   `json:"compared_count"`
	ComparedChargedAmount *string `json:"compared_charged_amount"`
	ExpectedAmount        *string `json:"expected_amount"`
	DifferenceAmount      *string `json:"difference_amount"`
	FinancialImpact       *string `json:"financial_impact"`
}

type Count struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

// Audit é a auditoria devolvida pela API.
type Audit struct {
	ID              uuid.UUID       `json:"id"`
	ClientID        uuid.UUID       `json:"client_id"`
	ClientName      string          `json:"client_name"`
	CompanyID       *uuid.UUID      `json:"company_id"`
	CompanyName     *string         `json:"company_name"`
	Code            string          `json:"code"`
	Title           string          `json:"title"`
	Category        string          `json:"category"`
	PeriodStart     string          `json:"period_start"`
	PeriodEnd       string          `json:"period_end"`
	Status          string          `json:"status"`
	Priority        string          `json:"priority"`
	Owner           *UserRef        `json:"owner"`
	DueDate         *string         `json:"due_date"`
	EngineVersion   string          `json:"engine_version"`
	RulesetVersion  string          `json:"ruleset_version"`
	Ruleset         json.RawMessage `json:"ruleset"`
	InputHash       *string         `json:"input_hash"`
	ResultHash      *string         `json:"result_hash"`
	RunCount        int             `json:"run_count"`
	LastRun         json.RawMessage `json:"last_run"`
	FailureReason   *string         `json:"failure_reason"`
	QueuedAt        *time.Time      `json:"queued_at"`
	StartedAt       *time.Time      `json:"started_at"`
	FinishedAt      *time.Time      `json:"finished_at"`
	ApprovedBy      *UserRef        `json:"approved_by"`
	ApprovedAt      *time.Time      `json:"approved_at"`
	ApprovalNote    *string         `json:"approval_note"`
	RejectedBy      *UserRef        `json:"rejected_by"`
	RejectedAt      *time.Time      `json:"rejected_at"`
	RejectionReason *string         `json:"rejection_reason"`
	ClosedAt        *time.Time      `json:"closed_at"`
	CreatedBy       UserRef         `json:"created_by"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	// Preenchidos no detalhe e na listagem a partir dos achados vigentes da auditoria.
	Totals           []CurrencyTotals `json:"totals"`
	ByClassification []Count          `json:"by_classification"`
	ByStatus         []Count          `json:"by_status"`
	PendingReview    int64            `json:"pending_review_count"`
}

// RunStats resume a última execução de uma auditoria.
type RunStats struct {
	Facts      int    `json:"facts"`
	Created    int    `json:"created"`
	Updated    int    `json:"updated"`
	Unchanged  int    `json:"unchanged"`
	Preserved  int    `json:"preserved"`
	Superseded int    `json:"superseded"`
	Closed     int    `json:"closed"`
	Flagged    int    `json:"flagged_for_reevaluation"`
	DurationMs int64  `json:"duration_ms"`
	InputHash  string `json:"input_hash"`
	ResultHash string `json:"result_hash"`
}

// Finding é o achado. Os doze campos da Seção 10 (BR-045) são: expected_value, charged_value,
// difference_value, origin, rule (rule_key + rule_version), reference_document, data_source,
// confidence, financial_impact, rationale, limitations e requires_validation.
type Finding struct {
	ID          uuid.UUID `json:"id"`
	ClientID    uuid.UUID `json:"client_id"`
	ClientName  string    `json:"client_name"`
	AuditID     uuid.UUID `json:"audit_id"`
	AuditCode   string    `json:"audit_code"`
	AuditStatus string    `json:"audit_status"`
	CompanyID   uuid.UUID `json:"company_id"`
	CompanyName string    `json:"company_name"`

	FactKind           string     `json:"fact_kind"`
	TransactionID      uuid.UUID  `json:"transaction_id"`
	PaymentFeeID       *uuid.UUID `json:"payment_fee_id"`
	RawRecordID        uuid.UUID  `json:"raw_record_id"`
	FinancialAccountID *uuid.UUID `json:"financial_account_id"`
	AccountName        *string    `json:"financial_account_name"`
	FeeType            string     `json:"fee_type"`
	ProviderKey        *string    `json:"provider_key"`
	OccurredOn         string     `json:"occurred_on"`
	BaseAmount         *string    `json:"base_amount"`
	ChargedRate        *string    `json:"charged_rate"`
	ExpectedRate       *string    `json:"expected_rate"`

	ExpectedValue      *string      `json:"expected_value"`
	ChargedValue       string       `json:"charged_value"`
	DifferenceValue    *string      `json:"difference_value"`
	Currency           string       `json:"currency"`
	Origin             string       `json:"origin"`
	RuleKey            string       `json:"rule_key"`
	RuleVersion        string       `json:"rule_version"`
	ReferenceDocument  *DocumentRef `json:"reference_document"`
	DataSource         string       `json:"data_source"`
	Confidence         string       `json:"confidence"`
	FinancialImpact    *string      `json:"financial_impact"`
	Rationale          string       `json:"rationale"`
	Limitations        string       `json:"limitations"`
	RequiresValidation bool         `json:"requires_validation"`

	ExpectedSource          string     `json:"expected_source"`
	ExpectedSourceValidated bool       `json:"expected_source_validated"`
	SourceConflict          bool       `json:"source_conflict"`
	ContractID              *uuid.UUID `json:"contract_id"`
	ContractClauseID        *uuid.UUID `json:"contract_clause_id"`
	ChargedAfterContractEnd bool       `json:"charged_after_contract_end"`

	EngineClassification string     `json:"engine_classification"`
	Classification       string     `json:"classification"`
	ClassificationOrigin string     `json:"classification_origin"`
	Status               string     `json:"status"`
	ReviewedBy           *UserRef   `json:"reviewed_by"`
	ReviewedAt           *time.Time `json:"reviewed_at"`
	ReviewRationale      *string    `json:"review_rationale"`
	ApprovedBy           *UserRef   `json:"approved_by"`
	ApprovedAt           *time.Time `json:"approved_at"`
	ApprovalNote         *string    `json:"approval_note"`
	RecoveredAmount      string     `json:"recovered_amount"`
	NeedsReevaluation    bool       `json:"needs_reevaluation"`
	ReevaluationReason   *string    `json:"reevaluation_reason"`
	Active               bool       `json:"active"`
	EndedAt              *time.Time `json:"ended_at"`
	EndKind              *string    `json:"end_kind"`
	EndReason            *string    `json:"end_reason"`
	EvidenceCount        int64      `json:"evidence_count"`
	DocumentaryEvidences int64      `json:"documentary_evidence_count"`
	DisputeID            *uuid.UUID `json:"dispute_id"`
	DisputeCode          *string    `json:"dispute_code"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

type DocumentRef struct {
	ID             uuid.UUID `json:"id"`
	Title          string    `json:"title"`
	DocType        string    `json:"doc_type"`
	CurrentVersion int       `json:"current_version"`
}

// Lock explica, para a tela, por que uma ação está ou não disponível no estado atual do achado.
type Lock struct {
	Allowed bool     `json:"allowed"`
	Reasons []string `json:"reasons"`
}

// Locks são as travas de estado do achado. Permissão do usuário é conferida à parte.
type Locks struct {
	Classify         Lock `json:"classify"`
	ConfirmIrregular Lock `json:"confirm_irregular"`
	Approve          Lock `json:"approve"`
	Reject           Lock `json:"reject"`
	Reopen           Lock `json:"reopen"`
	AddEvidence      Lock `json:"add_evidence"`
}

// FindingDetail é o achado com o cálculo explicado, evidências, histórico e pendências de reavaliação.
type FindingDetail struct {
	Finding
	Calculation json.RawMessage         `json:"calculation"`
	Evidences   []Evidence              `json:"evidences"`
	History     []HistoryEvent          `json:"history"`
	StaleUses   []contracts.ClauseUsage `json:"stale_clause_uses"`
	Locks       Locks                   `json:"locks"`
}

type Evidence struct {
	ID                   uuid.UUID       `json:"id"`
	FindingID            uuid.UUID       `json:"audit_finding_id"`
	EvidenceType         string          `json:"evidence_type"`
	Origin               string          `json:"origin"`
	Documentary          bool            `json:"documentary"`
	Document             *DocumentRef    `json:"document"`
	DocumentVersion      *int            `json:"document_version"`
	PageNumber           *int            `json:"page_number"`
	Excerpt              *string         `json:"excerpt"`
	Location             json.RawMessage `json:"location"`
	ContractClauseID     *uuid.UUID      `json:"contract_clause_id"`
	ContractID           *uuid.UUID      `json:"contract_id"`
	ClauseLabel          *string         `json:"clause_label"`
	ClauseVersion        *int            `json:"clause_version"`
	TaxRuleID            *uuid.UUID      `json:"tax_rule_id"`
	TaxRuleTitle         *string         `json:"tax_rule_title"`
	TransactionID        *uuid.UUID      `json:"transaction_id"`
	MovementID           *uuid.UUID      `json:"movement_id"`
	RawRecordID          *uuid.UUID      `json:"raw_record_id"`
	ReconciliationItemID *uuid.UUID      `json:"reconciliation_item_id"`
	Note                 *string         `json:"note"`
	Hash                 string          `json:"hash"`
	AddedBy              *UserRef        `json:"added_by"`
	AddedAt              time.Time       `json:"added_at"`
	RevokedAt            *time.Time      `json:"revoked_at"`
	RevokedBy            *UserRef        `json:"revoked_by"`
	RevokeReason         *string         `json:"revoke_reason"`
}

type HistoryEvent struct {
	ID                 uuid.UUID       `json:"id"`
	EventType          string          `json:"event_type"`
	FromClassification *string         `json:"from_classification"`
	ToClassification   *string         `json:"to_classification"`
	FromStatus         *string         `json:"from_status"`
	ToStatus           *string         `json:"to_status"`
	Rationale          *string         `json:"rationale"`
	Details            json.RawMessage `json:"details"`
	Actor              *UserRef        `json:"actor"`
	ActorType          string          `json:"actor_type"`
	CreatedAt          time.Time       `json:"created_at"`
}

type CreateAuditRequest struct {
	ClientID    string  `json:"client_id"`
	CompanyID   string  `json:"company_id"`
	Title       string  `json:"title"`
	Category    string  `json:"category"`
	PeriodStart string  `json:"period_start"`
	PeriodEnd   string  `json:"period_end"`
	Priority    string  `json:"priority"`
	OwnerUserID string  `json:"owner_user_id"`
	DueDate     *string `json:"due_date"`
	// Run enfileira a execução logo após criar.
	Run bool `json:"run"`
}

type UpdateAuditRequest struct {
	Title       *string `json:"title"`
	Priority    *string `json:"priority"`
	OwnerUserID *string `json:"owner_user_id"`
	DueDate     *string `json:"due_date"`
}

type AuditFilter struct {
	ClientID *uuid.UUID
	Status   string
	Category string
	Limit    int
	Cursor   string
}

type FindingFilter struct {
	ClientID          *uuid.UUID
	AuditID           *uuid.UUID
	CompanyID         *uuid.UUID
	TransactionID     *uuid.UUID
	Classifications   []string
	Statuses          []string
	FeeTypes          []string
	ExpectedSource    string
	NeedsReevaluation *bool
	HasImpact         *bool
	AfterContractEnd  *bool
	// AuditStatuses restringe aos achados de auditorias nesses estados (drilldown do dashboard).
	AuditStatuses []string
	Currency      string
	// Active nulo = só vigentes.
	Active   *bool
	DateFrom *string
	DateTo   *string
	Limit    int
	Cursor   string
}

type ClassifyRequest struct {
	Classification string `json:"classification"`
	Rationale      string `json:"rationale"`
	// Basis é o fundamento declarado por quem classifica (opcional).
	Basis string `json:"basis"`
}

type DecisionRequest struct {
	Note   string `json:"note"`
	Reason string `json:"reason"`
}

type EvidenceRequest struct {
	EvidenceType         string          `json:"evidence_type"`
	DocumentID           string          `json:"document_id"`
	DocumentVersion      *int            `json:"document_version"`
	PageNumber           *int            `json:"page_number"`
	Excerpt              string          `json:"excerpt"`
	Location             json.RawMessage `json:"location"`
	ContractClauseID     string          `json:"contract_clause_id"`
	TaxRuleID            string          `json:"tax_rule_id"`
	TransactionID        string          `json:"transaction_id"`
	MovementID           string          `json:"movement_id"`
	RawRecordID          string          `json:"raw_record_id"`
	ReconciliationItemID string          `json:"reconciliation_item_id"`
	Note                 string          `json:"note"`
}
