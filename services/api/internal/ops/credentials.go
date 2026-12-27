package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const (
	CredentialAIAPIKey     = "ai.api_key"
	CredentialMailAPIKey   = "mail.api_key"
	CredentialMetricsToken = "metrics.token"
)

type CredentialDef struct {
	Key         string `json:"key"`
	Group       string `json:"group"`
	GroupLabel  string `json:"group_label"`
	Label       string `json:"label"`
	Description string `json:"description"`
	EnvVar      string `json:"env_var"`
	MinLength   int    `json:"min_length"`
	Hint        string `json:"hint"`
}

var credentialCatalog = []CredentialDef{
	{
		Key: CredentialAIAPIKey, Group: "ai", GroupLabel: "Inteligência artificial",
		Label:       "Chave da API da Anthropic",
		Description: "Autentica as análises de IA na Messages API. Sem chave aqui nem na variável de ambiente, as rotas de IA respondem indisponível e nada é enviado para fora.",
		EnvVar:      "HERMES_ANTHROPIC_API_KEY", MinLength: 20,
		Hint: "Começa por sk-ant-. Passa a valer na análise seguinte, sem reiniciar o serviço.",
	},
	{
		Key: CredentialMailAPIKey, Group: "mail", GroupLabel: "Envio de e-mail",
		Label:       "Chave da API do Brevo",
		Description: "Autentica o envio de e-mail transacional da instância. Sem chave aqui nem na variável de ambiente, nenhum e-mail sai e cada tentativa fica registrada como não enviada, com o motivo.",
		EnvVar:      "HERMES_BREVO_API_KEY", MinLength: 32,
		Hint: "Começa por xkeysib-. Passa a valer no envio seguinte, sem reiniciar o serviço.",
	},
	{
		Key: CredentialMetricsToken, Group: "observability", GroupLabel: "Observabilidade",
		Label:       "Token do endpoint /metrics",
		Description: "Autoriza a coleta de métricas em Authorization: Bearer. Sem token em lugar nenhum, a rota /metrics responde 404.",
		EnvVar:      "HERMES_METRICS_TOKEN", MinLength: 32,
		Hint: "Pelo menos 32 caracteres. Passa a valer na coleta seguinte, sem reiniciar o serviço.",
	},
}

var credentialIndex = func() map[string]CredentialDef {
	index := make(map[string]CredentialDef, len(credentialCatalog))
	for _, def := range credentialCatalog {
		index[def.Key] = def
	}
	return index
}()

func CredentialCatalog() []CredentialDef {
	return append([]CredentialDef(nil), credentialCatalog...)
}

const (
	CredentialSourceVault = "vault"
	CredentialSourceEnv   = "env"
	CredentialSourceNone  = "none"

	CredentialStatusConfigured = "configurada"
	CredentialStatusExpired    = "vencida"
	CredentialStatusMissing    = "nao_configurada"
)

type Credential struct {
	CredentialDef
	Source         string     `json:"source"`
	Status         string     `json:"status"`
	Configured     bool       `json:"configured"`
	Fingerprint    *string    `json:"fingerprint"`
	EncryptionVer  *int       `json:"encryption_version"`
	ExpiresAt      *time.Time `json:"expires_at"`
	ConfiguredAt   *time.Time `json:"configured_at"`
	ConfiguredBy   *string    `json:"configured_by"`
	ConfiguredByID *uuid.UUID `json:"configured_by_id"`
	RevokedAt      *time.Time `json:"revoked_at"`
	RevokedBy      *string    `json:"revoked_by"`
	Rotations      int        `json:"rotations"`
	EnvPresent     bool       `json:"env_present"`
}

var (
	ErrUnknownCredential = errors.New("credencial desconhecida")
	ErrNoCredential      = errors.New("credencial não registrada no cofre")
)

type CredentialError struct {
	Detail string
	Fields []httpx.FieldError
}

func (e *CredentialError) Error() string { return e.Detail }

type Vault struct {
	database *db.DB
	cipher   *crypto.Cipher
	env      func(string) string
	now      func() time.Time
}

func NewVault(database *db.DB, cipher *crypto.Cipher) *Vault {
	return &Vault{database: database, cipher: cipher, env: os.Getenv, now: time.Now}
}

func credentialFingerprint(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])[:12]
}

func (v *Vault) Secret(ctx context.Context, key string) (string, error) {
	def, known := credentialIndex[key]
	if !known {
		return "", fmt.Errorf("%w: %s", ErrUnknownCredential, key)
	}
	secret, err := v.stored(ctx, key)
	if err != nil {
		return "", err
	}
	if secret != "" {
		return secret, nil
	}
	return strings.TrimSpace(v.env(def.EnvVar)), nil
}

func (v *Vault) stored(ctx context.Context, key string) (string, error) {
	if v.database == nil || v.cipher == nil {
		return "", nil
	}
	var sealed []byte
	var expiresAt *time.Time
	err := v.database.Pool().QueryRow(ctx,
		`SELECT encrypted_value, expires_at FROM instance_credentials
		  WHERE key = $1 AND revoked_at IS NULL`, key).Scan(&sealed, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("leitura da credencial %s falhou: %w", key, err)
	}
	if expiresAt != nil && !expiresAt.After(v.now()) {
		return "", nil
	}
	plain, err := v.cipher.Open(sealed)
	if err != nil {
		return "", errors.New("credencial do cofre não pôde ser decifrada com a chave atual")
	}
	return string(plain), nil
}

func (v *Vault) Configured(ctx context.Context, key string) bool {
	secret, err := v.Secret(ctx, key)
	return err == nil && secret != ""
}

type credentialRow struct {
	fingerprint   string
	encryptionVer int
	expiresAt     *time.Time
	createdAt     time.Time
	createdBy     *uuid.UUID
	createdByName *string
	revokedAt     *time.Time
	revokedByName *string
}

func (v *Vault) List(ctx context.Context) ([]Credential, error) {
	return v.listWith(ctx, v.database.Pool())
}

const credentialQuery = `SELECT c.key, c.fingerprint, c.key_version, c.expires_at, c.created_at, c.created_by,
	        a.full_name, c.revoked_at, r.full_name
	   FROM instance_credentials c
	   LEFT JOIN users a ON a.id = c.created_by
	   LEFT JOIN users r ON r.id = c.revoked_by
	  ORDER BY c.key, c.created_at DESC`

func (v *Vault) listWith(ctx context.Context, q querier) ([]Credential, error) {
	rows, err := q.Query(ctx, credentialQuery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	active := map[string]credentialRow{}
	last := map[string]credentialRow{}
	revoked := map[string]int{}
	for rows.Next() {
		var key string
		var row credentialRow
		if err := rows.Scan(&key, &row.fingerprint, &row.encryptionVer, &row.expiresAt, &row.createdAt,
			&row.createdBy, &row.createdByName, &row.revokedAt, &row.revokedByName); err != nil {
			return nil, err
		}
		if row.revokedAt == nil {
			active[key] = row
		} else {
			revoked[key]++
		}
		if _, seen := last[key]; !seen {
			last[key] = row
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	now := v.now()
	out := make([]Credential, 0, len(credentialCatalog))
	for _, def := range credentialCatalog {
		out = append(out, v.credentialOf(def, active, last, revoked, now))
	}
	return out, nil
}

func (v *Vault) credentialOf(def CredentialDef, active, last map[string]credentialRow, revoked map[string]int,
	now time.Time) Credential {
	item := Credential{CredentialDef: def, Source: CredentialSourceNone, Status: CredentialStatusMissing,
		Rotations: revoked[def.Key], EnvPresent: strings.TrimSpace(v.env(def.EnvVar)) != ""}
	row, isActive := active[def.Key]
	if !isActive {
		if previous, ok := last[def.Key]; ok {
			item.RevokedAt = previous.revokedAt
			item.RevokedBy = previous.revokedByName
		}
		if item.EnvPresent {
			item.Source = CredentialSourceEnv
			item.Status = CredentialStatusConfigured
			item.Configured = true
		}
		return item
	}
	fingerprint, version, configuredAt := row.fingerprint, row.encryptionVer, row.createdAt
	item.Fingerprint = &fingerprint
	item.EncryptionVer = &version
	item.ExpiresAt = row.expiresAt
	item.ConfiguredAt = &configuredAt
	item.ConfiguredBy = row.createdByName
	item.ConfiguredByID = row.createdBy
	item.Source = CredentialSourceVault
	item.Status = CredentialStatusConfigured
	item.Configured = true
	if row.expiresAt != nil && !row.expiresAt.After(now) {
		item.Status = CredentialStatusExpired
		item.Configured = item.EnvPresent
		if item.EnvPresent {
			item.Source = CredentialSourceEnv
		}
	}
	return item
}

const credentialsLock = `SELECT pg_advisory_xact_lock(hashtext('hermes.instance_credentials'))`

func (v *Vault) Put(ctx context.Context, scope db.Scope, key, secret string, expiresAt *time.Time,
	reason string, entry Entry) ([]Credential, error) {
	def, known := credentialIndex[key]
	if !known {
		return nil, fmt.Errorf("%w: %s", ErrUnknownCredential, key)
	}
	reason = strings.TrimSpace(reason)
	failure := &CredentialError{}
	if reason == "" {
		failure.Fields = append(failure.Fields, httpx.FieldError{Field: "reason", Code: "required"})
		failure.Detail = "Informe o motivo do registro da credencial"
	}
	if code, detail := validateSecret(def, secret); code != "" {
		failure.Fields = append(failure.Fields, httpx.FieldError{Field: "secret", Code: code})
		if failure.Detail == "" {
			failure.Detail = detail
		}
	}
	if expiresAt != nil && !expiresAt.After(v.now()) {
		failure.Fields = append(failure.Fields, httpx.FieldError{Field: "expires_at", Code: "in_the_past"})
		if failure.Detail == "" {
			failure.Detail = "A validade informada já passou"
		}
	}
	if len(failure.Fields) > 0 {
		return nil, failure
	}

	sealed, err := v.cipher.Seal([]byte(secret))
	if err != nil {
		return nil, err
	}
	fingerprint := credentialFingerprint(secret)

	var out []Credential
	err = v.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, credentialsLock); err != nil {
			return err
		}
		previous, err := activeCredentialSummary(ctx, tx, key)
		if err != nil {
			return err
		}
		if err := revokeActiveCredential(ctx, tx, key, scope.UserID, reason); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO instance_credentials (key, encrypted_value, key_version, fingerprint, expires_at, created_by)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			key, sealed, crypto.KeyVersion, fingerprint, expiresAt, scope.UserID); err != nil {
			return err
		}
		log := entry
		log.ClientID = nil
		log.Action = "credentials.stored"
		log.EntityType = "instance_credential"
		log.EntityID = key
		log.Before = previous
		log.After = map[string]any{"fingerprint": fingerprint, "encryption_version": crypto.KeyVersion,
			"expires_at": expiresAt, "reason": reason}
		if err := LogTx(ctx, tx, log); err != nil {
			return err
		}
		out, err = v.listWith(ctx, tx)
		return err
	})
	return out, err
}

func (v *Vault) Revoke(ctx context.Context, scope db.Scope, key, reason string, entry Entry) ([]Credential, error) {
	if _, known := credentialIndex[key]; !known {
		return nil, fmt.Errorf("%w: %s", ErrUnknownCredential, key)
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, &CredentialError{Detail: "Informe o motivo da revogação",
			Fields: []httpx.FieldError{{Field: "reason", Code: "required"}}}
	}
	var out []Credential
	err := v.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, credentialsLock); err != nil {
			return err
		}
		previous, err := activeCredentialSummary(ctx, tx, key)
		if err != nil {
			return err
		}
		if previous == nil {
			return ErrNoCredential
		}
		if err := revokeActiveCredential(ctx, tx, key, scope.UserID, reason); err != nil {
			return err
		}
		log := entry
		log.ClientID = nil
		log.Action = "credentials.revoked"
		log.EntityType = "instance_credential"
		log.EntityID = key
		log.Before = previous
		log.After = map[string]any{"revoked": true, "reason": reason}
		if err := LogTx(ctx, tx, log); err != nil {
			return err
		}
		out, err = v.listWith(ctx, tx)
		return err
	})
	return out, err
}

func activeCredentialSummary(ctx context.Context, tx pgx.Tx, key string) (map[string]any, error) {
	var fingerprint string
	var version int
	var expiresAt *time.Time
	err := tx.QueryRow(ctx,
		`SELECT fingerprint, key_version, expires_at FROM instance_credentials
		  WHERE key = $1 AND revoked_at IS NULL`, key).Scan(&fingerprint, &version, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"fingerprint": fingerprint, "encryption_version": version, "expires_at": expiresAt}, nil
}

func revokeActiveCredential(ctx context.Context, tx pgx.Tx, key string, actor *uuid.UUID, reason string) error {
	_, err := tx.Exec(ctx,
		`UPDATE instance_credentials
		    SET revoked_at = now(), revoked_by = $2, revoke_reason = $3, encrypted_value = NULL
		  WHERE key = $1 AND revoked_at IS NULL`, key, actor, nullable(reason))
	return err
}

func validateSecret(def CredentialDef, secret string) (string, string) {
	if secret == "" {
		return "required", def.Label + ": informe o segredo"
	}
	if !utf8.ValidString(secret) {
		return "invalid_value", def.Label + ": o segredo deve ser texto válido"
	}
	for _, r := range secret {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "invalid_value", def.Label + ": o segredo não pode conter espaço nem quebra de linha"
		}
	}
	if length := utf8.RuneCountInString(secret); length < def.MinLength {
		return "too_short", fmt.Sprintf("%s: o segredo deve ter pelo menos %d caracteres", def.Label, def.MinLength)
	}
	if len(secret) > 4096 {
		return "too_long", def.Label + ": o segredo deve ter no máximo 4096 bytes"
	}
	return "", ""
}

func (h *Handler) RegisterCredentials(r gin.IRouter) {
	if h.vault == nil {
		return
	}
	credentials := r.Group("/credentials")
	credentials.GET("", identity.RequirePermission("credentials.read"), h.listCredentials)
	credentials.PUT("/:key", identity.RequirePermission("credentials.write"), h.putCredential)
	credentials.DELETE("/:key", identity.RequirePermission("credentials.write"), h.deleteCredential)
}

func (h *Handler) listCredentials(c *gin.Context) {
	if _, _, ok := principalOf(c); !ok {
		return
	}
	items, err := h.vault.List(c.Request.Context())
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items})
}

func (h *Handler) putCredential(c *gin.Context) {
	_, scope, ok := principalOf(c)
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
	if err != nil {
		httpx.BadRequest(c, "Corpo ilegível ou grande demais")
		return
	}
	var req struct {
		Secret    string  `json:"secret"`
		Reason    string  `json:"reason"`
		ExpiresAt *string `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		httpx.BadRequest(c, "Corpo deve ser um JSON com secret e reason")
		return
	}
	var expiresAt *time.Time
	if req.ExpiresAt != nil && strings.TrimSpace(*req.ExpiresAt) != "" {
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.ExpiresAt))
		if err != nil {
			httpx.Unprocessable(c, "expires_at deve estar em RFC 3339",
				httpx.FieldError{Field: "expires_at", Code: "invalid_date"})
			return
		}
		at = at.UTC()
		expiresAt = &at
	}
	items, err := h.vault.Put(c.Request.Context(), scope, c.Param("key"), req.Secret, expiresAt,
		req.Reason, RequestEntry(c))
	h.respondCredentials(c, items, err)
}

func (h *Handler) deleteCredential(c *gin.Context) {
	_, scope, ok := principalOf(c)
	if !ok {
		return
	}
	items, err := h.vault.Revoke(c.Request.Context(), scope, c.Param("key"),
		strings.TrimSpace(c.Query("reason")), RequestEntry(c))
	h.respondCredentials(c, items, err)
}

func (h *Handler) respondCredentials(c *gin.Context, items []Credential, err error) {
	var invalid *CredentialError
	switch {
	case errors.As(err, &invalid):
		httpx.Unprocessable(c, invalid.Detail, invalid.Fields...)
	case errors.Is(err, ErrUnknownCredential):
		httpx.NotFound(c, "Credencial fora do catálogo do cofre")
	case errors.Is(err, ErrNoCredential):
		httpx.Conflict(c, "Não há credencial ativa para revogar")
	case err != nil:
		_ = c.Error(err)
		httpx.Internal(c)
	default:
		c.JSON(http.StatusOK, httpx.Collection{Data: items})
	}
}
