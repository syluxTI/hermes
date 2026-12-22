package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const (
	QueueName = "ai"
	TaskType  = "ai.analyze"

	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusRejected  = "rejected"
	StatusBlocked   = "blocked"
	StatusFailed    = "failed"

	ProposalProposed = "proposed"
	ProposalAccepted = "accepted"
	ProposalRejected = "rejected"

	KeyMaxOutputTokens  = "ai.max_output_tokens"
	KeyRequestTimeout   = "ai.request_timeout_seconds"
	KeyMonthlyBudget    = "ai.monthly_token_budget"
	KeyPriceInputMTok   = "ai.price_input_usd_per_mtok"
	KeyPriceOutputMTok  = "ai.price_output_usd_per_mtok"
	unavailableDetail   = "Indisponível: provedor de IA não configurado."
	maxJustification    = 2000
	maxJobAttempts      = 3
	aiRole              = "hermes_ai"
	defaultModelUnknown = "não configurado"
)

var (
	// ErrUnavailable: não há provedor configurado. Nenhuma rota simula resposta.
	ErrUnavailable = errors.New("provedor de IA não configurado")
	// ErrNotFound cobre o recurso inexistente e o que a RLS não mostra ao escopo.
	ErrNotFound      = errors.New("recurso de IA não encontrado")
	errInvalidCursor = errors.New("cursor inválido")
)

// ConflictError é a recusa por estado: sem consentimento, orçamento esgotado, proposta já decidida.
type ConflictError struct {
	Code   string
	Detail string
}

func (e *ConflictError) Error() string { return e.Detail }

func conflict(code, detail string) error { return &ConflictError{Code: code, Detail: detail} }

// ForbiddenError: quem aceita uma proposta precisa da permissão do módulo que recebe o encaminhamento.
type ForbiddenError struct {
	Detail string
}

func (e *ForbiddenError) Error() string { return e.Detail }

type validationError struct{ fields []httpx.FieldError }

func (e *validationError) Error() string { return "validação falhou" }

func invalid(field, code string) error {
	return &validationError{fields: []httpx.FieldError{{Field: field, Code: code}}}
}

// Settings lê as configurações de instância da camada de IA.
type Settings interface {
	Int(ctx context.Context, key string) (int, error)
	Decimal(ctx context.Context, key string) (decimal.Decimal, error)
}

// Queue é a fila durável: toda chamada ao provedor roda como tarefa assíncrona.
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

func userRef(id *uuid.UUID, name *string) *UserRef {
	if id == nil {
		return nil
	}
	out := &UserRef{ID: *id}
	if name != nil {
		out.FullName = *name
	}
	return out
}

// PurposeInfo é o que a API expõe de uma finalidade, incluído o termo de consentimento vigente.
type PurposeInfo struct {
	Key               string   `json:"key"`
	Label             string   `json:"label"`
	Description       string   `json:"description"`
	EntityType        string   `json:"entity_type"`
	EntityLabel       string   `json:"entity_label"`
	PromptVersion     string   `json:"prompt_version"`
	DataSent          []string `json:"data_sent"`
	DataMasked        []string `json:"data_masked"`
	Destination       string   `json:"destination"`
	Forward           *string  `json:"forward"`
	ForwardPermission *string  `json:"forward_permission"`
	NeedsPeriod       bool     `json:"needs_period"`
	AcceptsPages      bool     `json:"accepts_pages"`
	ConsentTerm       string   `json:"consent_term"`
}

// Status descreve a disponibilidade do provedor e as capacidades da camada de IA.
type Status struct {
	Available          bool          `json:"available"`
	Reason             *string       `json:"reason"`
	Provider           *string       `json:"provider"`
	Model              *string       `json:"model"`
	ConsentTermVersion string        `json:"consent_term_version"`
	Purposes           []PurposeInfo `json:"purposes"`
}

type Consent struct {
	ID           uuid.UUID  `json:"id"`
	ClientID     uuid.UUID  `json:"client_id"`
	ClientName   string     `json:"client_name"`
	Purpose      string     `json:"purpose"`
	PurposeLabel string     `json:"purpose_label"`
	TermVersion  string     `json:"term_version"`
	TermText     string     `json:"term_text"`
	EvidenceNote string     `json:"evidence_note"`
	Active       bool       `json:"active"`
	GrantedBy    *UserRef   `json:"granted_by"`
	GrantedAt    time.Time  `json:"granted_at"`
	RevokedBy    *UserRef   `json:"revoked_by"`
	RevokedAt    *time.Time `json:"revoked_at"`
	RevokeReason *string    `json:"revoke_reason"`
}

type GrantConsentRequest struct {
	ClientID     string `json:"client_id"`
	Purpose      string `json:"purpose"`
	TermVersion  string `json:"term_version"`
	EvidenceNote string `json:"evidence_note"`
}

type AnalysisRequest struct {
	Purpose     string `json:"purpose"`
	EntityID    string `json:"entity_id"`
	PeriodStart string `json:"period_start"`
	PeriodEnd   string `json:"period_end"`
	PageStart   int    `json:"page_start"`
	PageEnd     int    `json:"page_end"`
}

// Run é uma análise solicitada. Tokens e custo são nulos enquanto não há resposta do provedor.
type Run struct {
	ID               uuid.UUID       `json:"id"`
	ClientID         uuid.UUID       `json:"client_id"`
	ClientName       string          `json:"client_name"`
	Purpose          string          `json:"purpose"`
	PurposeLabel     string          `json:"purpose_label"`
	EntityType       string          `json:"entity_type"`
	EntityID         uuid.UUID       `json:"entity_id"`
	Params           json.RawMessage `json:"params"`
	Status           string          `json:"status"`
	Provider         string          `json:"provider"`
	Model            string          `json:"model"`
	PromptVersion    string          `json:"prompt_version"`
	ProviderCalls    int             `json:"provider_calls"`
	InputTokens      *int64          `json:"input_tokens"`
	OutputTokens     *int64          `json:"output_tokens"`
	EstimatedCostUSD *string         `json:"estimated_cost_usd"`
	FailureCode      *string         `json:"failure_code"`
	FailureReason    *string         `json:"failure_reason"`
	RequestedBy      *UserRef        `json:"requested_by"`
	RequestedAt      time.Time       `json:"requested_at"`
	StartedAt        *time.Time      `json:"started_at"`
	FinishedAt       *time.Time      `json:"finished_at"`
	ProposalID       *uuid.UUID      `json:"proposal_id"`
}

// RunDetail acrescenta o corpo efetivamente enviado ao provedor (sem credencial).
type RunDetail struct {
	Run
	SentPayload json.RawMessage `json:"sent_payload"`
}

type Proposal struct {
	ID                    uuid.UUID       `json:"id"`
	ClientID              uuid.UUID       `json:"client_id"`
	ClientName            string          `json:"client_name"`
	RunID                 uuid.UUID       `json:"run_id"`
	Purpose               string          `json:"purpose"`
	PurposeLabel          string          `json:"purpose_label"`
	EntityType            string          `json:"entity_type"`
	EntityID              uuid.UUID       `json:"entity_id"`
	Status                string          `json:"status"`
	Output                json.RawMessage `json:"output"`
	Model                 string          `json:"model"`
	PromptVersion         string          `json:"prompt_version"`
	InputTokens           int64           `json:"input_tokens"`
	OutputTokens          int64           `json:"output_tokens"`
	EstimatedCostUSD      *string         `json:"estimated_cost_usd"`
	RequestedBy           *UserRef        `json:"requested_by"`
	DecidedBy             *UserRef        `json:"decided_by"`
	DecidedAt             *time.Time      `json:"decided_at"`
	DecisionJustification *string         `json:"decision_justification"`
	Forwarded             json.RawMessage `json:"forwarded"`
	Destination           string          `json:"destination"`
	Forward               *string         `json:"forward"`
	ForwardPermission     *string         `json:"forward_permission"`
	CreatedAt             time.Time       `json:"created_at"`
}

// Forwarded identifica um registro criado em fila de revisão humana na aceitação de uma proposta.
type Forwarded struct {
	Type string    `json:"type"`
	ID   uuid.UUID `json:"id"`
}

type UsageRow struct {
	ClientID         uuid.UUID `json:"client_id"`
	ClientName       string    `json:"client_name"`
	Purpose          string    `json:"purpose"`
	PurposeLabel     string    `json:"purpose_label"`
	Analyses         int       `json:"analyses"`
	Succeeded        int       `json:"succeeded"`
	ProviderCalls    int       `json:"provider_calls"`
	InputTokens      int64     `json:"input_tokens"`
	OutputTokens     int64     `json:"output_tokens"`
	EstimatedCostUSD string    `json:"estimated_cost_usd"`
}

type ClientBudget struct {
	ClientID   uuid.UUID `json:"client_id"`
	ClientName string    `json:"client_name"`
	TokensUsed int64     `json:"tokens_used"`
}

// Usage é o consumo de um mês civil (UTC). O custo é estimativa em dólares pelos preços configurados.
type Usage struct {
	Month              string         `json:"month"`
	MonthlyTokenBudget int            `json:"monthly_token_budget"`
	Rows               []UsageRow     `json:"rows"`
	Clients            []ClientBudget `json:"clients"`
}

type ProposalFilter struct {
	ClientID   *uuid.UUID
	Status     string
	Purpose    string
	EntityType string
	EntityID   *uuid.UUID
	Limit      int
	Cursor     string
}

type RunFilter struct {
	ClientID *uuid.UUID
	Status   string
	Purpose  string
	Limit    int
	Cursor   string
}

type timeCursor struct {
	At time.Time `json:"at"`
	ID uuid.UUID `json:"id"`
}

func encodeCursor(at time.Time, id uuid.UUID) string {
	raw, _ := json.Marshal(timeCursor{At: at, ID: id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(value string) (*timeCursor, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return nil, errInvalidCursor
	}
	var cur timeCursor
	if err := json.Unmarshal(raw, &cur); err != nil || cur.At.IsZero() || cur.ID == uuid.Nil {
		return nil, errInvalidCursor
	}
	return &cur, nil
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	return min(limit, 200)
}

func purposeLabel(key string) string {
	if p, ok := purposeOf(key); ok {
		return p.Label
	}
	return key
}

func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
