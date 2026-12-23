// Package integrations é a central de integrações: conexões com provedores externos, cofre de
// credenciais, motor de sincronização e receptor de webhooks.
//
// O núcleo financeiro não conhece provedor: tudo que sai daqui para transactions e financial_movements
// passa pelo tipo canônico da ingestão (model.Normalized) e pela mesma identidade idempotente.
// Nenhuma conexão chega a "connected" sem uma chamada real e bem-sucedida ao provedor.
package integrations

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

// Estados da conexão (INTEGRATIONS §3). StatusAvailable é do catálogo: provedor sem conexão.
const (
	StatusAvailable       = "available"
	StatusNotConfigured   = "not_configured"
	StatusAwaitingAuth    = "awaiting_auth"
	StatusConnecting      = "connecting"
	StatusConnected       = "connected"
	StatusSyncing         = "syncing"
	StatusConnectionError = "connection_error"
	StatusAuthExpired     = "auth_expired"
	StatusDisconnected    = "disconnected"
	StatusSuspended       = "suspended"
)

// Statuses lista os dez estados, na ordem do documento.
var Statuses = []string{
	StatusAvailable, StatusNotConfigured, StatusAwaitingAuth, StatusConnecting, StatusConnected, StatusSyncing,
	StatusConnectionError, StatusAuthExpired, StatusDisconnected, StatusSuspended,
}

// Ações que mudam o estado de uma conexão.
const (
	ActionSetCredentials = "set_credentials"
	ActionAuthorize      = "authorize"
	ActionTest           = "test"
	ActionSync           = "sync"
	ActionDisconnect     = "disconnect"
	ActionSuspend        = "suspend"
	ActionResume         = "resume"
	ActionDelete         = "delete"
)

var transitions = map[string][]string{
	ActionSetCredentials: {StatusNotConfigured, StatusAwaitingAuth, StatusConnected, StatusConnectionError,
		StatusAuthExpired, StatusDisconnected},
	ActionAuthorize: {StatusNotConfigured, StatusAwaitingAuth, StatusConnected, StatusConnectionError, StatusAuthExpired},
	ActionTest:      {StatusAwaitingAuth, StatusConnected, StatusConnectionError, StatusAuthExpired},
	ActionSync:      {StatusConnected},
	ActionDisconnect: {StatusNotConfigured, StatusAwaitingAuth, StatusConnecting, StatusConnected, StatusSyncing,
		StatusConnectionError, StatusAuthExpired, StatusSuspended},
	ActionSuspend: {StatusNotConfigured, StatusAwaitingAuth, StatusConnected, StatusSyncing, StatusConnectionError,
		StatusAuthExpired},
	ActionResume: {StatusSuspended},
	ActionDelete: {StatusNotConfigured, StatusDisconnected},
}

// Allowed informa se a ação é possível no estado dado.
func Allowed(status, action string) bool {
	for _, candidate := range transitions[action] {
		if candidate == status {
			return true
		}
	}
	return false
}

var statusLabels = map[string]string{
	StatusNotConfigured:   "não configurada",
	StatusAwaitingAuth:    "aguardando autenticação",
	StatusConnecting:      "validando a credencial",
	StatusConnected:       "conectada",
	StatusSyncing:         "sincronizando",
	StatusConnectionError: "com erro de conexão",
	StatusAuthExpired:     "com autorização expirada",
	StatusDisconnected:    "desconectada",
	StatusSuspended:       "suspensa",
}

var actionLabels = map[string]string{
	ActionSetCredentials: "registrar credencial",
	ActionAuthorize:      "iniciar a autorização",
	ActionTest:           "testar a conexão",
	ActionSync:           "sincronizar",
	ActionDisconnect:     "desconectar",
	ActionSuspend:        "suspender",
	ActionResume:         "reativar",
	ActionDelete:         "excluir",
}

var (
	// ErrNotFound cobre a conexão inexistente e a que a RLS não mostra ao escopo.
	ErrNotFound = errors.New("integração não encontrada")
	// ErrInvalidCursor: cursor de paginação ilegível.
	ErrInvalidCursor = errors.New("cursor de paginação inválido")
)

// ValidationError vira 422.
type ValidationError struct {
	Detail string
	Fields []httpx.FieldError
}

func (e *ValidationError) Error() string { return e.Detail }

func invalid(detail, field, code string) error {
	return &ValidationError{Detail: detail, Fields: []httpx.FieldError{{Field: field, Code: code}}}
}

// StateError vira 409: o estado atual não admite a ação.
type StateError struct {
	Detail string
}

func (e *StateError) Error() string { return e.Detail }

func stateError(status, action string) error {
	return &StateError{Detail: "Não é possível " + actionLabels[action] + " com a conexão " + statusLabels[status] + "."}
}

// UnavailableError vira 422 com código capability_unavailable: o provedor não oferece o que foi pedido.
type UnavailableError struct {
	Detail string
}

func (e *UnavailableError) Error() string { return e.Detail }

// CatalogItem é um provedor do catálogo com o estado real da implementação.
type CatalogItem struct {
	provider.Descriptor
	// Connectable: há adaptador; é possível criar conexão.
	Connectable bool `json:"connectable"`
	// Status é sempre "available" para provedor conectável; provedor sem adaptador não tem estado de conexão.
	Status string `json:"status,omitempty"`
}

// CredentialInfo descreve uma credencial sem jamais carregar o segredo.
type CredentialInfo struct {
	Kind        string     `json:"kind"`
	Label       string     `json:"label"`
	Required    bool       `json:"required"`
	Configured  bool       `json:"configured"`
	Fingerprint *string    `json:"fingerprint"`
	RotatedAt   *time.Time `json:"rotated_at"`
	ExpiresAt   *time.Time `json:"expires_at"`
	// Managed: a credencial é obtida pelo Hermes (token OAuth), não digitada pelo operador.
	Managed bool `json:"managed"`
}

// AccountRef é a conta financeira vinculada à conexão.
type AccountRef struct {
	ID          uuid.UUID `json:"id"`
	DisplayName string    `json:"display_name"`
}

// WebhookInfo diz como e onde o provedor entrega eventos a esta conexão.
type WebhookInfo struct {
	Supported  bool   `json:"supported"`
	Configured bool   `json:"configured"`
	Path       string `json:"path,omitempty"`
	Scheme     string `json:"scheme,omitempty"`
	Help       string `json:"help,omitempty"`
}

// Connection é a conexão devolvida pela API. Não tem campo para segredo.
type Connection struct {
	ID                  uuid.UUID             `json:"id"`
	ClientID            uuid.UUID             `json:"client_id"`
	CompanyID           uuid.UUID             `json:"company_id"`
	CompanyName         string                `json:"company_name"`
	ProviderKey         string                `json:"provider_key"`
	ProviderName        string                `json:"provider_name"`
	DisplayName         string                `json:"display_name"`
	Status              string                `json:"status"`
	StatusReason        *string               `json:"status_reason"`
	AuthType            string                `json:"auth_type"`
	Implementation      string                `json:"implementation"`
	ImplementationNote  string                `json:"implementation_note"`
	Settings            map[string]string     `json:"settings"`
	ExternalAccount     *string               `json:"external_account"`
	SyncIntervalSeconds *int                  `json:"sync_interval_seconds"`
	LastSyncAt          *time.Time            `json:"last_sync_at"`
	NextSyncAt          *time.Time            `json:"next_sync_at"`
	LastTestAt          *time.Time            `json:"last_test_at"`
	LastVerifiedAt      *time.Time            `json:"last_verified_at"`
	LastError           *string               `json:"last_error"`
	LastErrorAt         *time.Time            `json:"last_error_at"`
	RecordCount         int64                 `json:"record_count"`
	ErrorCount          int                   `json:"error_count"`
	FinancialAccount    *AccountRef           `json:"financial_account"`
	Credentials         []CredentialInfo      `json:"credentials"`
	Capabilities        []provider.Capability `json:"capabilities"`
	Resources           []ResourceState       `json:"resources"`
	Webhook             WebhookInfo           `json:"webhook"`
	AllowedActions      []string              `json:"allowed_actions"`
	ConnectedAt         *time.Time            `json:"connected_at"`
	DisconnectedAt      *time.Time            `json:"disconnected_at"`
	CreatedAt           time.Time             `json:"created_at"`
	UpdatedAt           time.Time             `json:"updated_at"`

	syncState map[string]time.Time
}

// ResourceState diz, para esta conexão, se cada recurso do provedor será sincronizado.
type ResourceState struct {
	Resource  provider.Resource `json:"resource"`
	Label     string            `json:"label"`
	Available bool              `json:"available"`
	Reason    string            `json:"reason,omitempty"`
	// SyncedUntil é a marca d'água da última sincronização concluída do recurso.
	SyncedUntil *time.Time `json:"synced_until"`
}

// TestResult é o resultado de um teste de conexão real.
type TestResult struct {
	OK         bool                       `json:"ok"`
	Status     string                     `json:"status"`
	Message    string                     `json:"message"`
	Report     *provider.ConnectionReport `json:"report"`
	TestedAt   time.Time                  `json:"tested_at"`
	Connection *Connection                `json:"connection"`
}

// Tipos e estados de uma execução de sincronização.
const (
	SyncIncremental = "incremental"
	SyncFull        = "full"
	SyncWebhook     = "webhook"

	RunQueued    = "queued"
	RunRunning   = "running"
	RunPartial   = "partial"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
)

// SyncRun é uma execução de sincronização.
type SyncRun struct {
	ID               uuid.UUID  `json:"id"`
	IntegrationID    uuid.UUID  `json:"integration_id"`
	SyncType         string     `json:"sync_type"`
	Trigger          string     `json:"trigger"`
	Status           string     `json:"status"`
	WindowFrom       *time.Time `json:"window_from"`
	WindowTo         *time.Time `json:"window_to"`
	Attempt          int        `json:"attempt"`
	PagesFetched     int        `json:"pages_fetched"`
	RecordsFetched   int        `json:"records_fetched"`
	RecordsPromoted  int        `json:"records_promoted"`
	RecordsDuplicate int        `json:"records_duplicate"`
	RecordsUpdated   int        `json:"records_updated"`
	RecordsConflict  int        `json:"records_conflict"`
	RecordsRejected  int        `json:"records_rejected"`
	ErrorCode        *string    `json:"error_code"`
	ErrorMessage     *string    `json:"error_message"`
	// Skipped lista os recursos não sincronizados nesta execução, com o motivo.
	Skipped     map[string]string `json:"skipped"`
	RequestedBy *uuid.UUID        `json:"requested_by"`
	StartedAt   *time.Time        `json:"started_at"`
	FinishedAt  *time.Time        `json:"finished_at"`
	CreatedAt   time.Time         `json:"created_at"`
}

// Estados de um registro coletado.
const (
	RecordFetched   = "fetched"
	RecordPromoted  = "promoted"
	RecordDuplicate = "duplicate"
	RecordUpdated   = "updated"
	RecordConflict  = "conflict"
	RecordRejected  = "rejected"
)

// Record é um registro coletado do provedor, com o destino que teve.
type Record struct {
	ID            uuid.UUID       `json:"id"`
	SyncID        *uuid.UUID      `json:"integration_sync_id"`
	WebhookEvent  *uuid.UUID      `json:"webhook_event_id"`
	Resource      string          `json:"resource"`
	RecordType    string          `json:"record_type"`
	ExternalID    string          `json:"external_id"`
	Status        string          `json:"status"`
	Reason        *string         `json:"reason"`
	Payload       json.RawMessage `json:"payload"`
	PayloadHash   string          `json:"payload_hash"`
	RawRecordID   *uuid.UUID      `json:"raw_record_id"`
	TransactionID *uuid.UUID      `json:"transaction_id"`
	MovementID    *uuid.UUID      `json:"movement_id"`
	FetchedAt     time.Time       `json:"fetched_at"`
}

// Estados de um evento de webhook.
const (
	EventReceived  = "received"
	EventProcessed = "processed"
	EventIgnored   = "ignored"
	EventFailed    = "failed"
	EventRejected  = "rejected"
)

// WebhookEvent é um evento recebido. Evento rejeitado não tem corpo guardado.
type WebhookEvent struct {
	ID              uuid.UUID  `json:"id"`
	IntegrationID   uuid.UUID  `json:"integration_id"`
	ProviderEventID *string    `json:"provider_event_id"`
	EventType       *string    `json:"event_type"`
	SignatureValid  bool       `json:"signature_valid"`
	Status          string     `json:"status"`
	Reason          *string    `json:"reason"`
	PayloadHash     string     `json:"payload_hash"`
	PayloadSize     int        `json:"payload_size"`
	ReceivedAt      time.Time  `json:"received_at"`
	ProcessedAt     *time.Time `json:"processed_at"`
}

func oneOf(value string, allowed ...string) bool {
	for _, item := range allowed {
		if item == value {
			return true
		}
	}
	return false
}

func nullable(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}

func truncate(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
}
