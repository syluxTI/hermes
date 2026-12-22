package tax

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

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
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1"+path, reader))
	out := response{status: rec.Code, raw: rec.Body.String()}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out.body); err != nil {
			t.Fatalf("%s %s: resposta não é JSON: %s", method, path, out.raw)
		}
	}
	return out
}

func errorFields(r response) map[string]string {
	out := map[string]string{}
	items, _ := r.body["errors"].([]any)
	for _, item := range items {
		if entry, ok := item.(map[string]any); ok {
			out[entry["field"].(string)], _ = entry["code"].(string)
		}
	}
	return out
}

func TestHTTPContract(t *testing.T) {
	e := newEnv(t)
	reader := newRouter(e.service, principalFor(e.fx, "tax.read"))
	writer := newRouter(e.service, principalFor(e.fx, "tax.read", "tax.write"))
	anonymous := newRouter(e.service, nil)
	nobody := newRouter(e.service, principalFor(e.fx))

	// Autenticação e permissões.
	if r := call(t, anonymous, "GET", "/tax/rules", nil); r.status != http.StatusUnauthorized {
		t.Fatalf("sem principal: %d", r.status)
	}
	if r := call(t, nobody, "GET", "/tax/rules", nil); r.status != http.StatusForbidden {
		t.Fatalf("sem tax.read: %d", r.status)
	}
	for _, path := range []string{"/tax/rules", "/tax/profiles", "/tax/rules/" + uuid.NewString() + "/versions",
		"/tax/rules/" + uuid.NewString() + "/verify", "/tax/updates/" + uuid.NewString() + "/assess"} {
		if r := call(t, reader, "POST", path, map[string]any{}); r.status != http.StatusForbidden {
			t.Fatalf("POST %s sem tax.write deveria ser 403, veio %d", path, r.status)
		}
	}

	// Validação: 422 com errors[].field.
	r := call(t, writer, "POST", "/tax/rules", map[string]any{"rule_key": "X", "scope": "state", "official_url": "http://sem-tls",
		"rate": "2,49", "calculation_base": "sales_gross", "retroactive": true})
	if r.status != http.StatusUnprocessableEntity {
		t.Fatalf("regra inválida: %d %s", r.status, r.raw)
	}
	fields := errorFields(r)
	for _, field := range []string{"rule_key", "title", "legal_citation", "summary", "scope_code", "tax_type", "source",
		"official_url", "published_at", "valid_from", "rate", "retroactive_basis"} {
		if _, ok := fields[field]; !ok {
			t.Errorf("faltou erro de validação para %s: %v", field, fields)
		}
	}
	if r := call(t, writer, "POST", "/tax/rules", "{"); r.status != http.StatusBadRequest {
		t.Fatalf("JSON inválido: %d", r.status)
	}

	// Cadastro: nasce não verificada, com os doze campos nomeados.
	key := e.prefix + "http"
	body := map[string]any{"rule_key": key, "title": "Regra fictícia de teste HTTP", "legal_citation": "Norma de teste, art. 2º",
		"summary": "Regra fictícia usada apenas na suíte.", "scope": "state", "scope_code": "sp", "tax_type": "icms",
		"source": "state_portal", "official_url": "https://example.invalid/norma", "published_at": "2025-12-20",
		"valid_from": "2026-01-01", "valid_to": "2026-12-31", "rate": "2.49", "calculation_base": "sales_gross",
		"applies_to_regimes": []string{"lucro_real"}}
	r = call(t, writer, "POST", "/tax/rules", body)
	if r.status != http.StatusCreated {
		t.Fatalf("criação: %d %s", r.status, r.raw)
	}
	for _, field := range []string{"id", "rule_key", "source", "official_url", "published_at", "valid_from", "valid_to", "scope",
		"scope_code", "previous_rule_id", "version", "title", "legal_citation", "summary", "rate", "verified_at",
		"verification_status", "in_force", "replaced_at", "calculation_base", "applies_to_regimes"} {
		if _, ok := r.body[field]; !ok {
			t.Errorf("resposta da regra sem o campo %s", field)
		}
	}
	if r.body["verification_status"] != "unverified" || r.body["rate"] != "2.49000000" || r.body["scope_code"] != "SP" ||
		r.body["version"] != float64(1) || r.body["verified_at"] != nil || r.body["previous_rule_id"] != nil {
		t.Fatalf("regra criada: %s", r.raw)
	}
	ruleID := r.body["id"].(string)
	if r := call(t, writer, "POST", "/tax/rules", body); r.status != http.StatusConflict {
		t.Fatalf("identificador repetido deveria ser 409: %d", r.status)
	}

	// Consulta por data de vigência (valid_on), nas bordas.
	listed := func(query string) bool {
		r := call(t, reader, "GET", "/tax/rules?q="+key+query, nil)
		if r.status != http.StatusOK || r.body["page"] == nil {
			t.Fatalf("lista: %d %s", r.status, r.raw)
		}
		return len(r.body["data"].([]any)) == 1
	}
	if !listed("") || !listed("&valid_on=2026-01-01") || !listed("&valid_on=2026-12-31&scope=state&scope_code=sp&tax_type=icms") ||
		listed("&valid_on=2025-12-31") || listed("&valid_on=2027-01-01") || listed("&status=verified") {
		t.Fatal("filtros de regra (vigência, abrangência, status) não bateram nas bordas")
	}
	if r := call(t, reader, "GET", "/tax/rules?valid_on=31/12/2026&tax_type=zz&limit=0", nil); r.status != http.StatusUnprocessableEntity ||
		len(errorFields(r)) != 3 {
		t.Fatalf("filtros inválidos: %d %s", r.status, r.raw)
	}

	// Verificação, detalhe com versões e histórico.
	if r := call(t, writer, "POST", "/tax/rules/"+ruleID+"/verify", map[string]any{"status": "ok"}); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("status de verificação inválido: %d", r.status)
	}
	r = call(t, writer, "POST", "/tax/rules/"+ruleID+"/verify", map[string]any{"status": "verified", "note": "Conferida"})
	if r.status != http.StatusOK || r.body["verification_status"] != "verified" || r.body["verified_at"] == nil ||
		r.body["verified_by_name"] == nil {
		t.Fatalf("verificação: %d %s", r.status, r.raw)
	}
	r = call(t, reader, "GET", "/tax/rules/"+ruleID, nil)
	if r.status != http.StatusOK || len(r.body["versions"].([]any)) != 1 {
		t.Fatalf("detalhe: %d %s", r.status, r.raw)
	}
	r = call(t, reader, "GET", "/tax/rules/"+ruleID+"/history", nil)
	if r.status != http.StatusOK || len(r.body["data"].([]any)) != 2 {
		t.Fatalf("histórico: %d %s", r.status, r.raw)
	}
	if r := call(t, reader, "GET", "/tax/rules/"+uuid.NewString(), nil); r.status != http.StatusNotFound {
		t.Fatalf("regra inexistente: %d", r.status)
	}
	if r := call(t, reader, "GET", "/tax/rules/nao-e-uuid", nil); r.status != http.StatusBadRequest {
		t.Fatalf("id inválido: %d", r.status)
	}

	// Perfil: nunca presumido, e definir regime exige documento, declarante e motivo.
	company := e.fx.CompanyID.String()
	r = call(t, reader, "GET", "/tax/profiles/current?company_id="+company, nil)
	if r.status != http.StatusOK || r.body["profile"] != nil || r.body["regime"] != "undefined" || r.body["reason"] == nil {
		t.Fatalf("perfil vigente sem cadastro: %d %s", r.status, r.raw)
	}
	if r := call(t, reader, "GET", "/tax/profiles", nil); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("lista de perfis sem company_id: %d", r.status)
	}
	r = call(t, writer, "POST", "/tax/profiles", map[string]any{"mode": "create", "company_id": company,
		"regime": "lucro_real", "effective_from": "2026-01-01"})
	fields = errorFields(r)
	if r.status != http.StatusUnprocessableEntity || fields["reason"] == "" || fields["declared_by_name"] == "" || fields["source_document_id"] == "" {
		t.Fatalf("regime sem lastro: %d %s", r.status, r.raw)
	}
	doc := e.document(e.fx)
	r = call(t, writer, "POST", "/tax/profiles", map[string]any{"mode": "create", "company_id": company,
		"regime": "lucro_real", "effective_from": "2026-01-01", "reason": "Declaração do cliente", "declared_by_name": "Ana",
		"source_document_id": doc.String(), "icms_state": "SP", "secondary_cnaes": []string{"6202-3/00"}})
	if r.status != http.StatusCreated || r.body["regime"] != "lucro_real" || r.body["in_force"] != true {
		t.Fatalf("perfil: %d %s", r.status, r.raw)
	}
	r = call(t, writer, "POST", "/tax/profiles", map[string]any{"mode": "create", "company_id": company,
		"effective_from": "2026-06-01", "reason": "duplicado"})
	if r.status != http.StatusConflict {
		t.Fatalf("segundo create deveria ser 409: %d %s", r.status, r.raw)
	}
	r = call(t, reader, "GET", "/tax/profiles?company_id="+company, nil)
	if r.status != http.StatusOK || len(r.body["data"].([]any)) != 1 {
		t.Fatalf("histórico de perfis: %d %s", r.status, r.raw)
	}

	// Análise: a ressalva aparece em toda resposta; linhas citam regra, versão, vigência e fonte.
	e.sale("1000.00", "2026-05-10")
	r = call(t, reader, "POST", "/tax/analysis", map[string]any{"company_id": company, "period_start": "2026-05-01", "period_end": "2026-05-31"})
	if r.status != http.StatusCreated || r.body["disclaimer"] != Disclaimer || r.body["methodology"] == "" {
		t.Fatalf("análise: %d %s", r.status, r.raw)
	}
	var found map[string]any
	for _, item := range r.body["lines"].([]any) {
		line := item.(map[string]any)
		if rule, ok := line["rule"].(map[string]any); ok && rule["rule_key"] == key {
			found = line
		}
	}
	if found == nil || found["status"] != "calculated" || found["indicative_amount"] != "24.900000" || found["currency"] != "BRL" ||
		found["rate"] != "2.49000000" {
		t.Fatalf("linha calculada: %v", found)
	}
	cited := found["rule"].(map[string]any)
	for _, field := range []string{"rule_id", "rule_key", "version", "title", "legal_citation", "valid_from", "valid_to", "source",
		"official_url", "verification_status", "verified_at"} {
		if cited[field] == nil {
			t.Errorf("citação da regra sem %s", field)
		}
	}
	analysisID := r.body["id"].(string)
	r = call(t, reader, "GET", "/tax/analysis/"+analysisID, nil)
	if r.status != http.StatusOK || r.body["disclaimer"] != Disclaimer {
		t.Fatalf("detalhe da análise: %d %s", r.status, r.raw)
	}
	r = call(t, reader, "GET", "/tax/analysis?company_id="+company, nil)
	if r.status != http.StatusOK || r.body["disclaimer"] != Disclaimer || len(r.body["data"].([]any)) != 1 {
		t.Fatalf("lista de análises: %d %s", r.status, r.raw)
	}
	r = call(t, reader, "POST", "/tax/analysis", map[string]any{"company_id": company, "period_start": "2026-05-31", "period_end": "2026-05-01"})
	if r.status != http.StatusUnprocessableEntity || errorFields(r)["period_end"] == "" {
		t.Fatalf("período invertido: %d %s", r.status, r.raw)
	}

	// Fora do escopo: 404, nunca 403.
	other := dbtest.NewFixture(t, e.admin)
	foreign := newRouter(e.service, principalFor(other, "tax.read", "tax.write"))
	if r := call(t, foreign, "GET", "/tax/analysis/"+analysisID, nil); r.status != http.StatusNotFound {
		t.Fatalf("análise de outro cliente: %d", r.status)
	}
	if r := call(t, foreign, "GET", "/tax/profiles?company_id="+company, nil); r.status != http.StatusNotFound {
		t.Fatalf("perfis de outro cliente: %d", r.status)
	}
	if r := call(t, foreign, "POST", "/tax/analysis", map[string]any{"company_id": company, "period_start": "2026-05-01", "period_end": "2026-05-31"}); r.status != http.StatusNotFound {
		t.Fatalf("análise sobre empresa de outro cliente: %d", r.status)
	}

	// Nova versão por HTTP gera a alteração, visível em /tax/updates; avaliação de impacto registrada.
	next := map[string]any{}
	for k, v := range body {
		next[k] = v
	}
	next["mode"], next["valid_from"], next["valid_to"], next["rate"] = "supersede", "2026-05-16", nil, "3"
	if r := call(t, writer, "POST", "/tax/rules/"+ruleID+"/versions", next); r.status != http.StatusUnprocessableEntity || errorFields(r)["change_reason"] == "" {
		t.Fatalf("nova versão sem motivo: %d %s", r.status, r.raw)
	}
	next["change_reason"] = "Norma de teste alterou a alíquota"
	r = call(t, writer, "POST", "/tax/rules/"+ruleID+"/versions", next)
	if r.status != http.StatusCreated || r.body["version"] != float64(2) || r.body["previous_rule_id"] != ruleID {
		t.Fatalf("nova versão: %d %s", r.status, r.raw)
	}
	r = call(t, reader, "GET", "/tax/analysis/"+analysisID, nil)
	if r.body["stale"] != true || r.body["stale_reason"] == nil {
		t.Fatalf("a análise deveria estar marcada como desatualizada: %s", r.raw)
	}
	r = call(t, reader, "GET", "/tax/updates?rule_id="+ruleID+"&pending=true", nil)
	if r.status != http.StatusOK || len(r.body["data"].([]any)) != 1 {
		t.Fatalf("alterações: %d %s", r.status, r.raw)
	}
	update := r.body["data"].([]any)[0].(map[string]any)
	if update["change_type"] != "superseded" || len(update["affected_companies"].([]any)) != 1 || update["affected_analysis_count"] != nil {
		t.Fatalf("alteração para carteira restrita: %v", update)
	}
	// Outra carteira vê a alteração (a regra é global), mas não a empresa afetada.
	r = call(t, foreign, "GET", "/tax/updates?rule_id="+ruleID, nil)
	if len(r.body["data"].([]any)) != 1 || len(r.body["data"].([]any)[0].(map[string]any)["affected_companies"].([]any)) != 0 {
		t.Fatalf("empresa afetada vazou para outra carteira: %s", r.raw)
	}
	r = call(t, writer, "POST", "/tax/updates/"+update["id"].(string)+"/assess", map[string]any{"impact_assessment": "Refazer a análise de maio."})
	if r.status != http.StatusOK || r.body["reviewed_at"] == nil {
		t.Fatalf("avaliação: %d %s", r.status, r.raw)
	}
	if r := call(t, writer, "POST", "/tax/updates/"+update["id"].(string)+"/assess", map[string]any{"impact_assessment": "De novo"}); r.status != http.StatusConflict {
		t.Fatalf("segunda avaliação deveria ser 409: %d", r.status)
	}
}
