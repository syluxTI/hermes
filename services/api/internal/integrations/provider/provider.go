// Package provider define o contrato que todo adaptador de provedor externo cumpre.
//
// O núcleo financeiro não conhece provedor nenhum: ele recebe model.Normalized. O adaptador é a única
// peça que fala o protocolo do provedor, e o que ele não sabe fazer é declarado, nunca presumido:
// pedir um recurso fora das capacidades devolve ErrCapabilityUnsupported, jamais uma lista vazia que
// se confundiria com "não há dados".
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
)

// Resource é um conjunto de dados que o adaptador sabe ler de forma paginada.
type Resource string

const (
	ResourceAccounts     Resource = "accounts"
	ResourceTransactions Resource = "transactions"
	ResourceCharges      Resource = "charges"
	ResourceFees         Resource = "fees"
	ResourceStatements   Resource = "statements"
	ResourceReceivables  Resource = "receivables"
	ResourcePayables     Resource = "payables"
)

// Tipos de registro do núcleo que um registro bruto pode originar (raw_records.record_type).
const (
	RecordTransaction  = "transaction"
	RecordBankMovement = "bank_movement"
)

// Chaves de capacidade, na ordem de exibição (INTEGRATIONS §2.1).
const (
	CapAccounts           = "accounts"
	CapTransactions       = "transactions"
	CapCharges            = "charges"
	CapFees               = "fees"
	CapBankStatements     = "bank_statements"
	CapBalances           = "balances"
	CapSettlements        = "settlements"
	CapRefunds            = "refunds"
	CapWebhooks           = "webhooks"
	CapHistoricalBackfill = "historical_backfill"
	CapIncrementalCursor  = "incremental_cursor"
	CapWriteOperations    = "write_operations"
)

// CapabilityKeys lista todas as capacidades que um descritor precisa declarar.
var CapabilityKeys = []string{
	CapAccounts, CapTransactions, CapCharges, CapFees, CapBankStatements, CapBalances, CapSettlements,
	CapRefunds, CapWebhooks, CapHistoricalBackfill, CapIncrementalCursor, CapWriteOperations,
}

var capabilityLabels = map[string]string{
	CapAccounts:           "Contas",
	CapTransactions:       "Transações",
	CapCharges:            "Cobranças",
	CapFees:               "Taxas por transação",
	CapBankStatements:     "Extrato",
	CapBalances:           "Saldos",
	CapSettlements:        "Liquidações",
	CapRefunds:            "Estornos",
	CapWebhooks:           "Webhooks",
	CapHistoricalBackfill: "Carga histórica",
	CapIncrementalCursor:  "Sincronização incremental",
	CapWriteOperations:    "Operações de escrita no provedor",
}

// CapabilityLabel devolve o rótulo de exibição de uma capacidade.
func CapabilityLabel(key string) string {
	if label, ok := capabilityLabels[key]; ok {
		return label
	}
	return key
}

// Capability é uma capacidade declarada. Reason é obrigatório quando Supported é falso: é o texto
// que a interface mostra ao lado da capacidade indisponível.
type Capability struct {
	Key       string `json:"key"`
	Label     string `json:"label"`
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}

// Estados de implementação de um provedor no catálogo.
const (
	// ImplUnvalidated: adaptador implementado e aprovado na suíte de contrato, nunca exercitado com credencial real.
	ImplUnvalidated = "implemented_unvalidated"
	// ImplInvestigated: só a investigação documentada existe; não há adaptador.
	ImplInvestigated = "investigated_no_adapter"
	// ImplNotInvestigated: provedor previsto, sem investigação nem adaptador.
	ImplNotInvestigated = "not_investigated"
)

// Tipos de autenticação.
const (
	AuthAPIKey = "api_key"
	AuthOAuth2 = "oauth2"
)

// Tipos de credencial guardados no cofre.
const (
	CredAPIKey        = "api_key"
	CredOAuthClient   = "oauth_client"
	CredOAuthToken    = "oauth_token"
	CredWebhookSecret = "webhook_secret"
)

// Chaves dos segredos dentro de cada credencial.
const (
	SecretAPIKey       = "api_key"
	SecretClientID     = "client_id"
	SecretClientSecret = "client_secret"
	SecretAccessToken  = "access_token"
	SecretRefreshToken = "refresh_token"
	SecretWebhook      = "webhook_secret"
)

// Field descreve um campo que o operador digita ao configurar a conexão.
type Field struct {
	Key       string   `json:"key"`
	Label     string   `json:"label"`
	Help      string   `json:"help,omitempty"`
	Secret    bool     `json:"secret"`
	Required  bool     `json:"required"`
	MinLength int      `json:"min_length,omitempty"`
	Options   []Option `json:"options,omitempty"`
	Default   string   `json:"default,omitempty"`
}

// Option é um valor aceito por um campo de escolha.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// CredentialSpec descreve uma credencial que o provedor exige ou aceita.
type CredentialSpec struct {
	Kind     string  `json:"kind"`
	Label    string  `json:"label"`
	Help     string  `json:"help,omitempty"`
	Required bool    `json:"required"`
	Fields   []Field `json:"fields"`
}

// ResourceSpec liga um recurso do provedor ao tipo de registro do núcleo que ele origina.
type ResourceSpec struct {
	Resource   Resource `json:"resource"`
	Label      string   `json:"label"`
	RecordType string   `json:"record_type"`
	// NeedsAccount: o recurso só é sincronizado quando há uma conta financeira vinculada à conexão.
	NeedsAccount bool `json:"needs_account"`
}

// WebhookSpec descreve como o provedor autentica os eventos que envia.
type WebhookSpec struct {
	Supported bool   `json:"supported"`
	Scheme    string `json:"scheme,omitempty"`
	Help      string `json:"help,omitempty"`
}

// Descriptor é a ficha de um provedor no catálogo: o que ele é, como se autentica e o que entrega.
type Descriptor struct {
	Key                string           `json:"key"`
	Name               string           `json:"name"`
	Category           string           `json:"category"`
	Description        string           `json:"description"`
	AuthType           string           `json:"auth_type"`
	Implementation     string           `json:"implementation"`
	ImplementationNote string           `json:"implementation_note"`
	DocsURL            string           `json:"docs_url,omitempty"`
	InvestigatedAt     string           `json:"investigated_at,omitempty"`
	Credentials        []CredentialSpec `json:"credentials"`
	Settings           []Field          `json:"settings"`
	Capabilities       []Capability     `json:"capabilities"`
	Resources          []ResourceSpec   `json:"resources"`
	Webhook            WebhookSpec      `json:"webhook"`
	// MaxHistoryDays é o histórico máximo que o provedor declara; 0 = não informado na documentação.
	MaxHistoryDays int `json:"max_history_days"`
}

// Supports informa se a capacidade foi declarada como suportada.
func (d Descriptor) Supports(key string) bool {
	for _, c := range d.Capabilities {
		if c.Key == key {
			return c.Supported
		}
	}
	return false
}

// HasResource informa se o recurso está entre os que o adaptador lê.
func (d Descriptor) HasResource(r Resource) bool {
	for _, spec := range d.Resources {
		if spec.Resource == r {
			return true
		}
	}
	return false
}

// Caps monta a lista completa de capacidades a partir das suportadas e das razões de indisponibilidade.
// Toda capacidade fora de supported precisa de razão: faltar uma é erro de programação e causa pânico
// na inicialização, não uma capacidade "indisponível" sem explicação na interface.
func Caps(supported []string, unavailable map[string]string) []Capability {
	on := make(map[string]bool, len(supported))
	for _, key := range supported {
		on[key] = true
	}
	out := make([]Capability, 0, len(CapabilityKeys))
	for _, key := range CapabilityKeys {
		c := Capability{Key: key, Label: CapabilityLabel(key), Supported: on[key]}
		if !c.Supported {
			c.Reason = unavailable[key]
			if c.Reason == "" {
				panic("provider: capacidade " + key + " indisponível sem razão declarada")
			}
		}
		out = append(out, c)
	}
	return out
}

// Session é o que o adaptador recebe para falar com o provedor: os segredos já decifrados e as
// opções não sigilosas da conexão. Nunca é serializada, registrada em log nem devolvida pela API.
type Session struct {
	Secrets  map[string]string
	Settings map[string]string
}

// Secret devolve o segredo pedido ou vazio.
func (s Session) Secret(key string) string { return s.Secrets[key] }

// Setting devolve a opção pedida ou vazio.
func (s Session) Setting(key string) string { return s.Settings[key] }

// SecretValues lista os valores sigilosos da sessão, para redação de mensagens.
func (s Session) SecretValues() []string {
	out := make([]string, 0, len(s.Secrets))
	for _, value := range s.Secrets {
		if value != "" {
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}

// ConnectionReport é o resultado de uma comunicação real com o provedor.
type ConnectionReport struct {
	// AccountLabel identifica a conta do provedor que respondeu (razão social, por exemplo), quando o provedor informa.
	AccountLabel string `json:"account_label,omitempty"`
	// AccountID é o identificador da conta no provedor, quando informado.
	AccountID string `json:"account_id,omitempty"`
	// Detail descreve em uma frase o que foi consultado.
	Detail string `json:"detail"`
}

// Window delimita uma leitura. Since, quando presente, é a marca d'água da última sincronização
// concluída: o adaptador que suporta leitura incremental busca só o que mudou depois dela.
type Window struct {
	From  time.Time
	To    time.Time
	Since *time.Time
}

// RawRecord é um registro como o provedor entregou. Payload é o objeto original, intocado.
type RawRecord struct {
	Resource   Resource
	RecordType string
	ExternalID string
	Payload    json.RawMessage
	// Sequence ordena registros do mesmo instante (posição no extrato do provedor); 0 = sem ordem conhecida.
	Sequence int64
}

// Page é uma página de leitura. NextCursor vazio encerra o recurso. Watermark, quando o adaptador
// suporta leitura incremental, é o instante até o qual a leitura desta janela está completa.
type Page struct {
	Records    []RawRecord
	NextCursor string
	Watermark  *time.Time
}

// WebhookEvent é um evento recebido, já autenticado e decodificado.
type WebhookEvent struct {
	EventID   string
	EventType string
	Records   []RawRecord
}

// RateLimitPolicy é o limite que o adaptador pede ao motor de sincronização.
type RateLimitPolicy struct {
	// RequestsPerSecond é a taxa sustentada; Burst, a rajada.
	RequestsPerSecond float64
	Burst             int
}

// OAuthTokens é o resultado de uma troca de código ou de uma renovação.
type OAuthTokens struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
}

// Adapter é o contrato de um provedor.
type Adapter interface {
	Descriptor() Descriptor
	// TestConnection faz uma chamada real e autenticada ao provedor. É o único caminho para o estado connected.
	TestConnection(ctx context.Context, s Session) (ConnectionReport, error)
	// Fetch lê uma página do recurso. cursor vazio pede a primeira página; o cursor devolvido é opaco.
	Fetch(ctx context.Context, s Session, resource Resource, w Window, cursor string) (Page, error)
	// Normalize traduz o registro bruto para o tipo canônico do núcleo, sem inventar valor ausente.
	Normalize(rec RawRecord) (model.Normalized, error)
	// VerifyWebhook autentica a requisição recebida antes de qualquer leitura do conteúdo.
	VerifyWebhook(r *http.Request, body []byte, secret []byte, now time.Time) error
	// ParseWebhook decodifica um corpo já autenticado.
	ParseWebhook(body []byte) ([]WebhookEvent, error)
	RateLimit() RateLimitPolicy
}

// OAuthAdapter é cumprido por provedores com OAuth 2.0 (código de autorização).
type OAuthAdapter interface {
	Adapter
	// AuthorizationURL monta a URL de consentimento com o state informado.
	AuthorizationURL(s Session, state, redirectURI string) (string, error)
	// Exchange troca o código de autorização por tokens.
	Exchange(ctx context.Context, s Session, code, redirectURI string) (OAuthTokens, error)
	// Refresh renova o token de acesso. Falha definitiva devolve ErrAuthExpired.
	Refresh(ctx context.Context, s Session) (OAuthTokens, error)
}

var (
	// ErrCapabilityUnsupported: o adaptador não oferece o que foi pedido.
	ErrCapabilityUnsupported = errors.New("capacidade não suportada por este provedor")
	// ErrCredentialMissing: a sessão não traz a credencial necessária.
	ErrCredentialMissing = errors.New("credencial ausente")
	// ErrUnauthorized: o provedor recusou a credencial (401/403).
	ErrUnauthorized = errors.New("o provedor recusou a credencial")
	// ErrAuthExpired: o acesso expirou ou foi revogado e não pôde ser renovado.
	ErrAuthExpired = errors.New("autorização expirada ou revogada no provedor")
	// ErrInvalidSignature: a assinatura do webhook não confere.
	ErrInvalidSignature = errors.New("assinatura do webhook inválida")
	// ErrReplay: o webhook é antigo demais para ser aceito.
	ErrReplay = errors.New("webhook fora da janela de tempo aceita")
)

// RateLimitedError: o provedor respondeu 429. RetryAfter é o que ele pediu para esperar (zero = não informou).
type RateLimitedError struct {
	RetryAfter time.Duration
	Detail     string
}

func (e *RateLimitedError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("limite de requisições do provedor atingido; nova tentativa em %s", e.RetryAfter.Round(time.Second))
	}
	return "limite de requisições do provedor atingido"
}

// TransientError: falha de rede ou erro 5xx; vale tentar de novo.
type TransientError struct {
	Status int
	Detail string
}

func (e *TransientError) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("o provedor respondeu HTTP %d: %s", e.Status, e.Detail)
	}
	return "falha de comunicação com o provedor: " + e.Detail
}

// ProtocolError: o provedor respondeu algo que o adaptador não sabe interpretar; repetir não resolve.
type ProtocolError struct {
	Status int
	Detail string
}

func (e *ProtocolError) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("resposta inesperada do provedor (HTTP %d): %s", e.Status, e.Detail)
	}
	return "resposta inesperada do provedor: " + e.Detail
}

// RecordError: um registro específico não pôde ser normalizado. O motivo vai para o histórico da sincronização.
type RecordError struct {
	Reason string
}

func (e *RecordError) Error() string { return e.Reason }

func Retryable(err error) bool {
	if err == nil {
		return false
	}
	var limited *RateLimitedError
	var transient *TransientError
	var protocol *ProtocolError
	var record *RecordError
	switch {
	case errors.As(err, &limited), errors.As(err, &transient):
		return true
	case errors.Is(err, ErrUnauthorized), errors.Is(err, ErrAuthExpired), errors.Is(err, ErrCredentialMissing),
		errors.Is(err, ErrCapabilityUnsupported), errors.Is(err, ErrInvalidSignature), errors.Is(err, ErrReplay):
		return false
	case errors.As(err, &protocol), errors.As(err, &record):
		return false
	}
	return true
}

// Reject cria um RecordError.
func Reject(format string, args ...any) error {
	return &RecordError{Reason: fmt.Sprintf(format, args...)}
}

// Entry é uma linha do catálogo: o descritor e, quando existe, o adaptador.
type Entry struct {
	Descriptor Descriptor
	Adapter    Adapter
}

// Registry é o catálogo de provedores.
type Registry struct {
	entries []Entry
	index   map[string]int
}

// NewRegistry cria um catálogo vazio.
func NewRegistry() *Registry {
	return &Registry{index: map[string]int{}}
}

// Register acrescenta um adaptador. Chave repetida ou descritor incoerente causa pânico na inicialização.
func (r *Registry) Register(a Adapter) {
	d := a.Descriptor()
	if err := ValidateDescriptor(d); err != nil {
		panic("provider: " + err.Error())
	}
	r.add(Entry{Descriptor: d, Adapter: a})
}

// Describe acrescenta ao catálogo um provedor sem adaptador (somente investigação, ou previsto).
func (r *Registry) Describe(d Descriptor) {
	if d.Implementation == ImplUnvalidated {
		panic("provider: " + d.Key + " declarado como implementado sem adaptador")
	}
	if err := ValidateDescriptor(d); err != nil {
		panic("provider: " + err.Error())
	}
	r.add(Entry{Descriptor: d})
}

func (r *Registry) add(e Entry) {
	if _, exists := r.index[e.Descriptor.Key]; exists {
		panic("provider: chave duplicada no catálogo: " + e.Descriptor.Key)
	}
	r.index[e.Descriptor.Key] = len(r.entries)
	r.entries = append(r.entries, e)
}

// Entries devolve o catálogo na ordem de registro.
func (r *Registry) Entries() []Entry {
	return append([]Entry(nil), r.entries...)
}

// Lookup devolve a linha do catálogo.
func (r *Registry) Lookup(key string) (Entry, bool) {
	i, ok := r.index[key]
	if !ok {
		return Entry{}, false
	}
	return r.entries[i], true
}

// ValidateDescriptor confere a coerência de um descritor: toda capacidade declarada, razão em toda
// indisponível, escrita externa desligada (INTEGRATIONS §2.2) e recursos condizentes com as capacidades.
func ValidateDescriptor(d Descriptor) error {
	if d.Key == "" || d.Name == "" {
		return errors.New("descritor sem chave ou nome")
	}
	switch d.Implementation {
	case ImplUnvalidated, ImplInvestigated, ImplNotInvestigated:
	default:
		return fmt.Errorf("%s: estado de implementação %q desconhecido", d.Key, d.Implementation)
	}
	if d.ImplementationNote == "" {
		return fmt.Errorf("%s: estado de implementação sem explicação", d.Key)
	}
	seen := map[string]bool{}
	for _, c := range d.Capabilities {
		if seen[c.Key] {
			return fmt.Errorf("%s: capacidade %s declarada duas vezes", d.Key, c.Key)
		}
		seen[c.Key] = true
		if !c.Supported && c.Reason == "" {
			return fmt.Errorf("%s: capacidade %s indisponível sem razão", d.Key, c.Key)
		}
		if c.Key == CapWriteOperations && c.Supported {
			return fmt.Errorf("%s: operações de escrita não podem ser declaradas como suportadas", d.Key)
		}
	}
	for _, key := range CapabilityKeys {
		if !seen[key] {
			return fmt.Errorf("%s: capacidade %s não declarada", d.Key, key)
		}
	}
	if d.Webhook.Supported != d.Supports(CapWebhooks) {
		return fmt.Errorf("%s: especificação de webhook diverge da capacidade declarada", d.Key)
	}
	if d.Implementation != ImplUnvalidated {
		if len(d.Resources) > 0 {
			return fmt.Errorf("%s: provedor sem adaptador não pode declarar recursos", d.Key)
		}
		for _, c := range d.Capabilities {
			if c.Supported {
				return fmt.Errorf("%s: provedor sem adaptador não pode declarar capacidade suportada", d.Key)
			}
		}
		return nil
	}
	if d.AuthType != AuthAPIKey && d.AuthType != AuthOAuth2 {
		return fmt.Errorf("%s: tipo de autenticação %q desconhecido", d.Key, d.AuthType)
	}
	for _, spec := range d.Resources {
		if spec.RecordType != RecordTransaction && spec.RecordType != RecordBankMovement {
			return fmt.Errorf("%s: recurso %s com tipo de registro %q desconhecido", d.Key, spec.Resource, spec.RecordType)
		}
		if spec.Label == "" {
			return fmt.Errorf("%s: recurso %s sem rótulo", d.Key, spec.Resource)
		}
	}
	return nil
}
