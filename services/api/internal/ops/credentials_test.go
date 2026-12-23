package ops

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

const (
	fakeAnthropicKey  = "sk-ant-api03-chave-de-referencia-0001"
	fakeAnthropicKey2 = "sk-ant-api03-chave-de-referencia-0002"
	fakeMetricsToken  = "token-de-metricas-de-referencia-0001"
)

type credentialSnapshot struct {
	ID             uuid.UUID
	Key            string
	EncryptedValue []byte
	KeyVersion     int
	Fingerprint    string
	ExpiresAt      *time.Time
	CreatedBy      *uuid.UUID
	CreatedAt      time.Time
	RevokedAt      *time.Time
	RevokedBy      *uuid.UUID
	RevokeReason   *string
}

func preserveCredentials(t *testing.T, admin *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	rows, err := admin.Query(ctx,
		`SELECT id, key, encrypted_value, key_version, fingerprint, expires_at, created_by, created_at,
		        revoked_at, revoked_by, revoke_reason FROM instance_credentials`)
	if err != nil {
		t.Fatalf("leitura do cofre falhou: %v", err)
	}
	original, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (credentialSnapshot, error) {
		var s credentialSnapshot
		err := row.Scan(&s.ID, &s.Key, &s.EncryptedValue, &s.KeyVersion, &s.Fingerprint, &s.ExpiresAt,
			&s.CreatedBy, &s.CreatedAt, &s.RevokedAt, &s.RevokedBy, &s.RevokeReason)
		return s, err
	})
	if err != nil {
		t.Fatalf("leitura do cofre falhou: %v", err)
	}
	t.Cleanup(func() {
		adminExec(t, admin, `DELETE FROM instance_credentials`)
		for _, s := range original {
			adminExec(t, admin,
				`INSERT INTO instance_credentials (id, key, encrypted_value, key_version, fingerprint, expires_at,
				                                  created_by, created_at, revoked_at, revoked_by, revoke_reason)
				 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
				s.ID, s.Key, s.EncryptedValue, s.KeyVersion, s.Fingerprint, s.ExpiresAt, s.CreatedBy, s.CreatedAt,
				s.RevokedAt, s.RevokedBy, s.RevokeReason)
		}
	})
}

func credentialByKey(items []Credential, key string) *Credential {
	for i := range items {
		if items[i].Key == key {
			return &items[i]
		}
	}
	return nil
}

func TestVaultRegistraRotacionaERevoga(t *testing.T) {
	e := setup(t)
	preserveCredentials(t, e.admin)
	fx := dbtest.NewFixture(t, e.admin)
	scope := fx.Unrestricted()
	ctx := context.Background()

	before, err := e.vault.List(ctx)
	if err != nil {
		t.Fatalf("listagem inicial falhou: %v", err)
	}
	if len(before) != len(credentialCatalog) {
		t.Fatalf("a listagem deve cobrir o catálogo inteiro: %d de %d", len(before), len(credentialCatalog))
	}
	if item := credentialByKey(before, CredentialAIAPIKey); item.Status != CredentialStatusMissing ||
		item.Configured || item.Fingerprint != nil {
		t.Fatalf("chave ausente mal descrita: %+v", item)
	}

	items, err := e.vault.Put(ctx, scope, CredentialAIAPIKey, fakeAnthropicKey, nil,
		"registro inicial da chave da IA", Entry{ActorUserID: &fx.UserID})
	if err != nil {
		t.Fatalf("registro da credencial falhou: %v", err)
	}
	stored := credentialByKey(items, CredentialAIAPIKey)
	if stored.Status != CredentialStatusConfigured || !stored.Configured || stored.Source != CredentialSourceVault {
		t.Fatalf("credencial registrada mal descrita: %+v", stored)
	}
	if stored.Fingerprint == nil || *stored.Fingerprint != credentialFingerprint(fakeAnthropicKey) {
		t.Fatalf("fingerprint inesperado: %+v", stored.Fingerprint)
	}
	if raw, err := hex.DecodeString(*stored.Fingerprint); err != nil || len(raw) != 6 {
		t.Fatalf("fingerprint deve ser 12 hex: %q", *stored.Fingerprint)
	}
	if stored.EncryptionVer == nil || *stored.EncryptionVer != 1 {
		t.Fatalf("key_version não gravada: %+v", stored.EncryptionVer)
	}
	if stored.ConfiguredByID == nil || *stored.ConfiguredByID != fx.UserID || stored.ConfiguredBy == nil {
		t.Fatalf("autor da credencial não registrado: %+v", stored)
	}
	if stored.Rotations != 0 {
		t.Fatalf("primeira gravação não é rotação: %d", stored.Rotations)
	}

	secret, err := e.vault.Secret(ctx, CredentialAIAPIKey)
	if err != nil || secret != fakeAnthropicKey {
		t.Fatalf("segredo não voltou íntegro do cofre: %q (%v)", secret, err)
	}

	items, err = e.vault.Put(ctx, scope, CredentialAIAPIKey, fakeAnthropicKey2, nil,
		"rotação por suspeita de vazamento", Entry{ActorUserID: &fx.UserID})
	if err != nil {
		t.Fatalf("rotação falhou: %v", err)
	}
	rotated := credentialByKey(items, CredentialAIAPIKey)
	if *rotated.Fingerprint != credentialFingerprint(fakeAnthropicKey2) || rotated.Rotations != 1 {
		t.Fatalf("rotação mal registrada: %+v", rotated)
	}
	if secret, _ := e.vault.Secret(ctx, CredentialAIAPIKey); secret != fakeAnthropicKey2 {
		t.Fatalf("depois da rotação o cofre devolveu o segredo antigo")
	}

	var activeRows, withSecret int
	if err := e.admin.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE revoked_at IS NULL), count(*) FILTER (WHERE encrypted_value IS NOT NULL)
		   FROM instance_credentials WHERE key = $1`, CredentialAIAPIKey).Scan(&activeRows, &withSecret); err != nil {
		t.Fatal(err)
	}
	if activeRows != 1 || withSecret != 1 {
		t.Fatalf("o histórico não pode guardar segredo: ativas=%d com segredo=%d", activeRows, withSecret)
	}

	items, err = e.vault.Revoke(ctx, scope, CredentialAIAPIKey, "encerramento do contrato",
		Entry{ActorUserID: &fx.UserID})
	if err != nil {
		t.Fatalf("revogação falhou: %v", err)
	}
	revoked := credentialByKey(items, CredentialAIAPIKey)
	if revoked.Status != CredentialStatusMissing || revoked.Configured || revoked.Fingerprint != nil {
		t.Fatalf("credencial revogada mal descrita: %+v", revoked)
	}
	if revoked.RevokedAt == nil || revoked.RevokedBy == nil {
		t.Fatalf("revogação sem autor nem instante: %+v", revoked)
	}
	if secret, _ := e.vault.Secret(ctx, CredentialAIAPIKey); secret != "" {
		t.Fatal("credencial revogada continuou valendo")
	}
	if err := e.admin.QueryRow(ctx,
		`SELECT count(*) FROM instance_credentials WHERE key = $1 AND encrypted_value IS NOT NULL`,
		CredentialAIAPIKey).Scan(&withSecret); err != nil {
		t.Fatal(err)
	}
	if withSecret != 0 {
		t.Fatalf("revogação deixou %d segredo(s) no banco", withSecret)
	}

	if _, err := e.vault.Revoke(ctx, scope, CredentialAIAPIKey, "de novo", Entry{ActorUserID: &fx.UserID}); err == nil {
		t.Fatal("revogar sem credencial ativa deveria falhar")
	}
}

func TestVaultPrecedenciaCofreSobreAmbiente(t *testing.T) {
	e := setup(t)
	preserveCredentials(t, e.admin)
	fx := dbtest.NewFixture(t, e.admin)
	scope := fx.Unrestricted()
	ctx := context.Background()

	e.vault.env = func(name string) string {
		if name == "HERMES_ANTHROPIC_API_KEY" {
			return "sk-ant-chave-da-variavel-de-ambiente"
		}
		return ""
	}

	secret, err := e.vault.Secret(ctx, CredentialAIAPIKey)
	if err != nil || secret != "sk-ant-chave-da-variavel-de-ambiente" {
		t.Fatalf("cofre vazio deve cair na variável de ambiente: %q (%v)", secret, err)
	}
	items, err := e.vault.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if item := credentialByKey(items, CredentialAIAPIKey); item.Source != CredentialSourceEnv ||
		!item.Configured || !item.EnvPresent || item.Fingerprint != nil {
		t.Fatalf("origem ambiente mal descrita: %+v", item)
	}

	if _, err := e.vault.Put(ctx, scope, CredentialAIAPIKey, fakeAnthropicKey, nil, "assume o cofre",
		Entry{ActorUserID: &fx.UserID}); err != nil {
		t.Fatalf("registro falhou: %v", err)
	}
	if secret, _ := e.vault.Secret(ctx, CredentialAIAPIKey); secret != fakeAnthropicKey {
		t.Fatal("com valor no cofre, o cofre vence a variável de ambiente")
	}

	expired := time.Now().Add(-time.Hour)
	adminExec(t, e.admin, `UPDATE instance_credentials SET expires_at = $2 WHERE key = $1 AND revoked_at IS NULL`,
		CredentialAIAPIKey, expired)
	if secret, _ := e.vault.Secret(ctx, CredentialAIAPIKey); secret != "sk-ant-chave-da-variavel-de-ambiente" {
		t.Fatal("credencial vencida não pode ser usada: a leitura cai para a variável")
	}
	items, err = e.vault.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if item := credentialByKey(items, CredentialAIAPIKey); item.Status != CredentialStatusExpired ||
		item.Source != CredentialSourceEnv {
		t.Fatalf("credencial vencida mal descrita: %+v", item)
	}

	if _, err := e.vault.Revoke(ctx, scope, CredentialAIAPIKey, "limpeza", Entry{ActorUserID: &fx.UserID}); err != nil {
		t.Fatalf("revogação falhou: %v", err)
	}
	if secret, _ := e.vault.Secret(ctx, CredentialAIAPIKey); secret != "sk-ant-chave-da-variavel-de-ambiente" {
		t.Fatal("revogado o cofre, a variável de ambiente volta a valer")
	}
}

func TestCredencialNaoVazaEmRespostaNemNaTrilha(t *testing.T) {
	e := setup(t)
	preserveCredentials(t, e.admin)
	fx := dbtest.NewFixture(t, e.admin)
	engine := router(e.handler, principalFor(e, t, fx, true, "credentials.read", "credentials.write", "logs.read"))

	status, body := call(t, engine, http.MethodPut, "/credentials/"+CredentialAIAPIKey,
		map[string]any{"secret": fakeAnthropicKey, "reason": "registro inicial pela tela"})
	if status != http.StatusOK {
		t.Fatalf("registro deveria responder 200, veio %d: %s", status, body)
	}
	if strings.Contains(string(body), fakeAnthropicKey) {
		t.Fatalf("a resposta do registro devolveu o segredo: %s", body)
	}

	status, body = call(t, engine, http.MethodGet, "/credentials", nil)
	if status != http.StatusOK {
		t.Fatalf("listagem deveria responder 200, veio %d: %s", status, body)
	}
	if strings.Contains(string(body), fakeAnthropicKey) {
		t.Fatalf("a listagem devolveu o segredo: %s", body)
	}
	listed := decode[struct {
		Data []map[string]json.RawMessage `json:"data"`
	}](t, body)
	for _, item := range listed.Data {
		for _, forbidden := range []string{"secret", "value", "encrypted_value"} {
			if _, present := item[forbidden]; present {
				t.Fatalf("a credencial não pode ter campo %q: %v", forbidden, item)
			}
		}
	}

	var fingerprint string
	if err := e.admin.QueryRow(context.Background(),
		`SELECT fingerprint FROM instance_credentials WHERE key = $1 AND revoked_at IS NULL`,
		CredentialAIAPIKey).Scan(&fingerprint); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), fingerprint) {
		t.Fatalf("o fingerprint deveria aparecer na resposta: %s", body)
	}

	var stored []byte
	if err := e.admin.QueryRow(context.Background(),
		`SELECT encrypted_value FROM instance_credentials WHERE key = $1 AND revoked_at IS NULL`,
		CredentialAIAPIKey).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), fakeAnthropicKey) {
		t.Fatal("o segredo está em claro no banco")
	}

	status, body = call(t, engine, http.MethodGet,
		"/activity-logs?entity_type=instance_credential&entity_id="+CredentialAIAPIKey, nil)
	if status != http.StatusOK {
		t.Fatalf("trilha deveria responder 200, veio %d: %s", status, body)
	}
	logs := decode[struct {
		Data []ActivityLog `json:"data"`
	}](t, body)
	if len(logs.Data) == 0 {
		t.Fatal("o registro da credencial não gerou trilha de auditoria")
	}
	for _, entry := range logs.Data {
		if entry.Action != "credentials.stored" {
			continue
		}
		status, detail := call(t, engine, http.MethodGet, "/activity-logs/"+entry.ID.String(), nil)
		if status != http.StatusOK {
			t.Fatalf("detalhe da trilha deveria responder 200, veio %d: %s", status, detail)
		}
		if strings.Contains(string(detail), fakeAnthropicKey) {
			t.Fatalf("a trilha de auditoria guardou o segredo: %s", detail)
		}
		if !strings.Contains(string(detail), fingerprint) {
			t.Fatalf("a trilha deveria guardar o fingerprint: %s", detail)
		}
	}

	var leaked int
	if err := e.admin.QueryRow(context.Background(),
		`SELECT count(*) FROM activity_logs
		  WHERE before::text LIKE '%' || $1 || '%' OR after::text LIKE '%' || $1 || '%'`,
		fakeAnthropicKey).Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatalf("%d registro(s) de activity_logs contêm o segredo", leaked)
	}
}

func TestCredencialExigePermissaoPropria(t *testing.T) {
	e := setup(t)
	preserveCredentials(t, e.admin)
	fx := dbtest.NewFixture(t, e.admin)

	semNada := router(e.handler, principalFor(e, t, fx, true))
	if status, _ := call(t, semNada, http.MethodGet, "/credentials", nil); status != http.StatusForbidden {
		t.Fatalf("leitura sem credentials.read deveria dar 403, veio %d", status)
	}

	comSettings := router(e.handler, principalFor(e, t, fx, true, "settings.read", "settings.write"))
	if status, _ := call(t, comSettings, http.MethodGet, "/credentials", nil); status != http.StatusForbidden {
		t.Fatalf("settings.read não pode abrir o cofre, veio %d", status)
	}
	status, _ := call(t, comSettings, http.MethodPut, "/credentials/"+CredentialAIAPIKey,
		map[string]any{"secret": fakeAnthropicKey, "reason": "tentativa"})
	if status != http.StatusForbidden {
		t.Fatalf("settings.write não pode gravar credencial, veio %d", status)
	}

	soLeitura := router(e.handler, principalFor(e, t, fx, true, "credentials.read"))
	status, _ = call(t, soLeitura, http.MethodPut, "/credentials/"+CredentialAIAPIKey,
		map[string]any{"secret": fakeAnthropicKey, "reason": "tentativa"})
	if status != http.StatusForbidden {
		t.Fatalf("credentials.read não pode gravar, veio %d", status)
	}
	if status, _ := call(t, soLeitura, http.MethodDelete, "/credentials/"+CredentialAIAPIKey+"?reason=x", nil); status != http.StatusForbidden {
		t.Fatalf("credentials.read não pode revogar, veio %d", status)
	}
	if status, _ := call(t, soLeitura, http.MethodGet, "/credentials", nil); status != http.StatusOK {
		t.Fatalf("credentials.read deveria ler, veio %d", status)
	}
}

func TestCredencialRecusaEntradaInvalida(t *testing.T) {
	e := setup(t)
	preserveCredentials(t, e.admin)
	fx := dbtest.NewFixture(t, e.admin)
	engine := router(e.handler, principalFor(e, t, fx, true, "credentials.read", "credentials.write"))

	cases := []struct {
		nome   string
		chave  string
		corpo  map[string]any
		status int
	}{
		{"sem motivo", CredentialAIAPIKey,
			map[string]any{"secret": fakeAnthropicKey}, http.StatusUnprocessableEntity},
		{"segredo vazio", CredentialAIAPIKey,
			map[string]any{"secret": "", "reason": "x"}, http.StatusUnprocessableEntity},
		{"segredo curto", CredentialAIAPIKey,
			map[string]any{"secret": "sk-ant-curta", "reason": "x"}, http.StatusUnprocessableEntity},
		{"segredo com espaço", CredentialAIAPIKey,
			map[string]any{"secret": "sk-ant-chave com espaco no meio", "reason": "x"}, http.StatusUnprocessableEntity},
		{"validade no passado", CredentialAIAPIKey,
			map[string]any{"secret": fakeAnthropicKey, "reason": "x",
				"expires_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}, http.StatusUnprocessableEntity},
		{"validade ilegível", CredentialAIAPIKey,
			map[string]any{"secret": fakeAnthropicKey, "reason": "x", "expires_at": "ontem"},
			http.StatusUnprocessableEntity},
		{"chave fora do catálogo", "provedor.inventado",
			map[string]any{"secret": fakeAnthropicKey, "reason": "x"}, http.StatusNotFound},
		{"token de métricas curto", CredentialMetricsToken,
			map[string]any{"secret": "token-curto-demais", "reason": "x"}, http.StatusUnprocessableEntity},
	}
	for _, tc := range cases {
		t.Run(tc.nome, func(t *testing.T) {
			status, body := call(t, engine, http.MethodPut, "/credentials/"+tc.chave, tc.corpo)
			if status != tc.status {
				t.Fatalf("esperava %d, veio %d: %s", tc.status, status, body)
			}
		})
	}

	if status, body := call(t, engine, http.MethodDelete, "/credentials/"+CredentialAIAPIKey+"?reason=sem+credencial", nil); status != http.StatusConflict {
		t.Fatalf("revogar sem credencial ativa deveria dar 409, veio %d: %s", status, body)
	}
	if status, body := call(t, engine, http.MethodDelete, "/credentials/"+CredentialAIAPIKey, nil); status != http.StatusUnprocessableEntity {
		t.Fatalf("revogar sem motivo deveria dar 422, veio %d: %s", status, body)
	}

	if status, body := call(t, engine, http.MethodPut, "/credentials/"+CredentialMetricsToken,
		map[string]any{"secret": fakeMetricsToken, "reason": "registro do token de métricas"}); status != http.StatusOK {
		t.Fatalf("token válido deveria ser aceito, veio %d: %s", status, body)
	}
}

func TestCredencialCatalogoCobreDependenciasExternas(t *testing.T) {
	esperadas := map[string]string{
		CredentialAIAPIKey:     "HERMES_ANTHROPIC_API_KEY",
		CredentialMailAPIKey:   "HERMES_RESEND_API_KEY",
		CredentialMetricsToken: "HERMES_METRICS_TOKEN",
	}
	if len(CredentialCatalog()) != len(esperadas) {
		t.Fatalf("o catálogo mudou de tamanho: %d", len(CredentialCatalog()))
	}
	for _, def := range CredentialCatalog() {
		env, known := esperadas[def.Key]
		if !known {
			t.Fatalf("credencial fora do esperado: %s", def.Key)
		}
		if def.EnvVar != env {
			t.Errorf("%s: variável de reserva %q, esperava %q", def.Key, def.EnvVar, env)
		}
		if def.Label == "" || def.Description == "" || def.MinLength <= 0 {
			t.Errorf("%s: catálogo incompleto: %+v", def.Key, def)
		}
	}
}
