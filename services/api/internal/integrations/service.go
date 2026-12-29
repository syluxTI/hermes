package integrations

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const (
	// QueueName é a fila das tarefas de integração.
	QueueName = "integrations"
	// TaskSync executa uma sincronização; TaskWebhook processa um evento recebido.
	TaskSync    = "integrations.sync"
	TaskWebhook = "integrations.webhook"

	defaultPageSize = 50
	maxPageSize     = 200

	oauthStateTTL = 15 * time.Minute
	// refreshMargin: o token é renovado antes de vencer, para não expirar no meio de uma leitura.
	refreshMargin = 2 * time.Minute

	pgUniqueViolation = "23505"
)

// Queue é a fila durável (jobs.Queue).
type Queue interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID,
		payload any, idempotencyKey string) (uuid.UUID, error)
	Notify(ctx context.Context, queue string)
}

// Settings lê as configurações da instância (ops.Settings).
type Settings interface {
	Int(ctx context.Context, key string) (int, error)
}

// Service implementa a central de integrações.
type Service struct {
	database *db.DB
	cipher   *crypto.Cipher
	queue    Queue
	registry *provider.Registry
	settings Settings
	logger   *slog.Logger
	mailer   notify.Dispatcher

	now func() time.Time
	// retryWaits são as esperas entre tentativas de uma mesma página diante de falha transitória.
	retryWaits []time.Duration
	// maxRateWait limita quanto o worker espera, dentro da tarefa, por um Retry-After do provedor.
	maxRateWait time.Duration
	// pageHook é chamado depois de cada página gravada; só os testes o definem, para interromper a execução.
	pageHook func(pages int) error

	limiters sync.Map
	inbound  sync.Map
}

// NewService cria o serviço. settings e logger podem ser nil.
func NewService(database *db.DB, cipher *crypto.Cipher, queue Queue, registry *provider.Registry,
	settings Settings, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		database: database, cipher: cipher, queue: queue, registry: registry, settings: settings, logger: logger,
		now:         time.Now,
		retryWaits:  []time.Duration{time.Second, 4 * time.Second, 16 * time.Second},
		maxRateWait: 90 * time.Second,
	}
}

func (s *Service) settingInt(ctx context.Context, key string, fallback int) int {
	if s.settings != nil {
		if value, err := s.settings.Int(ctx, key); err == nil && value > 0 {
			return value
		}
	}
	return fallback
}

// Catalog devolve os provedores com o estado real de implementação de cada um.
func (s *Service) Catalog() []CatalogItem {
	entries := s.registry.Entries()
	out := make([]CatalogItem, 0, len(entries))
	for _, e := range entries {
		item := CatalogItem{Descriptor: e.Descriptor, Connectable: e.Adapter != nil}
		if item.Connectable {
			item.Status = StatusAvailable
		}
		out = append(out, item)
	}
	return out
}

func (s *Service) adapter(key string) (provider.Adapter, provider.Descriptor, error) {
	entry, ok := s.registry.Lookup(key)
	if !ok {
		return nil, provider.Descriptor{}, invalid("Provedor desconhecido", "provider_key", "unknown_provider")
	}
	if entry.Adapter == nil {
		return nil, entry.Descriptor, &UnavailableError{Detail: "Não é possível conectar " + entry.Descriptor.Name + ": " +
			entry.Descriptor.ImplementationNote}
	}
	return entry.Adapter, entry.Descriptor, nil
}

const connectionSelect = `SELECT i.id, i.client_id, i.company_id, c.legal_name, i.provider_key, i.display_name, i.status,
       i.status_reason, i.settings::text, i.sync_state::text, i.external_account->>'label', i.sync_interval_seconds,
       i.last_sync_at, i.next_sync_at, i.last_test_at, i.last_verified_at, i.last_error, i.last_error_at,
       i.record_count, i.error_count, i.connected_at, i.disconnected_at, i.created_at, i.updated_at
  FROM integrations i JOIN companies c ON c.id = i.company_id`

type syncState struct {
	Watermarks map[string]time.Time `json:"watermarks"`
}

func scanConnection(row pgx.Row) (*Connection, error) {
	var c Connection
	var settings, state string
	err := row.Scan(&c.ID, &c.ClientID, &c.CompanyID, &c.CompanyName, &c.ProviderKey, &c.DisplayName, &c.Status,
		&c.StatusReason, &settings, &state, &c.ExternalAccount, &c.SyncIntervalSeconds, &c.LastSyncAt, &c.NextSyncAt,
		&c.LastTestAt, &c.LastVerifiedAt, &c.LastError, &c.LastErrorAt, &c.RecordCount, &c.ErrorCount,
		&c.ConnectedAt, &c.DisconnectedAt, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, err
	}
	c.Settings = map[string]string{}
	_ = json.Unmarshal([]byte(settings), &c.Settings)
	var parsed syncState
	_ = json.Unmarshal([]byte(state), &parsed)
	c.syncState = parsed.Watermarks
	if c.syncState == nil {
		c.syncState = map[string]time.Time{}
	}
	return &c, nil
}

// getConnection lê a conexão e a completa com credenciais (só metadados), conta vinculada,
// capacidades efetivas e ações possíveis.
func (s *Service) getConnection(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*Connection, error) {
	query := connectionSelect + ` WHERE i.id = $1 AND i.deleted_at IS NULL`
	if lock {
		query += ` FOR UPDATE OF i`
	}
	c, err := scanConnection(tx.QueryRow(ctx, query, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return c, s.hydrate(ctx, tx, c)
}

func (s *Service) hydrate(ctx context.Context, tx pgx.Tx, c *Connection) error {
	entry, known := s.registry.Lookup(c.ProviderKey)
	d := entry.Descriptor
	if !known {
		// Provedor retirado do catálogo depois de a conexão existir: ela continua visível, sem capacidades.
		d = provider.Descriptor{Key: c.ProviderKey, Name: c.ProviderKey, Implementation: provider.ImplNotInvestigated,
			ImplementationNote: "O provedor desta conexão não está mais no catálogo."}
	}
	c.ProviderName, c.AuthType = d.Name, d.AuthType
	c.Implementation, c.ImplementationNote = d.Implementation, d.ImplementationNote

	type meta struct {
		fingerprint string
		createdAt   time.Time
		expiresAt   *time.Time
	}
	active := map[string]meta{}
	rows, err := tx.Query(ctx,
		`SELECT kind, fingerprint::text, created_at, expires_at FROM integration_credentials
		  WHERE integration_id = $1 AND revoked_at IS NULL`, c.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var kind string
		var m meta
		if err := rows.Scan(&kind, &m.fingerprint, &m.createdAt, &m.expiresAt); err != nil {
			rows.Close()
			return err
		}
		active[kind] = m
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	c.Credentials = []CredentialInfo{}
	add := func(kind, label string, required, managed bool) {
		info := CredentialInfo{Kind: kind, Label: label, Required: required, Managed: managed}
		if m, ok := active[kind]; ok {
			info.Configured = true
			info.Fingerprint, info.RotatedAt, info.ExpiresAt = &m.fingerprint, &m.createdAt, m.expiresAt
		}
		c.Credentials = append(c.Credentials, info)
	}
	for _, spec := range d.Credentials {
		add(spec.Kind, spec.Label, spec.Required, false)
	}
	if d.AuthType == provider.AuthOAuth2 {
		add(provider.CredOAuthToken, "Autorização da empresa (token OAuth)", true, true)
	}

	var account AccountRef
	err = tx.QueryRow(ctx,
		`SELECT id, display_name FROM financial_accounts
		  WHERE integration_id = $1 AND deleted_at IS NULL ORDER BY created_at, id LIMIT 1`, c.ID).
		Scan(&account.ID, &account.DisplayName)
	switch {
	case err == nil:
		c.FinancialAccount = &account
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}

	const needsAccount = "Vincule uma conta financeira a esta conexão: o extrato do provedor só é gravado em uma conta."
	c.Resources = []ResourceState{}
	accountBound := map[string]bool{}
	for _, spec := range d.Resources {
		state := ResourceState{Resource: spec.Resource, Label: spec.Label, Available: true}
		if spec.NeedsAccount && c.FinancialAccount == nil {
			state.Available, state.Reason = false, needsAccount
			accountBound[provider.CapBankStatements], accountBound[provider.CapBalances] = true, true
		}
		if at, ok := c.syncState[string(spec.Resource)]; ok {
			at := at
			state.SyncedUntil = &at
		}
		c.Resources = append(c.Resources, state)
	}
	c.Capabilities = make([]provider.Capability, 0, len(d.Capabilities))
	for _, capability := range d.Capabilities {
		if capability.Supported && accountBound[capability.Key] {
			capability.Supported, capability.Reason = false, needsAccount
		}
		c.Capabilities = append(c.Capabilities, capability)
	}
	c.Webhook = WebhookInfo{Supported: d.Webhook.Supported, Scheme: d.Webhook.Scheme, Help: d.Webhook.Help}
	if d.Webhook.Supported {
		c.Webhook.Path = "/api/v1/webhooks/integrations/" + c.ID.String()
		_, c.Webhook.Configured = active[provider.CredWebhookSecret]
	}

	c.AllowedActions = []string{}
	if known && entry.Adapter != nil {
		for _, action := range []string{ActionSetCredentials, ActionAuthorize, ActionTest, ActionSync, ActionDisconnect,
			ActionSuspend, ActionResume, ActionDelete} {
			if !Allowed(c.Status, action) {
				continue
			}
			if action == ActionAuthorize && d.AuthType != provider.AuthOAuth2 {
				continue
			}
			if action == ActionAuthorize && !hasCredential(c, provider.CredOAuthClient) {
				continue
			}
			if action == ActionTest && !credentialsReady(c) {
				continue
			}
			c.AllowedActions = append(c.AllowedActions, action)
		}
	} else if Allowed(c.Status, ActionDisconnect) {
		c.AllowedActions = append(c.AllowedActions, ActionDisconnect)
	}
	return nil
}

func hasCredential(c *Connection, kind string) bool {
	for _, info := range c.Credentials {
		if info.Kind == kind {
			return info.Configured
		}
	}
	return false
}

// credentialsReady: toda credencial obrigatória está no cofre.
func credentialsReady(c *Connection) bool {
	for _, info := range c.Credentials {
		if info.Required && !info.Configured {
			return false
		}
	}
	return len(c.Credentials) > 0
}

func (s *Service) entry(audit ops.Entry, c *Connection, action string, before, after any) ops.Entry {
	e := audit
	e.ClientID = &c.ClientID
	e.Action = action
	e.EntityType = "integration"
	e.EntityID = c.ID.String()
	e.Before, e.After = before, after
	return e
}

// summary é o que vai para a trilha: identifica a conexão sem nenhum dado de credencial.
// A chave do provedor entra como "provider" porque a trilha remove campos cujo nome contém "key".
func summary(c *Connection) map[string]any {
	return map[string]any{
		"provider": c.ProviderKey, "display_name": c.DisplayName, "company_id": c.CompanyID, "status": c.Status,
	}
}

// ListFilter filtra a listagem de conexões.
type ListFilter struct {
	ClientID  *uuid.UUID
	CompanyID *uuid.UUID
	Provider  string
	Status    string
	Limit     int
	Cursor    string
}

type timeCursor struct {
	At time.Time `json:"t"`
	ID uuid.UUID `json:"id"`
}

func encodeCursor(at time.Time, id uuid.UUID) string {
	raw, _ := json.Marshal(timeCursor{At: at.UTC(), ID: id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(value string) (*timeCursor, error) {
	if value == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	var cur timeCursor
	if err := json.Unmarshal(raw, &cur); err != nil || cur.At.IsZero() || cur.ID == uuid.Nil {
		return nil, ErrInvalidCursor
	}
	return &cur, nil
}

func pageLimit(limit int) int {
	switch {
	case limit <= 0:
		return defaultPageSize
	case limit > maxPageSize:
		return maxPageSize
	}
	return limit
}

// List pagina por (created_at, id) decrescente.
func (s *Service) List(ctx context.Context, scope db.Scope, f ListFilter) ([]Connection, string, error) {
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, "", err
	}
	limit := pageLimit(f.Limit)
	out := []Connection{}
	next := ""
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		where := []string{"i.deleted_at IS NULL"}
		args := []any{}
		arg := func(value any) string {
			args = append(args, value)
			return fmt.Sprintf("$%d", len(args))
		}
		if f.ClientID != nil {
			where = append(where, "i.client_id = "+arg(*f.ClientID))
		}
		if f.CompanyID != nil {
			where = append(where, "i.company_id = "+arg(*f.CompanyID))
		}
		if f.Provider != "" {
			where = append(where, "i.provider_key = "+arg(f.Provider))
		}
		if f.Status != "" {
			where = append(where, "i.status = "+arg(f.Status))
		}
		if cur != nil {
			where = append(where, "(i.created_at, i.id) < ("+arg(cur.At)+", "+arg(cur.ID)+")")
		}
		rows, err := tx.Query(ctx, connectionSelect+` WHERE `+strings.Join(where, " AND ")+
			` ORDER BY i.created_at DESC, i.id DESC LIMIT `+arg(limit+1), args...)
		if err != nil {
			return err
		}
		var found []*Connection
		for rows.Next() {
			c, err := scanConnection(rows)
			if err != nil {
				rows.Close()
				return err
			}
			found = append(found, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(found) > limit {
			found = found[:limit]
			last := found[limit-1]
			next = encodeCursor(last.CreatedAt, last.ID)
		}
		for _, c := range found {
			if err := s.hydrate(ctx, tx, c); err != nil {
				return err
			}
			out = append(out, *c)
		}
		return nil
	})
	return out, next, err
}

// Get devolve uma conexão do escopo.
func (s *Service) Get(ctx context.Context, scope db.Scope, id uuid.UUID) (*Connection, error) {
	var out *Connection
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.getConnection(ctx, tx, id, false)
		return err
	})
	return out, err
}

// CreateInput são os dados de uma nova conexão.
type CreateInput struct {
	CompanyID           uuid.UUID
	ProviderKey         string
	DisplayName         string
	Settings            map[string]string
	SyncIntervalSeconds *int
}

func validateSettings(d provider.Descriptor, given map[string]string) (map[string]string, error) {
	out := map[string]string{}
	known := map[string]bool{}
	for _, field := range d.Settings {
		known[field.Key] = true
		value := strings.TrimSpace(given[field.Key])
		if value == "" {
			value = field.Default
		}
		if value == "" {
			if field.Required {
				return nil, invalid(field.Label+" é obrigatório", "settings."+field.Key, "required")
			}
			continue
		}
		if len(field.Options) > 0 {
			valid := false
			for _, option := range field.Options {
				valid = valid || option.Value == value
			}
			if !valid {
				return nil, invalid(field.Label+" tem valor não aceito", "settings."+field.Key, "invalid_value")
			}
		}
		out[field.Key] = value
	}
	for key := range given {
		if !known[key] {
			return nil, invalid("Opção desconhecida para este provedor: "+key, "settings."+key, "unknown_field")
		}
	}
	return out, nil
}

func validateInterval(value *int) error {
	if value != nil && (*value < 300 || *value > 7*24*3600) {
		return invalid("O intervalo de sincronização deve ficar entre 300 segundos e 7 dias",
			"sync_interval_seconds", "out_of_range")
	}
	return nil
}

// Create registra uma conexão em not_configured: sem credencial e sem nenhuma chamada ao provedor.
func (s *Service) Create(ctx context.Context, scope db.Scope, audit ops.Entry, in CreateInput) (*Connection, error) {
	_, d, err := s.adapter(strings.TrimSpace(in.ProviderKey))
	if err != nil {
		return nil, err
	}
	settings, err := validateSettings(d, in.Settings)
	if err != nil {
		return nil, err
	}
	if err := validateInterval(in.SyncIntervalSeconds); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.DisplayName)
	if name == "" {
		name = d.Name
	}
	if len([]rune(name)) > 120 {
		return nil, invalid("O nome da conexão deve ter até 120 caracteres", "display_name", "too_long")
	}
	settingsJSON, _ := json.Marshal(settings)
	var out *Connection
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var clientID uuid.UUID
		err := tx.QueryRow(ctx,
			`SELECT client_id FROM companies WHERE id = $1 AND deleted_at IS NULL FOR SHARE`, in.CompanyID).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("company_id não corresponde a uma empresa existente", "company_id", "not_found")
		}
		if err != nil {
			return err
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx,
			`INSERT INTO integrations (client_id, company_id, provider_key, display_name, settings, sync_interval_seconds, created_by)
			 VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7) RETURNING id`,
			clientID, in.CompanyID, d.Key, name, string(settingsJSON), in.SyncIntervalSeconds, scope.UserID).Scan(&id)
		if err != nil {
			return err
		}
		if out, err = s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		return ops.LogTx(ctx, tx, s.entry(audit, out, "integrations.created", nil, summary(out)))
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == "integrations_provider_unique" {
		return nil, &StateError{Detail: "Esta empresa já tem uma conexão com " + d.Name + ". Use a conexão existente."}
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateInput altera nome, opções e intervalo. Campo nil não muda.
type UpdateInput struct {
	DisplayName         *string
	Settings            map[string]string
	SyncIntervalSeconds *int
	ClearInterval       bool
}

// Update altera a configuração não sigilosa. Mudar uma opção do provedor (o ambiente, por exemplo)
// invalida a verificação anterior: a conexão volta a aguardar autenticação.
func (s *Service) Update(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, in UpdateInput) (*Connection, error) {
	if err := validateInterval(in.SyncIntervalSeconds); err != nil {
		return nil, err
	}
	var out *Connection
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		before := summary(c)
		before["settings"] = c.Settings
		name := c.DisplayName
		if in.DisplayName != nil {
			name = strings.TrimSpace(*in.DisplayName)
			if name == "" || len([]rune(name)) > 120 {
				return invalid("O nome da conexão deve ter de 1 a 120 caracteres", "display_name", "invalid_value")
			}
		}
		settings := c.Settings
		settingsChanged := false
		if in.Settings != nil {
			_, d, err := s.adapter(c.ProviderKey)
			if err != nil {
				return err
			}
			if settings, err = validateSettings(d, in.Settings); err != nil {
				return err
			}
			left, _ := json.Marshal(c.Settings)
			right, _ := json.Marshal(settings)
			settingsChanged = string(left) != string(right)
		}
		if settingsChanged && oneOf(c.Status, StatusSyncing, StatusConnecting, StatusSuspended) {
			return &StateError{Detail: "As opções do provedor não podem mudar com a conexão " + statusLabels[c.Status] + "."}
		}
		interval := c.SyncIntervalSeconds
		if in.ClearInterval {
			interval = nil
		} else if in.SyncIntervalSeconds != nil {
			interval = in.SyncIntervalSeconds
		}
		settingsJSON, _ := json.Marshal(settings)
		if _, err := tx.Exec(ctx,
			`UPDATE integrations SET display_name = $2, settings = $3::jsonb, sync_interval_seconds = $4 WHERE id = $1`,
			id, name, string(settingsJSON), interval); err != nil {
			return err
		}
		if settingsChanged && oneOf(c.Status, StatusConnected, StatusConnectionError, StatusAuthExpired) {
			if err := s.setStatus(ctx, tx, id, StatusAwaitingAuth,
				"As opções do provedor mudaram; teste a conexão novamente."); err != nil {
				return err
			}
		}
		if out, err = s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		after := summary(out)
		after["settings"] = out.Settings
		return ops.LogTx(ctx, tx, s.entry(audit, out, "integrations.updated", before, after))
	})
	return out, err
}

func (s *Service) setStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, status, reason string) error {
	_, err := tx.Exec(ctx, `UPDATE integrations SET status = $2, status_reason = $3 WHERE id = $1`, id, status, nullable(reason))
	return err
}

// SetCredential grava (ou rotaciona) uma credencial digitada pelo operador. O valor é cifrado antes de
// tocar o banco e não volta em nenhuma resposta. Trocar a credencial de acesso invalida a verificação
// anterior: a conexão volta a aguardar autenticação até um novo teste real.
func (s *Service) SetCredential(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, kind string,
	values map[string]string) (*Connection, error) {
	var out *Connection
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		_, d, err := s.adapter(c.ProviderKey)
		if err != nil {
			return err
		}
		var spec *provider.CredentialSpec
		for i := range d.Credentials {
			if d.Credentials[i].Kind == kind {
				spec = &d.Credentials[i]
			}
		}
		if spec == nil {
			return &UnavailableError{Detail: d.Name + " não usa este tipo de credencial."}
		}
		secrets := map[string]string{}
		for _, field := range spec.Fields {
			value := strings.TrimSpace(values[field.Key])
			if value == "" {
				if field.Required {
					return invalid(field.Label+" é obrigatório", "values."+field.Key, "required")
				}
				continue
			}
			if len(value) < field.MinLength {
				return invalid(fmt.Sprintf("%s deve ter ao menos %d caracteres", field.Label, field.MinLength),
					"values."+field.Key, "too_short")
			}
			if len(value) > 4096 {
				return invalid(field.Label+" é longo demais", "values."+field.Key, "too_long")
			}
			secrets[field.Key] = value
		}
		for key := range values {
			known := false
			for _, field := range spec.Fields {
				known = known || field.Key == key
			}
			if !known {
				return invalid("Campo desconhecido para esta credencial: "+key, "values."+key, "unknown_field")
			}
		}
		access := kind != provider.CredWebhookSecret
		if access && !Allowed(c.Status, ActionSetCredentials) {
			return stateError(c.Status, ActionSetCredentials)
		}
		if !access && oneOf(c.Status, StatusDisconnected, StatusSuspended) {
			return stateError(c.Status, ActionSetCredentials)
		}
		rotated := hasCredential(c, kind)
		fingerprint, err := s.storeCredential(ctx, tx, c, kind, secrets, nil, scope.UserID, "rotated")
		if err != nil {
			return err
		}
		before := summary(c)
		if access {
			// A autorização OAuth anterior foi emitida para a aplicação antiga: deixa de valer com ela.
			if kind == provider.CredOAuthClient {
				if err := s.revokeCredential(ctx, tx, c.ID, provider.CredOAuthToken, scope.UserID, "client_replaced"); err != nil {
					return err
				}
			}
			reason := "Credencial registrada; teste a conexão para confirmar a comunicação com o provedor."
			if d.AuthType == provider.AuthOAuth2 {
				reason = "Aplicação registrada; falta a empresa autorizar o acesso no provedor."
			}
			if _, err := tx.Exec(ctx,
				`UPDATE integrations SET status = $2, status_reason = $3, disconnected_at = NULL, disconnected_by = NULL
				  WHERE id = $1`, id, StatusAwaitingAuth, reason); err != nil {
				return err
			}
		}
		if out, err = s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		action := "integrations.credential_set"
		if rotated {
			action = "integrations.credential_rotated"
		}
		after := summary(out)
		after["credential_kind"], after["fingerprint"] = kind, fingerprint
		return ops.LogTx(ctx, tx, s.entry(audit, out, action, before, after))
	})
	return out, err
}

// RevokeCredential apaga do cofre uma credencial opcional (o segredo do webhook). A credencial de
// acesso é revogada pela desconexão.
func (s *Service) RevokeCredential(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, kind, reason string) (*Connection, error) {
	if kind != provider.CredWebhookSecret {
		return nil, &StateError{Detail: "A credencial de acesso é revogada ao desconectar a integração."}
	}
	var out *Connection
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if !hasCredential(c, kind) {
			return &StateError{Detail: "Não há credencial deste tipo para revogar."}
		}
		if err := s.revokeCredential(ctx, tx, id, kind, scope.UserID, truncate(reason, 300)); err != nil {
			return err
		}
		if out, err = s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		after := summary(out)
		after["credential_kind"], after["reason"] = kind, truncate(reason, 300)
		return ops.LogTx(ctx, tx, s.entry(audit, out, "integrations.credential_revoked", summary(c), after))
	})
	return out, err
}

// SetAccount vincula (ou desvincula, com nil) a conta financeira que recebe o extrato do provedor.
func (s *Service) SetAccount(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, accountID *uuid.UUID) (*Connection, error) {
	var out *Connection
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if oneOf(c.Status, StatusSyncing) {
			return &StateError{Detail: "A conta vinculada não pode mudar durante uma sincronização."}
		}
		before := summary(c)
		if c.FinancialAccount != nil {
			before["financial_account_id"] = c.FinancialAccount.ID
		}
		if accountID != nil {
			var companyID uuid.UUID
			var linked *uuid.UUID
			var status string
			err := tx.QueryRow(ctx,
				`SELECT company_id, integration_id, status FROM financial_accounts
				  WHERE id = $1 AND client_id = $2 AND deleted_at IS NULL FOR UPDATE`, *accountID, c.ClientID).
				Scan(&companyID, &linked, &status)
			if errors.Is(err, pgx.ErrNoRows) {
				return invalid("financial_account_id não corresponde a uma conta deste cliente", "financial_account_id", "not_found")
			}
			if err != nil {
				return err
			}
			if companyID != c.CompanyID {
				return invalid("A conta precisa ser da mesma empresa da conexão", "financial_account_id", "invalid_reference")
			}
			if linked != nil && *linked != c.ID {
				return invalid("A conta já está vinculada a outra integração", "financial_account_id", "already_linked")
			}
			if status == "closed" {
				return invalid("Conta encerrada não pode receber lançamentos", "financial_account_id", "account_closed")
			}
		}
		if _, err := tx.Exec(ctx,
			`UPDATE financial_accounts SET integration_id = NULL WHERE integration_id = $1 AND ($2::uuid IS NULL OR id <> $2)`,
			id, accountID); err != nil {
			return err
		}
		if accountID != nil {
			if _, err := tx.Exec(ctx, `UPDATE financial_accounts SET integration_id = $1 WHERE id = $2`, id, *accountID); err != nil {
				return err
			}
		}
		if out, err = s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		after := summary(out)
		if accountID != nil {
			after["financial_account_id"] = *accountID
		}
		return ops.LogTx(ctx, tx, s.entry(audit, out, "integrations.account_linked", before, after))
	})
	return out, err
}

// Disconnect é a ação humana que encerra a conexão: as credenciais são apagadas do cofre e nada mais é
// buscado. O que já foi coletado permanece.
func (s *Service) Disconnect(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, reason string) (*Connection, error) {
	return s.shutdown(ctx, scope, audit, id, ActionDisconnect, StatusDisconnected, reason, true)
}

// Suspend bloqueia a conexão por decisão administrativa, com motivo. As credenciais permanecem.
func (s *Service) Suspend(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, reason string) (*Connection, error) {
	if strings.TrimSpace(reason) == "" {
		return nil, invalid("Informe o motivo da suspensão", "reason", "required")
	}
	return s.shutdown(ctx, scope, audit, id, ActionSuspend, StatusSuspended, reason, false)
}

func (s *Service) shutdown(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, action, status, reason string,
	revoke bool) (*Connection, error) {
	reason = truncate(reason, 300)
	var out *Connection
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if !Allowed(c.Status, action) {
			return stateError(c.Status, action)
		}
		if revoke {
			for _, kind := range []string{provider.CredAPIKey, provider.CredOAuthClient, provider.CredOAuthToken, provider.CredWebhookSecret} {
				if err := s.revokeCredential(ctx, tx, id, kind, scope.UserID, "disconnected"); err != nil {
					return err
				}
			}
		}
		// A execução viva é encerrada aqui; o worker, ao notar o estado, para sem gravar mais nada.
		if _, err := tx.Exec(ctx,
			`UPDATE integration_syncs SET status = 'failed', finished_at = now(), error_code = 'interrupted', error_message = $2
			  WHERE integration_id = $1 AND status IN ('queued', 'running', 'partial')`,
			id, "Sincronização interrompida: a conexão foi "+map[bool]string{true: "desconectada", false: "suspensa"}[revoke]+" pelo operador."); err != nil {
			return err
		}
		if revoke {
			_, err = tx.Exec(ctx,
				`UPDATE integrations SET status = $2, status_reason = $3, next_sync_at = NULL, disconnected_at = now(),
				        disconnected_by = $4, oauth_state_hash = NULL, oauth_state_expires_at = NULL, oauth_redirect_uri = NULL
				  WHERE id = $1`, id, status, nullable(reason), scope.UserID)
		} else {
			_, err = tx.Exec(ctx,
				`UPDATE integrations SET status = $2, status_reason = $3, next_sync_at = NULL WHERE id = $1`, id, status, reason)
		}
		if err != nil {
			return err
		}
		if out, err = s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		after := summary(out)
		after["reason"] = reason
		name := "integrations.disconnected"
		if !revoke {
			name = "integrations.suspended"
		}
		return ops.LogTx(ctx, tx, s.entry(audit, out, name, summary(c), after))
	})
	return out, err
}

// Resume tira a conexão da suspensão. Ela não volta a "connected" sozinha: precisa de novo teste real.
func (s *Service) Resume(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID) (*Connection, error) {
	var out *Connection
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if !Allowed(c.Status, ActionResume) {
			return stateError(c.Status, ActionResume)
		}
		status, reason := StatusNotConfigured, "Suspensão encerrada; registre a credencial."
		if credentialsReady(c) || hasCredential(c, provider.CredOAuthClient) || hasCredential(c, provider.CredAPIKey) {
			status, reason = StatusAwaitingAuth, "Suspensão encerrada; teste a conexão para voltar a sincronizar."
		}
		if err := s.setStatus(ctx, tx, id, status, reason); err != nil {
			return err
		}
		if out, err = s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		return ops.LogTx(ctx, tx, s.entry(audit, out, "integrations.resumed", summary(c), summary(out)))
	})
	return out, err
}

// Delete faz a exclusão lógica de uma conexão sem credencial ativa. O histórico coletado permanece.
func (s *Service) Delete(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID) error {
	return s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if !Allowed(c.Status, ActionDelete) {
			return &StateError{Detail: "Só é possível excluir uma conexão não configurada ou desconectada. Desconecte-a antes."}
		}
		if _, err := tx.Exec(ctx, `UPDATE financial_accounts SET integration_id = NULL WHERE integration_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE integrations SET deleted_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return ops.LogTx(ctx, tx, s.entry(audit, c, "integrations.deleted", summary(c), nil))
	})
}

// jitter espalha os agendamentos em ±10% para que as conexões não sincronizem todas no mesmo instante.
func jitter(interval time.Duration) time.Duration {
	return time.Duration(float64(interval) * (0.9 + 0.2*rand.Float64()))
}

func (s *Service) nextSync(ctx context.Context, c *Connection) time.Time {
	seconds := s.settingInt(ctx, ops.KeyIntegrationsSyncInterval, 3600)
	if c.SyncIntervalSeconds != nil {
		seconds = *c.SyncIntervalSeconds
	}
	return s.now().Add(jitter(time.Duration(seconds) * time.Second))
}

// readable traduz um erro do adaptador para a mensagem mostrada ao operador e o estado correspondente.
// As mensagens dos erros do contrato já saem sem segredo; secrets é a segunda barreira.
func readable(err error, secrets []string) (status, code, message string) {
	var limited *provider.RateLimitedError
	var transient *provider.TransientError
	var protocol *provider.ProtocolError
	switch {
	case errors.Is(err, provider.ErrCredentialMissing):
		return StatusAwaitingAuth, "credential_missing", "A credencial necessária não está registrada nesta conexão."
	case errors.Is(err, provider.ErrAuthExpired):
		return StatusAuthExpired, "auth_expired", "A autorização expirou ou foi revogada no provedor. Autorize novamente."
	case errors.Is(err, provider.ErrUnauthorized):
		return StatusAuthExpired, "unauthorized", "O provedor recusou a credencial (HTTP 401/403). Confira a credencial e o ambiente e registre-a novamente."
	case errors.As(err, &limited):
		return StatusConnectionError, "rate_limited", "O provedor recusou a chamada por limite de requisições. Tente de novo mais tarde."
	case errors.As(err, &transient):
		return StatusConnectionError, "provider_unavailable", truncate(provider.Redact(transient.Error(), secrets...), 400)
	case errors.As(err, &protocol):
		return StatusConnectionError, "provider_protocol", truncate(provider.Redact(protocol.Error(), secrets...), 400)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return StatusConnectionError, "interrupted", "A chamada ao provedor foi interrompida antes de terminar."
	}
	return StatusConnectionError, "internal", "Falha interna ao falar com o provedor."
}

// Test executa o teste de conexão real. É o único caminho para o estado connected.
func (s *Service) Test(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID) (*TestResult, error) {
	var adapter provider.Adapter
	var session provider.Session
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if adapter, _, err = s.adapter(c.ProviderKey); err != nil {
			return err
		}
		if !Allowed(c.Status, ActionTest) {
			return stateError(c.Status, ActionTest)
		}
		if !credentialsReady(c) {
			return &StateError{Detail: "Registre a credencial e conclua a autorização antes de testar a conexão."}
		}
		if session, err = s.loadSession(ctx, tx, c); err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`UPDATE integrations SET status = 'connecting', status_reason = NULL, last_test_at = now() WHERE id = $1`, id)
		return err
	})
	if err != nil {
		return nil, err
	}

	var report provider.ConnectionReport
	session, callErr := s.freshSession(ctx, scope, id, adapter, session, false)
	if callErr == nil {
		report, callErr = adapter.TestConnection(ctx, session)
		if errors.Is(callErr, provider.ErrUnauthorized) {
			if _, isOAuth := adapter.(provider.OAuthAdapter); isOAuth {
				if session, callErr = s.freshSession(ctx, scope, id, adapter, session, true); callErr == nil {
					report, callErr = adapter.TestConnection(ctx, session)
				}
			}
		}
	}

	result := &TestResult{TestedAt: s.now().UTC()}
	// O resultado é gravado mesmo que a requisição do operador tenha sido cancelada durante a chamada.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	err = s.database.InScope(saveCtx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		before := summary(c)
		if c.Status != StatusConnecting {
			// Outra ação (desconexão, suspensão) venceu a corrida: o teste não altera o estado decidido por ela.
			result.Status, result.Connection = c.Status, c
			result.Message = "O estado da conexão mudou durante o teste; o resultado não foi aplicado."
			return nil
		}
		if callErr == nil {
			account, _ := json.Marshal(map[string]string{"label": report.AccountLabel, "id": report.AccountID})
			next := s.nextSync(ctx, c)
			if _, err := tx.Exec(ctx,
				`UPDATE integrations SET status = 'connected', status_reason = NULL, last_verified_at = now(),
				        connected_at = COALESCE(connected_at, now()), connected_by = COALESCE(connected_by, $2),
				        external_account = $3::jsonb, last_error = NULL, last_error_at = NULL, error_count = 0,
				        next_sync_at = $4, disconnected_at = NULL, disconnected_by = NULL
				  WHERE id = $1`, id, scope.UserID, string(account), next); err != nil {
				return err
			}
			result.OK, result.Report = true, &report
			result.Message = "Comunicação com o provedor confirmada."
		} else {
			status, code, message := readable(callErr, session.SecretValues())
			if _, err := tx.Exec(ctx,
				`UPDATE integrations SET status = $2, status_reason = $3, last_error = $3, last_error_at = now(),
				        error_count = error_count + 1, next_sync_at = NULL
				  WHERE id = $1`, id, status, message); err != nil {
				return err
			}
			result.Message = message
			if code == "internal" {
				s.logger.Error("teste de conexão falhou por erro não classificado",
					slog.String("integracao", id.String()), slog.String("erro", provider.Redact(callErr.Error(), session.SecretValues()...)))
			}
		}
		out, err := s.getConnection(ctx, tx, id, false)
		if err != nil {
			return err
		}
		result.Status, result.Connection = out.Status, out
		after := summary(out)
		after["message"] = result.Message
		action := "integrations.test_failed"
		if result.OK {
			action = "integrations.connected"
			after["account"] = report.AccountLabel
		}
		return ops.LogTx(ctx, tx, s.entry(audit, out, action, before, after))
	})
	if err != nil {
		return nil, err
	}
	s.logger.Info("teste de conexão executado", slog.String("integracao", id.String()), slog.Bool("ok", result.OK),
		slog.String("estado", result.Status), slog.String("mensagem", result.Message))
	return result, nil
}

// AuthorizeResult é o que o operador precisa para dar o consentimento no provedor.
type AuthorizeResult struct {
	AuthorizationURL string    `json:"authorization_url"`
	ExpiresAt        time.Time `json:"expires_at"`
}

func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Fragment != "" || u.User != nil {
		return false
	}
	host := u.Hostname()
	return u.Scheme == "https" || (u.Scheme == "http" && (host == "localhost" || host == "127.0.0.1"))
}

// Authorize inicia o consentimento OAuth: gera o state (guardado só como hash, com validade curta) e
// devolve a URL do provedor. O client_secret nunca entra na URL.
func (s *Service) Authorize(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, redirectURI string) (*AuthorizeResult, error) {
	redirectURI = strings.TrimSpace(redirectURI)
	if !validRedirect(redirectURI) {
		return nil, invalid("redirect_uri deve ser um endereço https (ou http em localhost)", "redirect_uri", "invalid_value")
	}
	state, err := crypto.RandomToken(32)
	if err != nil {
		return nil, err
	}
	out := &AuthorizeResult{ExpiresAt: s.now().Add(oauthStateTTL).UTC()}
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		adapter, d, err := s.adapter(c.ProviderKey)
		if err != nil {
			return err
		}
		oauth, ok := adapter.(provider.OAuthAdapter)
		if !ok {
			return &UnavailableError{Detail: d.Name + " não usa autorização OAuth: registre a chave de API."}
		}
		if !Allowed(c.Status, ActionAuthorize) {
			return stateError(c.Status, ActionAuthorize)
		}
		if !hasCredential(c, provider.CredOAuthClient) {
			return &StateError{Detail: "Registre o client_id e o client_secret da aplicação antes de iniciar a autorização."}
		}
		session, err := s.loadSession(ctx, tx, c)
		if err != nil {
			return err
		}
		if out.AuthorizationURL, err = oauth.AuthorizationURL(session, state, redirectURI); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE integrations SET oauth_state_hash = $2, oauth_state_expires_at = $3, oauth_redirect_uri = $4,
			        status = $5, status_reason = $6
			  WHERE id = $1`, id, crypto.HashToken(state), out.ExpiresAt, redirectURI, StatusAwaitingAuth,
			"Aguardando a empresa autorizar o acesso no provedor."); err != nil {
			return err
		}
		after := summary(c)
		after["status"] = StatusAwaitingAuth
		return ops.LogTx(ctx, tx, s.entry(audit, c, "integrations.authorization_started", summary(c), after))
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CompleteOAuth conclui o consentimento: confere o state (proteção contra CSRF), troca o código por
// tokens, guarda-os no cofre e executa o teste de conexão real.
func (s *Service) CompleteOAuth(ctx context.Context, scope db.Scope, audit ops.Entry, state, code string) (*TestResult, error) {
	state, code = strings.TrimSpace(state), strings.TrimSpace(code)
	if state == "" || code == "" {
		return nil, invalid("state e code são obrigatórios", "state", "required")
	}
	const stale = "A autorização não corresponde a nenhuma solicitação pendente ou já expirou. Inicie a autorização de novo."
	var id uuid.UUID
	var adapter provider.OAuthAdapter
	var session provider.Session
	var redirect string
	// O state é consumido antes da troca: um mesmo retorno do provedor não é aceito duas vezes.
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var redirectURI *string
		err := tx.QueryRow(ctx,
			`SELECT id, oauth_redirect_uri FROM integrations
			  WHERE oauth_state_hash = $1 AND oauth_state_expires_at > $2 AND deleted_at IS NULL FOR UPDATE`,
			crypto.HashToken(state), s.now()).Scan(&id, &redirectURI)
		if errors.Is(err, pgx.ErrNoRows) {
			return &StateError{Detail: stale}
		}
		if err != nil {
			return err
		}
		c, err := s.getConnection(ctx, tx, id, false)
		if err != nil {
			return err
		}
		a, _, err := s.adapter(c.ProviderKey)
		if err != nil {
			return err
		}
		oauth, ok := a.(provider.OAuthAdapter)
		if !ok || redirectURI == nil || c.Status != StatusAwaitingAuth {
			return &StateError{Detail: stale}
		}
		adapter, redirect = oauth, *redirectURI
		if session, err = s.loadSession(ctx, tx, c); err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`UPDATE integrations SET oauth_state_hash = NULL, oauth_state_expires_at = NULL, oauth_redirect_uri = NULL WHERE id = $1`, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	tokens, err := adapter.Exchange(ctx, session, code, redirect)
	if err != nil {
		_, _, message := readable(err, append(session.SecretValues(), code))
		failure := "A troca do código de autorização falhou: " + message
		saveErr := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			c, err := s.getConnection(ctx, tx, id, true)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx,
				`UPDATE integrations SET status_reason = $2, last_error = $2, last_error_at = now(), error_count = error_count + 1
				  WHERE id = $1`, id, failure); err != nil {
				return err
			}
			after := summary(c)
			after["message"] = failure
			return ops.LogTx(ctx, tx, s.entry(audit, c, "integrations.authorization_failed", summary(c), after))
		})
		if saveErr != nil {
			return nil, saveErr
		}
		return nil, &StateError{Detail: failure}
	}
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if err := s.storeTokens(ctx, tx, c, tokens, scope.UserID); err != nil {
			return err
		}
		return ops.LogTx(ctx, tx, s.entry(audit, c, "integrations.authorized", summary(c), summary(c)))
	})
	if err != nil {
		return nil, err
	}
	return s.Test(ctx, scope, audit, id)
}

func (s *Service) storeTokens(ctx context.Context, tx pgx.Tx, c *Connection, tokens provider.OAuthTokens, actor *uuid.UUID) error {
	expires := tokens.ExpiresAt.UTC()
	_, err := s.storeCredential(ctx, tx, c, provider.CredOAuthToken, map[string]string{
		provider.SecretAccessToken: tokens.AccessToken, provider.SecretRefreshToken: tokens.RefreshToken,
	}, &expires, actor, "rotated")
	return err
}

// freshSession devolve a sessão com token de acesso válido. Em provedores OAuth, renova o token quando
// ele está para vencer (ou quando force é verdadeiro) e grava o novo par imediatamente: o provedor
// rotaciona o refresh_token, e perder o novo é perder o acesso. A linha da conexão fica travada durante
// a renovação para que API e worker não renovem ao mesmo tempo.
func (s *Service) freshSession(ctx context.Context, scope db.Scope, id uuid.UUID, adapter provider.Adapter,
	session provider.Session, force bool) (provider.Session, error) {
	oauth, ok := adapter.(provider.OAuthAdapter)
	if !ok {
		return session, nil
	}
	var refreshErr error
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		current, err := s.loadSession(ctx, tx, c)
		if err != nil {
			return err
		}
		var expiresAt *time.Time
		for _, info := range c.Credentials {
			if info.Kind == provider.CredOAuthToken {
				expiresAt = info.ExpiresAt
			}
		}
		renewedElsewhere := current.Secret(provider.SecretAccessToken) != session.Secret(provider.SecretAccessToken)
		session = current
		if renewedElsewhere || (!force && expiresAt != nil && expiresAt.After(s.now().Add(refreshMargin))) {
			return nil
		}
		tokens, err := oauth.Refresh(ctx, current)
		if err != nil {
			refreshErr = err
			return nil
		}
		if err := s.storeTokens(ctx, tx, c, tokens, nil); err != nil {
			return err
		}
		session.Secrets[provider.SecretAccessToken] = tokens.AccessToken
		session.Secrets[provider.SecretRefreshToken] = tokens.RefreshToken
		return nil
	})
	if err != nil {
		return session, err
	}
	return session, refreshErr
}

// secretKeys ordena as chaves para que a impressão digital não dependa da ordem do mapa.
func secretKeys(secrets map[string]string) []string {
	keys := make([]string, 0, len(secrets))
	for key := range secrets {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// UseMailer liga os avisos de integração por e-mail: sincronização falhada e registros a revisar.
func (s *Service) UseMailer(m notify.Dispatcher) *Service {
	s.mailer = m
	return s
}
