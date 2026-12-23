// Package disputes cuida das contestações (Fase 7, BR-090 a BR-096).
//
// Uma contestação nasce de achados aprovados de uma auditoria aprovada, é preparada, passa por
// autorização de outra pessoa — que congela o dossiê por hash — e só então pode ser registrada como
// enviada. Não existe envio automático: "enviar" é um humano registrando que enviou, com o canal, a
// data e o protocolo que ele informa. Todo o ciclo fica em dispute_events, que é append-only.
package disputes

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const (
	StatusDraft                 = "draft"
	StatusInternalReview        = "internal_review"
	StatusAwaitingAuthorization = "awaiting_authorization"
	StatusAuthorized            = "authorized"
	StatusSubmitted             = "submitted"
	StatusInProgress            = "in_progress"
	StatusPartiallyRecovered    = "partially_recovered"
	StatusRecovered             = "recovered"
	StatusRejected              = "rejected"
	StatusClosed                = "closed"

	// ChannelManual é o único canal: um humano envia por fora do sistema e registra que enviou.
	ChannelManual = "manual"

	minTextSize = 10
)

var Statuses = []string{StatusDraft, StatusInternalReview, StatusAwaitingAuthorization, StatusAuthorized, StatusSubmitted,
	StatusInProgress, StatusPartiallyRecovered, StatusRecovered, StatusRejected, StatusClosed}

// DisputableClassifications são as classificações de achado que sustentam uma contestação: conclusões
// aprovadas. "Divergência identificada" e "sem base documental" não são conclusão (BR-041, BR-042).
var DisputableClassifications = []string{"possibly_undue", "above_contracted_rate", "duplicated", "irregular_confirmed"}

var ResponseOutcomes = []string{"accepted", "partially_accepted", "rejected", "pending"}

var CloseOutcomes = []string{"recovered", "partially_recovered", "not_recovered", "withdrawn"}

var (
	ErrNotFound      = errors.New("contestação não encontrada")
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

// ForbiddenError é a recusa por falta de condição de quem age (ex.: autorizar sem MFA).
type ForbiddenError struct{ Code, Detail string }

func (e *ForbiddenError) Error() string { return e.Detail }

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

type UserRef struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
}

type Dispute struct {
	ID                uuid.UUID  `json:"id"`
	ClientID          uuid.UUID  `json:"client_id"`
	ClientName        string     `json:"client_name"`
	AuditID           uuid.UUID  `json:"audit_id"`
	AuditCode         string     `json:"audit_code"`
	CompanyID         *uuid.UUID `json:"company_id"`
	CompanyName       *string    `json:"company_name"`
	Code              string     `json:"code"`
	Counterparty      string     `json:"counterparty"`
	Grounds           string     `json:"grounds"`
	ClaimedAmount     string     `json:"claimed_amount"`
	Currency          string     `json:"currency"`
	Status            string     `json:"status"`
	Deadline          *string    `json:"deadline"`
	Owner             *UserRef   `json:"owner"`
	CreatedBy         UserRef    `json:"created_by"`
	PreparedBy        *UserRef   `json:"prepared_by"`
	PreparedAt        *time.Time `json:"prepared_at"`
	AuthorizedBy      *UserRef   `json:"authorized_by"`
	AuthorizedAt      *time.Time `json:"authorized_at"`
	AuthorizationNote *string    `json:"authorization_note"`
	DossierHash       *string    `json:"dossier_hash"`
	SubmittedAt       *time.Time `json:"submitted_at"`
	SubmittedBy       *UserRef   `json:"submitted_by"`
	SentOn            *string    `json:"sent_on"`
	Channel           *string    `json:"channel"`
	ChannelDetail     *string    `json:"channel_detail"`
	Protocol          *string    `json:"protocol"`
	RecoveredAmount   string     `json:"recovered_amount"`
	RecoveredAt       *time.Time `json:"recovered_at"`
	ClosedAt          *time.Time `json:"closed_at"`
	ClosedBy          *UserRef   `json:"closed_by"`
	CloseOutcome      *string    `json:"close_outcome"`
	CloseReason       *string    `json:"close_reason"`
	FindingCount      int        `json:"finding_count"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type DisputeFinding struct {
	ID              uuid.UUID `json:"id"`
	AuditFindingID  uuid.UUID `json:"audit_finding_id"`
	ClaimedAmount   string    `json:"claimed_amount"`
	RecoveredAmount string    `json:"recovered_amount"`
	Active          bool      `json:"active"`
	Classification  string    `json:"classification"`
	FindingStatus   string    `json:"finding_status"`
	FeeType         string    `json:"fee_type"`
	OccurredOn      string    `json:"occurred_on"`
	ChargedValue    string    `json:"charged_value"`
	ExpectedValue   *string   `json:"expected_value"`
	Currency        string    `json:"currency"`
	Rationale       string    `json:"rationale"`
	EvidenceCount   int       `json:"evidence_count"`
	AddedAt         time.Time `json:"added_at"`
}

type Event struct {
	ID         uuid.UUID       `json:"id"`
	EventType  string          `json:"event_type"`
	Payload    json.RawMessage `json:"payload"`
	Actor      *UserRef        `json:"actor"`
	OccurredAt time.Time       `json:"occurred_at"`
}

type Allocation struct {
	AuditFindingID uuid.UUID `json:"audit_finding_id"`
	Amount         string    `json:"amount"`
}

type Recovery struct {
	ID                  uuid.UUID    `json:"id"`
	Amount              string       `json:"amount"`
	Currency            string       `json:"currency"`
	ReceivedOn          string       `json:"received_on"`
	CreditTransactionID *uuid.UUID   `json:"credit_transaction_id"`
	CreditMovementID    *uuid.UUID   `json:"credit_movement_id"`
	EvidenceDocumentID  *uuid.UUID   `json:"evidence_document_id"`
	Allocations         []Allocation `json:"allocations"`
	Note                *string      `json:"note"`
	RecordedBy          UserRef      `json:"recorded_by"`
	RecordedAt          time.Time    `json:"recorded_at"`
	ReversedAt          *time.Time   `json:"reversed_at"`
	ReversedBy          *UserRef     `json:"reversed_by"`
	ReversalReason      *string      `json:"reversal_reason"`
}

// Lock diz se uma ação é possível no estado atual e, se não, por quê (sem considerar permissão).
type Lock struct {
	Allowed bool     `json:"allowed"`
	Reasons []string `json:"reasons"`
}

type Actions struct {
	Edit                 Lock `json:"edit"`
	SendToReview         Lock `json:"send_to_review"`
	RequestAuthorization Lock `json:"request_authorization"`
	Authorize            Lock `json:"authorize"`
	RefuseAuthorization  Lock `json:"refuse_authorization"`
	Submit               Lock `json:"submit"`
	RecordResponse       Lock `json:"record_response"`
	RecordRecovery       Lock `json:"record_recovery"`
	Close                Lock `json:"close"`
}

type Detail struct {
	Dispute
	Findings   []DisputeFinding `json:"findings"`
	Events     []Event          `json:"events"`
	Recoveries []Recovery       `json:"recoveries"`
	// Dossier é o dossiê congelado na autorização; nulo antes dela.
	Dossier json.RawMessage `json:"dossier"`
	// DossierIntact: o hash recalculado do dossiê guardado confere com o hash gravado na autorização.
	DossierIntact *bool   `json:"dossier_intact"`
	Actions       Actions `json:"actions"`
	// Automation deixa explícito, para a tela, que nada é enviado pelo sistema.
	Automation string `json:"automation"`
}

const automationNotice = "O Hermes não envia contestações. O envio é feito por uma pessoa, fora do sistema, e registrado aqui com canal, data e protocolo."

type Filter struct {
	ClientID *uuid.UUID
	AuditID  *uuid.UUID
	Statuses []string
	// Os filtros abaixo existem para o drilldown do dashboard: datas civis (AAAA-MM-DD) no fuso da instância.
	CompanyID     *uuid.UUID
	Currency      string
	SentFrom      *string
	SentTo        *string
	HasRecovery   *bool
	RecoveredFrom *string
	RecoveredTo   *string
	Limit         int
	Cursor        string
}

type CreateRequest struct {
	AuditID      string   `json:"audit_id"`
	FindingIDs   []string `json:"finding_ids"`
	Counterparty string   `json:"counterparty"`
	Grounds      string   `json:"grounds"`
	Deadline     *string  `json:"deadline"`
	OwnerUserID  string   `json:"owner_user_id"`
}

type UpdateRequest struct {
	Counterparty     *string  `json:"counterparty"`
	Grounds          *string  `json:"grounds"`
	Deadline         *string  `json:"deadline"`
	ClearDeadline    bool     `json:"clear_deadline"`
	OwnerUserID      *string  `json:"owner_user_id"`
	AddFindingIDs    []string `json:"add_finding_ids"`
	RemoveFindingIDs []string `json:"remove_finding_ids"`
}

type NoteRequest struct {
	Note   string `json:"note"`
	Reason string `json:"reason"`
}

type SubmitRequest struct {
	// Channel, se vier, só pode ser "manual": não existe envio pelo sistema.
	Channel       string `json:"channel"`
	ChannelDetail string `json:"channel_detail"`
	SentOn        string `json:"sent_on"`
	Protocol      string `json:"protocol"`
	Note          string `json:"note"`
}

type EventRequest struct {
	EventType   string `json:"event_type"`
	Description string `json:"description"`
	Outcome     string `json:"outcome"`
	DocumentID  string `json:"document_id"`
	OccurredOn  string `json:"occurred_on"`
}

type AllocationRequest struct {
	AuditFindingID string `json:"audit_finding_id"`
	Amount         string `json:"amount"`
}

type RecoveryRequest struct {
	Amount              string              `json:"amount"`
	ReceivedOn          string              `json:"received_on"`
	CreditTransactionID string              `json:"credit_transaction_id"`
	CreditMovementID    string              `json:"credit_movement_id"`
	EvidenceDocumentID  string              `json:"evidence_document_id"`
	Allocations         []AllocationRequest `json:"allocations"`
	Note                string              `json:"note"`
}

type CloseRequest struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}
