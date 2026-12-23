package ops

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

type env struct {
	database *db.DB
	admin    *pgxpool.Pool
	repo     *Repository
	settings *Settings
	vault    *Vault
	handler  *Handler
}

func setup(t *testing.T) env {
	t.Helper()
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	repo := NewRepository(database)
	settings := NewSettings(database)
	vault := newTestVault(t, database)
	handler := NewHandler(repo, settings)
	handler.SetVault(vault)
	return env{database: database, admin: admin, repo: repo, settings: settings, vault: vault, handler: handler}
}

func newTestVault(t *testing.T, database *db.DB) *Vault {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("aleatoriedade indisponível: %v", err)
	}
	cipher, err := crypto.NewCipher(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatalf("cifra de teste inválida: %v", err)
	}
	return &Vault{database: database, cipher: cipher, env: func(string) string { return "" }, now: time.Now}
}

func userName(t *testing.T, admin *pgxpool.Pool, id uuid.UUID) string {
	t.Helper()
	var name string
	if err := admin.QueryRow(context.Background(), `SELECT full_name FROM users WHERE id = $1`, id).Scan(&name); err != nil {
		t.Fatalf("leitura do usuário de teste falhou: %v", err)
	}
	return name
}

// principalFor monta o principal que o middleware de autenticação entregaria para o usuário da fixture.
func principalFor(e env, t *testing.T, f dbtest.Fixture, unrestricted bool, permissions ...string) *identity.Principal {
	t.Helper()
	p := &identity.Principal{
		UserID:      f.UserID,
		FullName:    userName(t, e.admin, f.UserID),
		Status:      "active",
		Permissions: permissions,
		Unscoped:    unrestricted,
	}
	if !unrestricted {
		p.ClientIDs = []uuid.UUID{f.ClientID}
	}
	return p
}

func router(h *Handler, principal *identity.Principal) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(httpx.RequestIDMiddleware())
	private := engine.Group("/api/v1")
	private.Use(func(c *gin.Context) {
		// Mesma chave usada por identity.Authenticate.
		c.Set("principal", principal)
		c.Next()
	})
	h.Register(private)
	return engine
}

func call(t *testing.T, engine *gin.Engine, method, path string, body any) (int, []byte) {
	t.Helper()
	var reader *bytes.Reader
	switch v := body.(type) {
	case nil:
		reader = bytes.NewReader(nil)
	case string:
		reader = bytes.NewReader([]byte(v))
	default:
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("corpo não serializável: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, "/api/v1"+path, reader)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "hermes-teste")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.Bytes()
}

func decode[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("resposta não é o JSON esperado: %v\n%s", err, raw)
	}
	return out
}

func adminExec(t *testing.T, admin *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := admin.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("comando administrativo falhou: %v\n%s", err, sql)
	}
}

// logTx grava um registro de trilha pelo papel de aplicação, no escopo informado.
func logTx(e env, scope db.Scope, entry Entry) error {
	return e.database.InScope(context.Background(), scope, func(ctx context.Context, tx pgx.Tx) error {
		return LogTx(ctx, tx, entry)
	})
}

func uniqueName(prefix string) string {
	return prefix + "-" + uuid.NewString()[:12]
}
