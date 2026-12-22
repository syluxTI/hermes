package ledger

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

var allPermissions = []string{"transactions.read", "transactions.write", "accounts.read"}

// newRouter monta as rotas com um principal injetado no lugar do middleware de autenticação.
func newRouter(repo *Repository, principal *identity.Principal) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(httpx.RequestIDMiddleware())
	router.Use(func(c *gin.Context) {
		if principal != nil {
			c.Set("principal", principal)
		}
		c.Next()
	})
	NewHandler(repo).Register(router.Group("/api/v1"))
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

func call(t *testing.T, router *gin.Engine, method, path string, body any, headers map[string]string) response {
	t.Helper()
	var reader *bytes.Reader
	switch v := body.(type) {
	case nil:
		reader = bytes.NewReader(nil)
	case string:
		reader = bytes.NewReader([]byte(v))
	case []byte:
		reader = bytes.NewReader(v)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, "/api/v1"+path, reader)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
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

func errorCodes(r response) map[string]string {
	out := map[string]string{}
	items, _ := r.body["errors"].([]any)
	for _, item := range items {
		entry, _ := item.(map[string]any)
		field, _ := entry["field"].(string)
		code, _ := entry["code"].(string)
		out[field] = code
	}
	return out
}

func TestHTTPTransactionsReadContract(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	router := newRouter(e.repo, principalFor(e.fx, allPermissions...))
	foreign := e.seedTx(other, txSeed{})

	empty := call(t, router, "GET", "/transactions", nil, nil)
	if empty.status != 200 || !strings.Contains(empty.raw, `"data":[]`) {
		t.Fatalf("listagem vazia deve trazer data [] e não null: %d %s", empty.status, empty.raw)
	}
	emptySummary := call(t, router, "GET", "/transactions/summary", nil, nil)
	if emptySummary.status != 200 || emptySummary.body["count"] != float64(0) || !strings.Contains(emptySummary.raw, `"totals":[]`) {
		t.Fatalf("resumo vazio: %s", emptySummary.raw)
	}

	ing := e.seedIngestion(e.fx, "http.csv")
	var ids []uuid.UUID
	for i := 0; i < 3; i++ {
		ids = append(ids, e.seedTx(e.fx, txSeed{Ingestion: &ing, Gross: "0.1", Account: &e.fx.AccountID}))
	}

	first := call(t, router, "GET", "/transactions?limit=2&direction=inflow&date_from=2026-12-01&sort=gross_amount", nil, nil)
	if first.status != 200 {
		t.Fatalf("listagem: %d %s", first.status, first.raw)
	}
	data := first.body["data"].([]any)
	page := first.body["page"].(map[string]any)
	meta := first.body["meta"].(map[string]any)
	if len(data) != 2 || page["has_more"] != true || page["next_cursor"] == "" {
		t.Fatalf("primeira página: %s", first.raw)
	}
	item := data[0].(map[string]any)
	if item["gross_amount"] != "0.100000" || item["net_amount"] != nil || item["currency"] != "BRL" {
		t.Fatalf("dinheiro deve ser string com 6 casas e desconhecido deve ser null: %v", item)
	}
	if _, present := item["net_amount"]; !present {
		t.Fatal("campo monetário nulo deve estar presente como null")
	}
	if company := item["company"].(map[string]any); company["id"] != e.fx.CompanyID.String() || company["legal_name"] == "" {
		t.Fatalf("company: %v", company)
	}
	if account := item["financial_account"].(map[string]any); account["id"] != e.fx.AccountID.String() || account["display_name"] == "" {
		t.Fatalf("financial_account: %v", account)
	}
	if item["occurred_at"] != "2026-12-10T15:00:00Z" || item["competence_date"] != "2026-12-10" {
		t.Fatalf("datas: %v / %v", item["occurred_at"], item["competence_date"])
	}
	filters := meta["filters"].(map[string]any)
	if meta["sort"] != "gross_amount" || filters["date_from"] != "2026-12-01" || filters["date_field"] != "occurred_at" ||
		len(filters["direction"].([]any)) != 1 || len(filters) != 3 {
		t.Fatalf("meta: %v", meta)
	}
	second := call(t, router, "GET", "/transactions?limit=2&direction=inflow&date_from=2026-12-01&sort=gross_amount&cursor="+page["next_cursor"].(string), nil, nil)
	if second.status != 200 || len(second.body["data"].([]any)) != 1 || second.body["page"].(map[string]any)["has_more"] != false {
		t.Fatalf("segunda página: %s", second.raw)
	}
	if _, present := second.body["page"].(map[string]any)["next_cursor"]; present {
		t.Fatal("última página não deve trazer next_cursor")
	}

	summary := call(t, router, "GET", "/transactions/summary?currency=BRL", nil, nil)
	totals := summary.body["totals"].([]any)[0].(map[string]any)
	inflow := totals["inflow"].(map[string]any)
	if summary.body["count"] != float64(3) || totals["currency"] != "BRL" || totals["outflow"] != nil ||
		inflow["gross_amount"] != "0.300000" || inflow["net_amount"] != nil || inflow["net_amount_known_count"] != float64(0) ||
		inflow["fee_amount_known_count"] != float64(0) ||
		summary.body["meta"].(map[string]any)["filters"].(map[string]any)["currency"] != "BRL" {
		t.Fatalf("resumo: %s", summary.raw)
	}

	bad := call(t, router, "GET", "/transactions?direction=sideways&min_amount=abc&sort=amount&date_from=31/12/2026", nil, nil)
	codes := errorCodes(bad)
	if bad.status != 422 || codes["direction"] != "invalid_value" || codes["min_amount"] != "invalid_amount" ||
		codes["sort"] != "invalid_value" || codes["date_from"] != "invalid_date" {
		t.Fatalf("filtros inválidos: %d %s", bad.status, bad.raw)
	}
	if !strings.HasSuffix(bad.body["type"].(string), "validation_failed") || bad.body["request_id"] == "" {
		t.Fatalf("problema RFC 7807: %s", bad.raw)
	}
	for _, path := range []string{"/transactions?limit=0", "/transactions?limit=201", "/transactions?cursor=xyz",
		"/transactions/summary?has_fee=talvez", "/financial-movements?linked=x", "/payment-fees?fee_type=x",
		"/bank-statements?date_from=x", "/financial-accounts/" + e.fx.AccountID.String() + "/balance-history?granularity=week"} {
		if r := call(t, router, "GET", path, nil, nil); r.status != 422 {
			t.Fatalf("%s: %d; esperado 422", path, r.status)
		}
	}

	id := ids[0].String()
	for path, check := range map[string]func(response) bool{
		"/transactions/" + id: func(r response) bool {
			ingestion, _ := r.body["ingestion"].(map[string]any)
			return r.body["id"] == id && ingestion["file_name"] == "http.csv" && ingestion["detected_format"] == "csv"
		},
		"/transactions/" + id + "/source": func(r response) bool {
			raw, _ := r.body["raw_record"].(map[string]any)
			ingestion, _ := r.body["ingestion"].(map[string]any)
			return r.body["integrity"] == "verified" && raw["payload"] != nil && len(raw["payload_hash"].(string)) == 64 &&
				ingestion["file_name"] == "http.csv" && ingestion["row_number"] == nil
		},
		"/transactions/" + id + "/fees":     func(r response) bool { return strings.Contains(r.raw, `"data":[]`) },
		"/transactions/" + id + "/timeline": func(r response) bool { return len(r.body["data"].([]any)) == 1 },
		"/financial-movements":              func(r response) bool { return strings.Contains(r.raw, `"data":[]`) && r.body["meta"] != nil },
		"/financial-movements/summary":      func(r response) bool { return strings.Contains(r.raw, `"totals":[]`) },
		"/bank-statements":                  func(r response) bool { return strings.Contains(r.raw, `"data":[]`) },
		"/payment-fees":                     func(r response) bool { return strings.Contains(r.raw, `"data":[]`) },
		"/payment-fees/summary":             func(r response) bool { return strings.Contains(r.raw, `"totals":[]`) },
		"/financial-accounts/" + e.fx.AccountID.String() + "/balance-history": func(r response) bool {
			meta, _ := r.body["meta"].(map[string]any)
			completeness, _ := meta["data_completeness"].(map[string]any)
			return strings.Contains(r.raw, `"data":[]`) && completeness["status"] == "unavailable" && completeness["reason"] != ""
		},
	} {
		r := call(t, router, "GET", path, nil, nil)
		if r.status != 200 || !check(r) {
			t.Fatalf("GET %s: %d %s", path, r.status, r.raw)
		}
	}

	// Recurso de outro cliente: 404, nunca 403.
	for _, path := range []string{"/transactions/" + foreign.String(), "/transactions/" + foreign.String() + "/source",
		"/transactions/" + foreign.String() + "/fees", "/transactions/" + foreign.String() + "/timeline",
		"/financial-movements/" + uuid.NewString(), "/bank-statements/" + uuid.NewString(),
		"/financial-accounts/" + other.AccountID.String() + "/balance-history"} {
		if r := call(t, router, "GET", path, nil, nil); r.status != 404 {
			t.Fatalf("%s: %d; esperado 404", path, r.status)
		}
	}
	if r := call(t, router, "GET", "/transactions/nao-e-uuid", nil, nil); r.status != 400 {
		t.Fatalf("id malformado: %d", r.status)
	}
	if r := call(t, router, "GET", "/transactions?client_id="+other.ClientID.String(), nil, nil); r.status != 200 || len(r.body["data"].([]any)) != 0 {
		t.Fatalf("client_id alheio na query não pode ampliar o escopo: %s", r.raw)
	}
}

func TestHTTPPermissionsAndAuthentication(t *testing.T) {
	e := newEnv(t)
	id := e.seedTx(e.fx, txSeed{Manual: true})

	anonymous := newRouter(e.repo, nil)
	if r := call(t, anonymous, "GET", "/transactions", nil, nil); r.status != 401 {
		t.Fatalf("sem principal: %d", r.status)
	}

	none := newRouter(e.repo, principalFor(e.fx))
	for _, path := range []string{"/transactions", "/transactions/summary", "/transactions/" + id.String(),
		"/financial-movements", "/bank-statements", "/payment-fees",
		"/financial-accounts/" + e.fx.AccountID.String() + "/balance-history"} {
		if r := call(t, none, "GET", path, nil, nil); r.status != 403 {
			t.Fatalf("%s sem permissão: %d", path, r.status)
		}
	}

	readOnly := newRouter(e.repo, principalFor(e.fx, "transactions.read"))
	headers := map[string]string{"Idempotency-Key": uuid.NewString()}
	if r := call(t, readOnly, "POST", "/transactions", manualBody(e.fx.CompanyID, nil), headers); r.status != 403 {
		t.Fatalf("POST só com leitura: %d", r.status)
	}
	if r := call(t, readOnly, "PATCH", "/transactions/"+id.String(), `{"kind":"refund","reason":"x"}`, nil); r.status != 403 {
		t.Fatalf("PATCH só com leitura: %d", r.status)
	}
	if r := call(t, readOnly, "DELETE", "/transactions/"+id.String()+"?reason=x", nil, nil); r.status != 403 {
		t.Fatalf("DELETE só com leitura: %d", r.status)
	}
	if r := call(t, readOnly, "GET", "/financial-accounts/"+e.fx.AccountID.String()+"/balance-history", nil, nil); r.status != 403 {
		t.Fatalf("histórico de saldo exige accounts.read: %d", r.status)
	}
	if r := call(t, readOnly, "GET", "/transactions/"+id.String(), nil, nil); r.status != 200 {
		t.Fatalf("leitura com transactions.read: %d", r.status)
	}
}

func TestHTTPManualEntryPatchAndDelete(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	router := newRouter(e.repo, principalFor(e.fx, allPermissions...))
	imported := e.seedTx(e.fx, txSeed{})
	foreignManual := e.seedTx(other, txSeed{Manual: true})
	key := map[string]string{"Idempotency-Key": "http-" + uuid.NewString()}

	if r := call(t, router, "POST", "/transactions", manualBody(e.fx.CompanyID, nil), nil); r.status != 422 ||
		errorCodes(r)["Idempotency-Key"] != "required" {
		t.Fatalf("sem Idempotency-Key: %d %s", r.status, r.raw)
	}
	if r := call(t, router, "POST", "/transactions", manualBody(e.fx.CompanyID, map[string]any{"justification": nil}), key); r.status != 422 ||
		errorCodes(r)["justification"] != "required" {
		t.Fatalf("sem justificativa: %d %s", r.status, r.raw)
	}
	numeric := strings.Replace(string(manualBody(e.fx.CompanyID, nil)), `"150.50"`, `150.50`, 1)
	if r := call(t, router, "POST", "/transactions", numeric, key); r.status != 422 ||
		errorCodes(r)["gross_amount"] != "must_be_decimal_string" {
		t.Fatalf("dinheiro como número JSON: %d %s", r.status, r.raw)
	}
	mismatch := manualBody(e.fx.CompanyID, map[string]any{"net_amount": "100", "fee_amount": "1", "tax_amount": "0", "discount_amount": "0"})
	if r := call(t, router, "POST", "/transactions", mismatch, key); r.status != 422 || errorCodes(r)["net_amount"] != "identity_mismatch" ||
		!strings.Contains(r.body["detail"].(string), "diferença") {
		t.Fatalf("identidade quebrada: %d %s", r.status, r.raw)
	}
	if r := call(t, router, "POST", "/transactions", manualBody(other.CompanyID, nil), key); r.status != 422 ||
		errorCodes(r)["company_id"] != "not_found" {
		t.Fatalf("empresa fora do escopo: %d %s", r.status, r.raw)
	}
	if r := call(t, router, "POST", "/transactions", `{não é json`, key); r.status != 422 {
		t.Fatalf("corpo malformado: %d", r.status)
	}
	var count int
	if err := e.admin.QueryRow(ctxT(t), `SELECT count(*) FROM transactions WHERE client_id = $1 AND source_kind = 'manual'`,
		e.fx.ClientID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("tentativas recusadas gravaram %d lançamentos (%v)", count, err)
	}

	created := call(t, router, "POST", "/transactions", manualBody(e.fx.CompanyID, nil), key)
	if created.status != 201 || created.body["source_kind"] != "manual" || created.body["gross_amount"] != "150.500000" ||
		created.body["net_amount"] != nil || created.body["competence_date"] != "2026-11-30" ||
		created.body["created_by"] != e.fx.UserID.String() {
		t.Fatalf("criação: %d %s", created.status, created.raw)
	}
	id := created.body["id"].(string)
	replay := call(t, router, "POST", "/transactions", manualBody(e.fx.CompanyID, nil), key)
	if replay.status != 200 || replay.body["id"] != id {
		t.Fatalf("repetição: %d %s", replay.status, replay.raw)
	}
	conflict := call(t, router, "POST", "/transactions", manualBody(e.fx.CompanyID, map[string]any{"description": "outro"}), key)
	if conflict.status != 409 {
		t.Fatalf("mesma chave com outro corpo: %d %s", conflict.status, conflict.raw)
	}
	source := call(t, router, "GET", "/transactions/"+id+"/source", nil, nil)
	if source.status != 200 || source.body["integrity"] != "verified" || source.body["ingestion"] != nil ||
		source.body["raw_record"].(map[string]any)["source_kind"] != "manual" {
		t.Fatalf("prova do lançamento manual: %s", source.raw)
	}
	timeline := call(t, router, "GET", "/transactions/"+id+"/timeline", nil, nil)
	event := timeline.body["data"].([]any)[0].(map[string]any)
	if event["action"] != "transactions.created" || event["actor"].(map[string]any)["id"] != e.fx.UserID.String() ||
		event["request_id"] == nil || event["request_id"] == "" {
		t.Fatalf("linha do tempo: %s", timeline.raw)
	}

	// PATCH
	immutable := call(t, router, "PATCH", "/transactions/"+id, `{"gross_amount":"1.00","reason":"corrigir"}`, nil)
	if immutable.status != 422 || errorCodes(immutable)["gross_amount"] != "immutable" ||
		!strings.Contains(immutable.body["detail"].(string), "lançamento de ajuste") {
		t.Fatalf("alteração de valor: %d %s", immutable.status, immutable.raw)
	}
	if r := call(t, router, "PATCH", "/transactions/"+id, `{"kind":"fee"}`, nil); r.status != 422 || errorCodes(r)["reason"] != "required" {
		t.Fatalf("PATCH sem motivo: %d %s", r.status, r.raw)
	}
	patched := call(t, router, "PATCH", "/transactions/"+id, `{"kind":"fee","status":"settled","reason":"classificação"}`, nil)
	if patched.status != 200 || patched.body["kind"] != "fee" || patched.body["status"] != "settled" ||
		patched.body["gross_amount"] != "150.500000" {
		t.Fatalf("PATCH: %d %s", patched.status, patched.raw)
	}
	if r := call(t, router, "PATCH", "/transactions/"+foreignManual.String(), `{"kind":"fee","reason":"x"}`, nil); r.status != 404 {
		t.Fatalf("PATCH em transação alheia: %d", r.status)
	}

	// DELETE
	if r := call(t, router, "DELETE", "/transactions/"+id, nil, nil); r.status != 422 || errorCodes(r)["reason"] != "required" {
		t.Fatalf("DELETE sem motivo: %d %s", r.status, r.raw)
	}
	if r := call(t, router, "DELETE", "/transactions/"+imported.String()+"?reason=limpeza", nil, nil); r.status != 409 {
		t.Fatalf("DELETE de registro importado: %d %s", r.status, r.raw)
	}
	if r := call(t, router, "DELETE", "/transactions/"+foreignManual.String()+"?reason=x", nil, nil); r.status != 404 {
		t.Fatalf("DELETE em transação alheia: %d", r.status)
	}
	if r := call(t, router, "DELETE", "/transactions/"+id, `{"reason":"lançado em duplicidade"}`, nil); r.status != 204 {
		t.Fatalf("DELETE com motivo no corpo: %d %s", r.status, r.raw)
	}
	if r := call(t, router, "GET", "/transactions/"+id, nil, nil); r.status != 404 {
		t.Fatalf("leitura após exclusão: %d", r.status)
	}
	if r := call(t, router, "GET", "/transactions?source_kind=manual", nil, nil); len(r.body["data"].([]any)) != 0 {
		t.Fatalf("lançamento excluído ainda listado: %s", r.raw)
	}
	// A chave continua reservada: repetir devolve o registro original, agora marcado como excluído.
	after := call(t, router, "POST", "/transactions", manualBody(e.fx.CompanyID, nil), key)
	if after.status != 200 || after.body["id"] != id || after.body["deleted_at"] == nil {
		t.Fatalf("repetição após exclusão: %d %s", after.status, after.raw)
	}
}
