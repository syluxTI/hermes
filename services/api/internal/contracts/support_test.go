package contracts

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

var allPermissions = []string{"contracts.read", "contracts.write", "contracts.validate"}

// env monta o serviço real sobre o PostgreSQL com RLS; a massa de apoio entra pela conexão administrativa.
type env struct {
	t     *testing.T
	app   *db.DB
	admin *pgxpool.Pool
	fx    dbtest.Fixture
	svc   *Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	app := dbtest.App(t)
	admin := dbtest.Admin(t)
	return &env{t: t, app: app, admin: admin, fx: dbtest.NewFixture(t, admin), svc: NewService(app)}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func actorOf(fx dbtest.Fixture) Actor {
	user := fx.UserID
	return Actor{UserID: &user, RequestID: "teste"}
}

func ptr[T any](value T) *T { return &value }

func set[T any](value T) Opt[T] { return Opt[T]{Set: true, Value: value} }

func day(t *testing.T, value string) time.Time {
	t.Helper()
	at, err := time.Parse(time.DateOnly, value)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// contract cria um contrato vigente desde 2025-01-01 para a contraparte informada.
func (e *env) contract(fx dbtest.Fixture, counterparty string, mutate ...func(*ContractInput)) *Contract {
	e.t.Helper()
	in := ContractInput{
		CompanyID: fx.CompanyID, Title: "Credenciamento " + counterparty, CounterpartyName: counterparty,
		CounterpartyKind: "acquirer", EffectiveFrom: "2025-01-01",
	}
	for _, m := range mutate {
		m(&in)
	}
	c, err := e.svc.Create(ctxT(e.t), fx.Scope(), in, actorOf(fx))
	if err != nil {
		e.t.Fatalf("criação de contrato falhou: %v", err)
	}
	return c
}

// rateClause descreve uma cláusula de taxa percentual.
func rateClause(rate, from string, mutate ...func(*ClauseInput)) ClauseInput {
	in := ClauseInput{
		ClauseType: set("fee_rate"), Label: set("MDR"), Unit: set("percent"),
		ValueRate: set(Decimal(rate)), ValidFrom: set(from),
	}
	for _, m := range mutate {
		m(&in)
	}
	return in
}

func (e *env) clause(fx dbtest.Fixture, contractID uuid.UUID, in ClauseInput) *Clause {
	e.t.Helper()
	k, err := e.svc.CreateClause(ctxT(e.t), fx.Scope(), contractID, in, actorOf(fx))
	if err != nil {
		e.t.Fatalf("criação de cláusula falhou: %v", err)
	}
	return k
}

func (e *env) validate(fx dbtest.Fixture, clauseID uuid.UUID) *Clause {
	e.t.Helper()
	k, err := e.svc.ValidateClause(ctxT(e.t), fx.Scope(), clauseID, "validate", "conferido com o contrato", actorOf(fx))
	if err != nil {
		e.t.Fatalf("validação falhou: %v", err)
	}
	return k
}

func (e *env) at(fx dbtest.Fixture, contractID uuid.UUID, date string, mutate ...func(*ClauseQuery)) Resolution {
	e.t.Helper()
	q := ClauseQuery{Counterparty: CounterpartyRef{ContractID: &contractID}, ClauseType: "fee_rate", Date: day(e.t, date)}
	for _, m := range mutate {
		m(&q)
	}
	res, err := e.svc.ClauseAt(ctxT(e.t), fx.Scope(), q)
	if err != nil {
		e.t.Fatalf("ClauseAt falhou: %v", err)
	}
	return res
}

// use registra o uso de uma cláusula por uma entidade de exemplo, como a Fase 7 fará.
func (e *env) use(fx dbtest.Fixture, clauseID uuid.UUID, entityID string, usedFor *time.Time) {
	e.t.Helper()
	err := e.app.InScope(ctxT(e.t), fx.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		return RegisterClauseUseTx(ctx, tx, ClauseUse{
			ClauseID: clauseID, EntityType: "example_finding", EntityID: entityID,
			UsedForDate: usedFor, Note: "valor esperado", RegisteredBy: &fx.UserID,
		})
	})
	if err != nil {
		e.t.Fatalf("registro de uso falhou: %v", err)
	}
}

func (e *env) staleUses(fx dbtest.Fixture, entityID string) []ClauseUsage {
	e.t.Helper()
	var out []ClauseUsage
	err := e.app.InScope(ctxT(e.t), fx.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = StaleUsesTx(ctx, tx, "example_finding", entityID)
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// document insere, pela conexão administrativa, um documento com uma versão e devolve os dois ids.
func (e *env) document(fx dbtest.Fixture) (documentID, versionID uuid.UUID) {
	e.t.Helper()
	ctx := ctxT(e.t)
	sum := strings.Repeat("ab", 32)
	if err := e.admin.QueryRow(ctx,
		`INSERT INTO documents (client_id, company_id, doc_type, title, retention_basis, uploaded_by)
		 VALUES ($1, $2, 'contract', 'Contrato de teste', 'contractual', $3) RETURNING id`,
		fx.ClientID, fx.CompanyID, fx.UserID).Scan(&documentID); err != nil {
		e.t.Fatalf("documento de apoio: %v", err)
	}
	if err := e.admin.QueryRow(ctx,
		`INSERT INTO document_versions (client_id, document_id, version, file_name, file_size, storage_key, checksum_sha256)
		 VALUES ($1, $2, 1, 'contrato.pdf', 10, $3, $4) RETURNING id`,
		fx.ClientID, documentID, "sha256/ab/ab/"+sum, sum).Scan(&versionID); err != nil {
		e.t.Fatalf("versão de apoio: %v", err)
	}
	return documentID, versionID
}

// extraction insere uma extração de percentual no estado pedido.
func (e *env) extraction(fx dbtest.Fixture, documentID, versionID uuid.UUID, status string) uuid.UUID {
	e.t.Helper()
	var reviewer *uuid.UUID
	var reviewedAt *time.Time
	if status != "suggested" {
		reviewer, reviewedAt = &fx.UserID, ptr(time.Now())
	}
	var id uuid.UUID
	err := e.admin.QueryRow(ctxT(e.t),
		`INSERT INTO document_extractions
		   (client_id, document_id, document_version_id, page_number, char_start, char_end, excerpt, matched_text,
		    kind, value_rate, unit, extraction_method, extractor_version, confidence, status, reviewed_by, reviewed_at)
		 VALUES ($1, $2, $3, 3, (random() * 100000)::int, 200000, 'A taxa de desconto será de 2,49% sobre o valor bruto.', '2,49%',
		         'percentage', 2.49, 'percent', 'parser', 'teste-1', 0.9, $4, $5, $6) RETURNING id`,
		fx.ClientID, documentID, versionID, status, reviewer, reviewedAt).Scan(&id)
	if err != nil {
		e.t.Fatalf("extração de apoio: %v", err)
	}
	return id
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.admin.QueryRow(ctxT(e.t), query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// newRouter monta as rotas com um principal injetado no lugar do middleware de autenticação.
func newRouter(service *Service, principal *identity.Principal) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(httpx.RequestIDMiddleware())
	router.Use(func(c *gin.Context) {
		if principal != nil {
			c.Set("principal", principal)
		}
		c.Next()
	})
	NewHandler(service).Register(router.Group("/api/v1"))
	return router
}

func principalFor(fx dbtest.Fixture, permissions ...string) *identity.Principal {
	return &identity.Principal{UserID: fx.UserID, FullName: "Analista HTTP", Status: "active",
		Permissions: permissions, ClientIDs: []uuid.UUID{fx.ClientID}}
}

type response struct {
	status int
	body   map[string]any
	raw    string
}

func call(t *testing.T, router *gin.Engine, method, path string, body any) response {
	t.Helper()
	var reader *bytes.Reader
	switch v := body.(type) {
	case nil:
		reader = bytes.NewReader(nil)
	case string:
		reader = bytes.NewReader([]byte(v))
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, "/api/v1"+path, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	out := response{status: rec.Code, raw: rec.Body.String()}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out.body); err != nil {
			t.Fatalf("%s %s: resposta não é JSON: %s", method, path, out.raw)
		}
	}
	return out
}

// errorFields devolve field → code do corpo RFC 7807.
func (r response) errorFields() map[string]string {
	out := map[string]string{}
	items, _ := r.body["errors"].([]any)
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out[m["field"].(string)], _ = m["code"].(string)
		}
	}
	return out
}

func expectStatus(t *testing.T, r response, want int) {
	t.Helper()
	if r.status != want {
		t.Fatalf("status = %d, esperado %d; corpo: %s", r.status, want, r.raw)
	}
}
