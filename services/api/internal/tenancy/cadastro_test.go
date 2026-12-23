package tenancy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

var allPermissions = []string{"clients.read", "clients.write", "clients.delete", "companies.read", "companies.write"}

// router monta as rotas reais com um principal injetado no lugar do middleware de autenticação.
func router(repo *Repository, principal *identity.Principal) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(httpx.RequestIDMiddleware(), func(c *gin.Context) {
		c.Set("principal", principal)
		c.Next()
	})
	NewHandler(repo).Register(engine.Group("/api/v1"))
	return engine
}

func unrestricted(f dbtest.Fixture) *identity.Principal {
	return &identity.Principal{UserID: f.UserID, Status: "active", Permissions: allPermissions, Unscoped: true}
}

func restricted(f dbtest.Fixture, permissions ...string) *identity.Principal {
	if permissions == nil {
		permissions = allPermissions
	}
	return &identity.Principal{UserID: f.UserID, Status: "active", Permissions: permissions,
		ClientIDs: []uuid.UUID{f.ClientID}}
}

func call(t *testing.T, engine *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	switch value := body.(type) {
	case nil:
		reader = bytes.NewReader(nil)
	case string:
		reader = bytes.NewReader([]byte(value))
	default:
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("corpo não serializável: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	request := httptest.NewRequest(method, "/api/v1"+path, reader)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func expectStatus(t *testing.T, recorder *httptest.ResponseRecorder, want int) {
	t.Helper()
	if recorder.Code != want {
		t.Fatalf("status %d, esperado %d; corpo: %s", recorder.Code, want, recorder.Body.String())
	}
}

func decode[T any](t *testing.T, recorder *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(recorder.Body.Bytes(), &out); err != nil {
		t.Fatalf("resposta não é JSON válido: %v; corpo: %s", err, recorder.Body.String())
	}
	return out
}

func hasField(problem httpx.Problem, field string) bool {
	for _, item := range problem.Errors {
		if item.Field == field {
			return true
		}
	}
	return false
}

type logRow struct {
	Action    string
	Before    *string
	After     *string
	RequestID *string
	ActorID   *uuid.UUID
}

func logsFor(t *testing.T, admin *pgxpool.Pool, entityType string, entityID uuid.UUID) []logRow {
	t.Helper()
	rows, err := admin.Query(context.Background(),
		`SELECT action, before::text, after::text, request_id, actor_user_id FROM activity_logs
		  WHERE entity_type = $1 AND entity_id = $2 ORDER BY occurred_at, id`, entityType, entityID.String())
	if err != nil {
		t.Fatalf("leitura da trilha falhou: %v", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (logRow, error) {
		var l logRow
		err := row.Scan(&l.Action, &l.Before, &l.After, &l.RequestID, &l.ActorID)
		return l, err
	})
	if err != nil {
		t.Fatalf("leitura da trilha falhou: %v", err)
	}
	return out
}

func findLog(t *testing.T, logs []logRow, action string) logRow {
	t.Helper()
	for _, item := range logs {
		if item.Action == action {
			return item
		}
	}
	t.Fatalf("trilha sem a ação %s: %+v", action, logs)
	return logRow{}
}

func maskedCNPJ(id string) string {
	return fmt.Sprintf("%s.%s.%s/%s-%s", id[:2], id[2:5], id[5:8], id[8:12], id[12:])
}

func TestClientLifecycleOverHTTP(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	repo := NewRepository(database)
	api := router(repo, unrestricted(fixture))

	taxID := randomCNPJ(t, true)
	created := call(t, api, http.MethodPost, "/clients", map[string]any{
		"legal_name": "  Cadastro Ciclo Completo LTDA ",
		"trade_name": "Ciclo",
		"tax_id":     strings.ToLower(maskedCNPJ(taxID)),
		"contacts": []map[string]any{
			{"name": "Maria Souza", "role": "Financeiro", "email": "Maria@Exemplo.com.br", "phone": "+55 (11) 91234-5678"},
			{"name": "João Lima"},
		},
		"notes": "Observação inicial",
	})
	expectStatus(t, created, http.StatusCreated)
	client := decode[Client](t, created)
	t.Cleanup(func() { dbtest.Purge(t, admin, client.ID) })

	if client.TaxID != taxID {
		t.Fatalf("tax_id não foi normalizado: %q, esperado %q", client.TaxID, taxID)
	}
	if client.LegalName != "Cadastro Ciclo Completo LTDA" || client.Status != "onboarding" || client.OnboardedAt != nil {
		t.Fatalf("cliente criado com dados inesperados: %+v", client)
	}
	if len(client.Contacts) != 2 || *client.Contacts[0].Email != "maria@exemplo.com.br" || client.Contacts[1].Email != nil {
		t.Fatalf("contatos inesperados: %+v", client.Contacts)
	}

	duplicate := call(t, api, http.MethodPost, "/clients", map[string]any{"legal_name": "Outro", "tax_id": taxID})
	expectStatus(t, duplicate, http.StatusConflict)

	wrong := []byte(taxID)
	wrong[13] = '0' + (wrong[13]-'0'+1)%10
	bad := call(t, api, http.MethodPost, "/clients", map[string]any{
		"legal_name": "", "tax_id": string(wrong),
		"contacts": []map[string]any{{"name": "", "email": "sem-arroba", "phone": "abc"}},
	})
	expectStatus(t, bad, http.StatusUnprocessableEntity)
	problem := decode[httpx.Problem](t, bad)
	for _, field := range []string{"legal_name", "tax_id", "contacts[0].name", "contacts[0].email", "contacts[0].phone"} {
		if !hasField(problem, field) {
			t.Errorf("erro de validação sem o campo %s: %+v", field, problem.Errors)
		}
	}

	expectStatus(t, call(t, api, http.MethodPost, "/clients", "{invalido"), http.StatusBadRequest)

	path := "/clients/" + client.ID.String()
	patched := call(t, api, http.MethodPatch, path, map[string]any{
		"status":     "active",
		"trade_name": nil,
		"contacts":   []map[string]any{{"name": "Ana Prado", "role": "Sócia"}},
		"notes":      "Observação revisada",
	})
	expectStatus(t, patched, http.StatusOK)
	updated := decode[Client](t, patched)
	if updated.Status != "active" || updated.OnboardedAt == nil || updated.TradeName != nil ||
		len(updated.Contacts) != 1 || updated.Contacts[0].Name != "Ana Prado" || *updated.Notes != "Observação revisada" {
		t.Fatalf("PATCH não aplicou as mudanças: %+v", updated)
	}

	immutable := call(t, api, http.MethodPatch, path, map[string]any{"tax_id": randomCNPJ(t, false)})
	expectStatus(t, immutable, http.StatusUnprocessableEntity)
	expectStatus(t, call(t, api, http.MethodPatch, path, map[string]any{"status": "inexistente"}), http.StatusUnprocessableEntity)

	logs := logsFor(t, admin, "client", client.ID)
	createdLog := findLog(t, logs, "clients.created")
	if createdLog.After == nil || createdLog.RequestID == nil || *createdLog.RequestID == "" ||
		createdLog.ActorID == nil || *createdLog.ActorID != fixture.UserID {
		t.Fatalf("trilha de criação incompleta: %+v", createdLog)
	}
	if createdLog.RequestID == nil || *createdLog.RequestID != created.Header().Get("X-Request-Id") {
		t.Fatalf("request_id da trilha difere do da resposta")
	}
	updatedLog := findLog(t, logs, "clients.updated")
	if updatedLog.Before == nil || updatedLog.After == nil ||
		!strings.Contains(*updatedLog.Before, `"onboarding"`) || !strings.Contains(*updatedLog.After, `"active"`) {
		t.Fatalf("trilha de alteração sem before/after: %+v", updatedLog)
	}
	if len(logs) != 2 {
		t.Fatalf("esperados 2 registros de trilha (PATCH recusado não grava), há %d", len(logs))
	}

	overview := call(t, api, http.MethodGet, path+"/overview", nil)
	expectStatus(t, overview, http.StatusOK)
	summary := decode[Overview](t, overview)
	if summary.Companies.Total != 0 || summary.FinancialAccounts.Total != 0 || summary.Ingestions.Total != 0 ||
		summary.Transactions.Count != 0 || summary.Movements.Count != 0 ||
		summary.Movements.FirstOccurredAt != nil || summary.Movements.LastOccurredAt != nil {
		t.Fatalf("cliente sem dados deveria ter contagens zeradas: %s", overview.Body.String())
	}
	body := overview.Body.String()
	if strings.Count(body, `"totals":[]`) != 2 || !strings.Contains(body, `"by_kind":[]`) || !strings.Contains(body, `"by_status":[]`) {
		t.Fatalf("totais sem dados devem ser listas vazias: %s", body)
	}
	if strings.Contains(body, `"0.00`) || strings.Contains(body, `"amount"`) {
		t.Fatalf("visão sem dados não pode trazer valor monetário: %s", body)
	}

	expectStatus(t, call(t, api, http.MethodDelete, path, nil), http.StatusNoContent)
	expectStatus(t, call(t, api, http.MethodGet, path, nil), http.StatusNotFound)
	expectStatus(t, call(t, api, http.MethodDelete, path, nil), http.StatusNotFound)
	findLog(t, logsFor(t, admin, "client", client.ID), "clients.deleted")

	var deleted bool
	if err := admin.QueryRow(context.Background(),
		`SELECT deleted_at IS NOT NULL FROM clients WHERE id = $1`, client.ID).Scan(&deleted); err != nil || !deleted {
		t.Fatalf("exclusão deveria ser lógica, com a linha preservada (deleted=%v, err=%v)", deleted, err)
	}

	// O índice único é parcial: o CNPJ de um cliente excluído pode ser cadastrado de novo.
	again := call(t, api, http.MethodPost, "/clients", map[string]any{"legal_name": "Recadastro", "tax_id": taxID})
	expectStatus(t, again, http.StatusCreated)
	recreated := decode[Client](t, again)
	t.Cleanup(func() { dbtest.Purge(t, admin, recreated.ID) })
}

func TestClientDeleteIsBlockedByCompaniesAndAccounts(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	api := router(NewRepository(database), unrestricted(fixture))

	response := call(t, api, http.MethodDelete, "/clients/"+fixture.ClientID.String(), nil)
	expectStatus(t, response, http.StatusConflict)
	detail := decode[httpx.Problem](t, response).Detail
	if !strings.Contains(detail, "empresa") || !strings.Contains(detail, "conta") {
		t.Fatalf("detalhe do bloqueio não explica o motivo: %q", detail)
	}
	expectStatus(t, call(t, api, http.MethodGet, "/clients/"+fixture.ClientID.String(), nil), http.StatusOK)
}

func TestRestrictedScopeCannotSeeOrChangeOtherClient(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	own := dbtest.NewFixture(t, admin)
	other := dbtest.NewFixture(t, admin)
	repo := NewRepository(database)
	api := router(repo, restricted(own))

	notFound := []struct{ method, path string }{
		{http.MethodGet, "/clients/" + other.ClientID.String()},
		{http.MethodPatch, "/clients/" + other.ClientID.String()},
		{http.MethodDelete, "/clients/" + other.ClientID.String()},
		{http.MethodGet, "/clients/" + other.ClientID.String() + "/overview"},
		{http.MethodGet, "/clients/" + other.ClientID.String() + "/companies"},
		{http.MethodGet, "/companies/" + other.CompanyID.String()},
		{http.MethodPatch, "/companies/" + other.CompanyID.String()},
		{http.MethodDelete, "/companies/" + other.CompanyID.String()},
	}
	for _, item := range notFound {
		var body any
		if item.method == http.MethodPatch {
			body = map[string]any{"legal_name": "Invasão"}
		}
		response := call(t, api, item.method, item.path, body)
		if response.Code != http.StatusNotFound {
			t.Errorf("%s %s devolveu %d, esperado 404; corpo: %s", item.method, item.path, response.Code, response.Body.String())
		}
	}
	intruder := call(t, api, http.MethodPost, "/clients/"+other.ClientID.String()+"/companies",
		map[string]any{"legal_name": "Invasora", "tax_id": randomCNPJ(t, false)})
	expectStatus(t, intruder, http.StatusNotFound)

	var name string
	var deleted bool
	var companies int
	if err := admin.QueryRow(context.Background(),
		`SELECT c.legal_name, c.deleted_at IS NOT NULL, (SELECT count(*) FROM companies WHERE client_id = $2)
		   FROM companies c WHERE c.id = $1`, other.CompanyID, other.ClientID).Scan(&name, &deleted, &companies); err != nil {
		t.Fatalf("leitura administrativa falhou: %v", err)
	}
	if name == "Invasão" || deleted || companies != 1 {
		t.Fatalf("empresa de outro cliente foi alterada: nome=%q excluída=%v empresas=%d", name, deleted, companies)
	}

	listed := decode[struct{ Data []Company }](t, call(t, api, http.MethodGet, "/companies?limit=200", nil))
	if len(listed.Data) != 1 || listed.Data[0].ID != own.CompanyID {
		t.Fatalf("lista de empresas do escopo restrito deveria ter só a própria: %+v", listed.Data)
	}
	filtered := call(t, api, http.MethodGet, "/companies?client_id="+other.ClientID.String(), nil)
	expectStatus(t, filtered, http.StatusOK)
	if !strings.Contains(filtered.Body.String(), `"data":[]`) {
		t.Fatalf("filtro por cliente fora do escopo deve devolver data vazio, nunca null: %s", filtered.Body.String())
	}
	clients := decode[struct{ Data []Client }](t, call(t, api, http.MethodGet, "/clients", nil))
	if len(clients.Data) != 1 || clients.Data[0].ID != own.ClientID {
		t.Fatalf("lista de clientes do escopo restrito deveria ter só o próprio: %+v", clients.Data)
	}

	// Carteira restrita enxerga o próprio cliente, mas a política de RLS só admite escrita em clients sem restrição.
	expectStatus(t, call(t, api, http.MethodPatch, "/clients/"+own.ClientID.String(),
		map[string]any{"notes": "tentativa"}), http.StatusForbidden)
	expectStatus(t, call(t, api, http.MethodPost, "/clients",
		map[string]any{"legal_name": "Sem escopo", "tax_id": randomCNPJ(t, false)}), http.StatusForbidden)

	// Na própria carteira, a escrita de empresa funciona.
	expectStatus(t, call(t, api, http.MethodPatch, "/companies/"+own.CompanyID.String(),
		map[string]any{"trade_name": "Fantasia"}), http.StatusOK)

	readOnly := router(repo, restricted(own, "clients.read", "companies.read"))
	expectStatus(t, call(t, readOnly, http.MethodPatch, "/companies/"+own.CompanyID.String(),
		map[string]any{"trade_name": "X"}), http.StatusForbidden)
	expectStatus(t, call(t, readOnly, http.MethodDelete, "/clients/"+own.ClientID.String(), nil), http.StatusForbidden)

	empty := router(repo, &identity.Principal{UserID: own.UserID, Status: "active", Permissions: allPermissions})
	for _, path := range []string{"/clients", "/companies"} {
		response := call(t, empty, http.MethodGet, path, nil)
		expectStatus(t, response, http.StatusOK)
		if !strings.Contains(response.Body.String(), `"data":[]`) {
			t.Fatalf("%s sem carteira deve devolver data vazio, nunca null: %s", path, response.Body.String())
		}
	}
}

func TestCompanyLifecycleOverHTTP(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	api := router(NewRepository(database), restricted(fixture))
	base := "/clients/" + fixture.ClientID.String() + "/companies"

	taxID := randomCNPJ(t, true)
	created := call(t, api, http.MethodPost, base, map[string]any{
		"legal_name":         "Empresa Ciclo LTDA",
		"tax_id":             maskedCNPJ(taxID),
		"main_activity_cnae": "6201-5/01",
		"address": map[string]any{"street": "Av. Paulista", "number": "1000", "city": "São Paulo",
			"state": "sp", "postal_code": "01310-100"},
	})
	expectStatus(t, created, http.StatusCreated)
	company := decode[Company](t, created)
	if company.TaxID != taxID || company.TaxRegime != "undefined" || company.Status != "active" ||
		company.ClientID != fixture.ClientID || *company.MainActivityCNAE != "6201501" ||
		*company.Address.State != "SP" || *company.Address.PostalCode != "01310100" || company.Address.District != nil {
		t.Fatalf("empresa criada com dados inesperados: %s", created.Body.String())
	}

	expectStatus(t, call(t, api, http.MethodPost, base,
		map[string]any{"legal_name": "Duplicada", "tax_id": taxID}), http.StatusConflict)

	bad := call(t, api, http.MethodPost, base, map[string]any{
		"legal_name": "Inválida", "tax_id": "11.111.111/1111-11", "tax_regime": "mei", "main_activity_cnae": "123",
		"address": map[string]any{"state": "XX", "postal_code": "123"},
	})
	expectStatus(t, bad, http.StatusUnprocessableEntity)
	problem := decode[httpx.Problem](t, bad)
	for _, field := range []string{"tax_id", "tax_regime", "main_activity_cnae", "address.state", "address.postal_code"} {
		if !hasField(problem, field) {
			t.Errorf("erro de validação sem o campo %s: %+v", field, problem.Errors)
		}
	}

	path := "/companies/" + company.ID.String()
	noReason := call(t, api, http.MethodPatch, path, map[string]any{"tax_regime": "lucro_presumido"})
	expectStatus(t, noReason, http.StatusUnprocessableEntity)
	if !hasField(decode[httpx.Problem](t, noReason), "reason") {
		t.Fatalf("mudança de regime sem justificativa deve apontar o campo reason: %s", noReason.Body.String())
	}
	unchanged := decode[Company](t, call(t, api, http.MethodGet, path, nil))
	if unchanged.TaxRegime != "undefined" {
		t.Fatalf("regime mudou sem justificativa: %s", unchanged.TaxRegime)
	}

	withReason := call(t, api, http.MethodPatch, path, map[string]any{
		"tax_regime": "lucro_presumido", "reason": "Opção registrada no contrato social apresentado", "address": nil,
	})
	expectStatus(t, withReason, http.StatusOK)
	changed := decode[Company](t, withReason)
	if changed.TaxRegime != "lucro_presumido" || changed.Address.Street != nil {
		t.Fatalf("PATCH não aplicou regime e endereço: %s", withReason.Body.String())
	}

	logs := logsFor(t, admin, "company", company.ID)
	regime := findLog(t, logs, "companies.tax_regime_changed")
	if regime.Before == nil || regime.After == nil || !strings.Contains(*regime.Before, `"undefined"`) ||
		!strings.Contains(*regime.After, `"lucro_presumido"`) || !strings.Contains(*regime.After, "contrato social") ||
		regime.RequestID == nil {
		t.Fatalf("trilha da mudança de regime incompleta: %+v", regime)
	}
	findLog(t, logs, "companies.created")
	findLog(t, logs, "companies.updated")

	// Mesmo regime de novo não exige justificativa nem grava trilha.
	expectStatus(t, call(t, api, http.MethodPatch, path, map[string]any{"tax_regime": "lucro_presumido"}), http.StatusOK)
	if after := logsFor(t, admin, "company", company.ID); len(after) != len(logs) {
		t.Fatalf("PATCH sem mudança gravou trilha: %d -> %d", len(logs), len(after))
	}

	listed := decode[struct{ Data []Company }](t, call(t, api, http.MethodGet, base+"?q="+taxID[:8], nil))
	if len(listed.Data) != 1 || listed.Data[0].ID != company.ID {
		t.Fatalf("busca por CNPJ deveria achar só a empresa criada: %+v", listed.Data)
	}

	expectStatus(t, call(t, api, http.MethodDelete, path, nil), http.StatusNoContent)
	expectStatus(t, call(t, api, http.MethodGet, path, nil), http.StatusNotFound)
	var deleted bool
	if err := admin.QueryRow(context.Background(),
		`SELECT deleted_at IS NOT NULL FROM companies WHERE id = $1`, company.ID).Scan(&deleted); err != nil || !deleted {
		t.Fatalf("exclusão de empresa deveria ser lógica (deleted=%v, err=%v)", deleted, err)
	}

	// A empresa da fixture tem conta ativa: exclusão recusada com o motivo.
	blocked := call(t, api, http.MethodDelete, "/companies/"+fixture.CompanyID.String(), nil)
	expectStatus(t, blocked, http.StatusConflict)
	if detail := decode[httpx.Problem](t, blocked).Detail; !strings.Contains(detail, "conta") {
		t.Fatalf("detalhe do bloqueio não explica o motivo: %q", detail)
	}
}

func TestCompanyDeleteIsBlockedByFinancialData(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	api := router(NewRepository(database), restricted(fixture))
	ctx := context.Background()

	// Sem conta ativa, o que segura a empresa é o dado financeiro.
	if _, err := admin.Exec(ctx, `UPDATE financial_accounts SET deleted_at = now() WHERE id = $1`, fixture.AccountID); err != nil {
		t.Fatalf("preparação falhou: %v", err)
	}
	if _, err := admin.Exec(ctx,
		`INSERT INTO ingestions (client_id, company_id, target, file_name, file_size, storage_key, checksum_sha256)
		 VALUES ($1, $2, 'transactions', 'vendas.csv', 10, 'teste/cadastro', $3)`,
		fixture.ClientID, fixture.CompanyID, strings.Repeat("a", 64)); err != nil {
		t.Fatalf("preparação falhou: %v", err)
	}
	blocked := call(t, api, http.MethodDelete, "/companies/"+fixture.CompanyID.String(), nil)
	expectStatus(t, blocked, http.StatusConflict)
	if detail := decode[httpx.Problem](t, blocked).Detail; !strings.Contains(detail, "importações") {
		t.Fatalf("detalhe do bloqueio não cita o dado financeiro: %q", detail)
	}
}

func TestOverviewNeverAddsCurrencies(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	api := router(NewRepository(database), restricted(fixture))
	ctx := context.Background()

	movements := []struct{ direction, amount, currency, when string }{
		{"inflow", "100.100000", "BRL", "2026-01-10T12:00:00Z"},
		{"inflow", "0.200000", "BRL", "2026-03-05T12:00:00Z"},
		{"outflow", "40.000001", "BRL", "2026-02-01T12:00:00Z"},
		{"inflow", "7.500000", "USD", "2026-02-15T12:00:00Z"},
	}
	// As chaves para raw_records ficam soltas de propósito: o que se mede aqui é a agregação.
	err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		for i, m := range movements {
			if _, err := tx.Exec(ctx,
				`INSERT INTO financial_movements (client_id, company_id, financial_account_id, source_kind, source_system,
				     source_record_id, direction, amount, currency, occurred_at, raw_record_id, idempotency_key)
				 VALUES ($1, $2, $3, 'file', 'teste', $4, $5, $6::numeric, $7, $8::timestamptz, gen_random_uuid(), $4)`,
				fixture.ClientID, fixture.CompanyID, fixture.AccountID, fmt.Sprintf("mov-%d", i),
				m.direction, m.amount, m.currency, m.when); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("preparação de movimentações falhou: %v", err)
	}

	response := call(t, api, http.MethodGet, "/clients/"+fixture.ClientID.String()+"/overview", nil)
	expectStatus(t, response, http.StatusOK)
	overview := decode[Overview](t, response)

	if overview.Companies.Total != 1 || overview.FinancialAccounts.Total != 1 ||
		len(overview.FinancialAccounts.ByKind) != 1 || overview.FinancialAccounts.ByKind[0] != (KeyCount{Key: "bank_account", Count: 1}) {
		t.Fatalf("contagens de cadastro inesperadas: %s", response.Body.String())
	}
	if overview.Movements.Count != 4 || overview.Transactions.Count != 0 || len(overview.Transactions.Totals) != 0 {
		t.Fatalf("contagens financeiras inesperadas: %s", response.Body.String())
	}
	if overview.Movements.FirstOccurredAt == nil || overview.Movements.FirstOccurredAt.UTC().Format("2006-01-02") != "2026-01-10" ||
		overview.Movements.LastOccurredAt.UTC().Format("2006-01-02") != "2026-03-05" {
		t.Fatalf("primeira/última movimentação inesperadas: %s", response.Body.String())
	}
	want := []MovementTotal{
		{Currency: "BRL", Direction: "inflow", Count: 2, Amount: "100.300000"},
		{Currency: "BRL", Direction: "outflow", Count: 1, Amount: "40.000001"},
		{Currency: "USD", Direction: "inflow", Count: 1, Amount: "7.500000"},
	}
	if len(overview.Movements.Totals) != len(want) {
		t.Fatalf("totais inesperados: %+v", overview.Movements.Totals)
	}
	for i, total := range overview.Movements.Totals {
		if total != want[i] {
			t.Errorf("total %d = %+v, esperado %+v", i, total, want[i])
		}
	}
}

func TestCompanyCursorPaginationIsStableUnderInsertion(t *testing.T) {
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	fixture := dbtest.NewFixture(t, admin)
	repo := NewRepository(database)
	api := router(repo, restricted(fixture))
	ctx := context.Background()

	original := map[uuid.UUID]bool{fixture.CompanyID: true}
	for i := 1; i <= 6; i++ {
		// Nomes repetidos de propósito: o desempate pelo id é o que mantém a ordem total.
		company, err := repo.CreateCompany(ctx, fixture.Scope(), fixture.ClientID, CompanyInput{
			LegalName: fmt.Sprintf("Paginação %02d", (i+1)/2), TaxID: randomCNPJ(t, false),
			TaxRegime: "undefined", Status: "active"}, Actor{UserID: &fixture.UserID})
		if err != nil {
			t.Fatalf("criação de empresa falhou: %v", err)
		}
		original[company.ID] = true
	}

	type page struct {
		Data []Company  `json:"data"`
		Page httpx.Page `json:"page"`
	}
	seen := map[uuid.UUID]int{}
	cursor := ""
	for round := 0; round < 20; round++ {
		response := call(t, api, http.MethodGet,
			"/clients/"+fixture.ClientID.String()+"/companies?limit=2&cursor="+cursor, nil)
		expectStatus(t, response, http.StatusOK)
		current := decode[page](t, response)
		if len(current.Data) > 2 {
			t.Fatalf("página excedeu o limite: %d itens", len(current.Data))
		}
		for _, company := range current.Data {
			seen[company.ID]++
		}
		if round == 0 {
			// Entre a primeira e a segunda página entra uma empresa que ordena antes de tudo já lido.
			if _, err := repo.CreateCompany(ctx, fixture.Scope(), fixture.ClientID, CompanyInput{
				LegalName: "AAA Inserida no meio", TaxID: randomCNPJ(t, false),
				TaxRegime: "undefined", Status: "active"}, Actor{UserID: &fixture.UserID}); err != nil {
				t.Fatalf("inserção intermediária falhou: %v", err)
			}
		}
		if current.Page.HasMore != (current.Page.NextCursor != "") {
			t.Fatalf("has_more e next_cursor divergem: %+v", current.Page)
		}
		if !current.Page.HasMore {
			break
		}
		cursor = current.Page.NextCursor
	}
	for id := range original {
		if seen[id] != 1 {
			t.Errorf("empresa %s apareceu %d vezes na paginação (esperado 1)", id, seen[id])
		}
	}
	for id, times := range seen {
		if times != 1 {
			t.Errorf("item %s repetido %d vezes", id, times)
		}
	}

	expectStatus(t, call(t, api, http.MethodGet, "/companies?cursor=nao-e-cursor", nil), http.StatusBadRequest)
	expectStatus(t, call(t, api, http.MethodGet, "/companies?limit=0", nil), http.StatusUnprocessableEntity)
	big := decode[page](t, call(t, api, http.MethodGet, "/companies?limit=5000", nil))
	if len(big.Data) != 8 || big.Page.HasMore {
		t.Fatalf("limite acima do máximo deve ser reduzido e devolver as 8 empresas: %d", len(big.Data))
	}
}
