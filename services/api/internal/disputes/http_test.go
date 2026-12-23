package disputes

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/audits"
	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/leakage"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

// router monta as rotas dos três pacotes da Fase 7 no mesmo grupo, como a API faz: se duas rotas
// colidissem, o registro entraria em pânico aqui.
func (w *world) router(principal *identity.Principal) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(httpx.RequestIDMiddleware())
	router.Use(func(c *gin.Context) {
		if principal != nil {
			c.Set("principal", principal)
		}
		c.Next()
	})
	group := router.Group("/api/v1")
	audits.NewHandler(w.Audits).Register(group)
	NewHandler(w.svc).Register(group)
	leakage.NewHandler(w.leak).Register(group)
	return router
}

func principal(user, client uuid.UUID, mfa bool, permissions ...string) *identity.Principal {
	return &identity.Principal{UserID: user, FullName: "Analista HTTP", Status: "active", MFAEnabled: mfa,
		Permissions: permissions, ClientIDs: []uuid.UUID{client}}
}

type response struct {
	status int
	body   map[string]any
	raw    string
}

func call(t *testing.T, router *gin.Engine, method, path string, body any, headers ...string) response {
	t.Helper()
	raw := []byte(nil)
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(raw))
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	out := response{status: rec.Code, raw: rec.Body.String()}
	if rec.Body.Len() > 0 {
		// Rota inexistente responde texto puro do roteador; o resto é sempre JSON.
		if err := json.Unmarshal(rec.Body.Bytes(), &out.body); err != nil && rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s: resposta não é JSON: %s", method, path, out.raw)
		}
	}
	return out
}

func (r response) expect(t *testing.T, what string, status int, code string) response {
	t.Helper()
	if r.status != status {
		t.Fatalf("%s: status %d, esperado %d — %.400s", what, r.status, status, r.raw)
	}
	// O código do problema é o último segmento de "type" (RFC 7807).
	if kind, _ := r.body["type"].(string); code != "" && !strings.HasSuffix(kind, "/"+code) {
		t.Fatalf("%s: tipo %q, esperado código %s — %s", what, kind, code, r.raw)
	}
	return r
}

var allPermissions = []string{"audits.read", "audits.run", "audits.classify", "audits.approve", "fees.read", "leakage.read",
	"disputes.read", "disputes.prepare", "disputes.authorize"}

// Permissões e formato das rotas da Fase 7, exercitadas pelo HTTP.
func TestHTTPPermissionsAndContract(t *testing.T) {
	w := build(t, true)
	w.leakageRun()
	other := dbtest.NewFixture(t, w.Admin)
	id := uuid.NewString()

	anonymous := w.router(nil)
	nobody := w.router(principal(w.f.UserID, w.f.ClientID, true))
	reader := w.router(principal(w.f.UserID, w.f.ClientID, true, "audits.read", "fees.read", "leakage.read", "disputes.read"))
	preparer := w.router(principal(w.f.UserID, w.f.ClientID, true, allPermissions...))
	authorizerNoMFA := w.router(principal(*w.authorizer.UserID, w.f.ClientID, false, allPermissions...))
	authorizer := w.router(principal(*w.authorizer.UserID, w.f.ClientID, true, allPermissions...))
	outsider := w.router(principal(other.UserID, other.ClientID, true, allPermissions...))

	reads := []string{"/audits", "/audits/" + id, "/audits/" + id + "/findings", "/findings", "/findings/" + id, "/fees/analysis",
		"/leakage/summary", "/leakage/detectors", "/leakage/findings", "/leakage/findings/" + id, "/leakage/runs", "/leakage/runs/" + id,
		"/disputes", "/disputes/" + id}
	for _, path := range reads {
		call(t, anonymous, "GET", path, nil).expect(t, "sem sessão GET "+path, http.StatusUnauthorized, "")
		call(t, nobody, "GET", path, nil).expect(t, "sem permissão GET "+path, http.StatusForbidden, "")
	}
	// Quem só lê não executa, não classifica, não aprova, não prepara, não autoriza.
	writes := [][2]string{
		{"POST", "/audits"}, {"PATCH", "/audits/" + id}, {"POST", "/audits/" + id + "/run"}, {"POST", "/audits/" + id + "/approve"},
		{"POST", "/audits/" + id + "/reject"}, {"POST", "/audits/" + id + "/close"},
		{"PATCH", "/findings/" + id + "/classification"}, {"POST", "/findings/" + id + "/approve"}, {"POST", "/findings/" + id + "/reject"},
		{"POST", "/findings/" + id + "/reopen"}, {"POST", "/findings/" + id + "/reevaluation/resolve"},
		{"POST", "/findings/" + id + "/evidences"}, {"DELETE", "/findings/" + id + "/evidences/" + id},
		{"POST", "/leakage/runs"}, {"POST", "/leakage/findings/" + id + "/promote"},
		{"POST", "/disputes"}, {"PATCH", "/disputes/" + id}, {"POST", "/disputes/" + id + "/review"},
		{"POST", "/disputes/" + id + "/request-authorization"}, {"POST", "/disputes/" + id + "/authorize"},
		{"POST", "/disputes/" + id + "/refuse-authorization"}, {"POST", "/disputes/" + id + "/submit"},
		{"POST", "/disputes/" + id + "/events"}, {"POST", "/disputes/" + id + "/recovery"},
		{"POST", "/disputes/" + id + "/recoveries/" + id + "/reverse"}, {"POST", "/disputes/" + id + "/close"},
	}
	for _, route := range writes {
		call(t, reader, route[0], route[1], map[string]any{}).expect(t, "só leitura "+route[0]+" "+route[1], http.StatusForbidden, "")
		call(t, anonymous, route[0], route[1], map[string]any{}).expect(t, "sem sessão "+route[0]+" "+route[1], http.StatusUnauthorized, "")
	}
	// Não existe rota de envio automático: só o registro manual em /submit.
	for _, path := range []string{"/disputes/" + id + "/send", "/disputes/" + id + "/dispatch", "/disputes/" + id + "/auto-submit"} {
		call(t, preparer, "POST", path, map[string]any{}).expect(t, "rota de envio automático "+path, http.StatusNotFound, "")
	}

	// Leitura: dinheiro é string; fora do escopo é 404.
	audit := call(t, reader, "GET", "/audits/"+w.auditID.String(), nil).expect(t, "auditoria", http.StatusOK, "")
	if audit.body["status"] != "approved" || audit.body["engine_version"] == nil || audit.body["ruleset_version"] == nil {
		t.Fatalf("auditoria: %s", audit.raw)
	}
	call(t, outsider, "GET", "/audits/"+w.auditID.String(), nil).expect(t, "auditoria de outro cliente", http.StatusNotFound, "")
	call(t, outsider, "GET", "/findings/"+w.a.String(), nil).expect(t, "achado de outro cliente", http.StatusNotFound, "")
	finding := call(t, reader, "GET", "/findings/"+w.a.String(), nil).expect(t, "achado", http.StatusOK, "")
	for _, field := range []string{"expected_value", "charged_value", "difference_value", "financial_impact", "confidence"} {
		if _, ok := finding.body[field].(string); !ok {
			t.Fatalf("%s deveria ser string decimal: %v", field, finding.body[field])
		}
	}
	for _, field := range []string{"origin", "rule_key", "rule_version", "reference_document", "data_source", "rationale", "limitations",
		"requires_validation", "evidences", "history", "classification", "engine_classification"} {
		if _, ok := finding.body[field]; !ok {
			t.Fatalf("achado sem o campo %s: %s", field, finding.raw)
		}
	}
	list := call(t, reader, "GET", "/findings?audit_id="+w.auditID.String()+"&classification=above_contracted_rate", nil).expect(t, "lista", http.StatusOK, "")
	if items, _ := list.body["data"].([]any); len(items) != 2 {
		t.Fatalf("filtro por classificação: %s", list.raw)
	}
	call(t, reader, "GET", "/findings?classification=inventada", nil).expect(t, "filtro inválido", http.StatusUnprocessableEntity, "")
	fees := call(t, reader, "GET", "/fees/analysis?group_by=provider", nil).expect(t, "análise de taxas", http.StatusOK, "")
	if rows, _ := fees.body["data"].([]any); len(rows) == 0 {
		t.Fatalf("análise de taxas vazia: %s", fees.raw)
	}
	call(t, reader, "GET", "/fees/analysis?group_by=inventado", nil).expect(t, "agrupamento inválido", http.StatusUnprocessableEntity, "")
	summary := call(t, reader, "GET", "/leakage/summary", nil).expect(t, "resumo de vazamento", http.StatusOK, "")
	if stages, _ := summary.body["stages"].([]any); len(stages) != 7 {
		t.Fatalf("resumo com sete estágios: %s", summary.raw)
	}
	for key := range summary.body {
		if strings.Contains(key, "total") {
			t.Fatalf("o resumo não pode ter total geral: %s", key)
		}
	}
	detectors := call(t, reader, "GET", "/leakage/detectors", nil).expect(t, "detectores", http.StatusOK, "")
	if items, _ := detectors.body["data"].([]any); len(items) != 13 {
		t.Fatalf("treze detectores: %s", detectors.raw)
	}
	call(t, outsider, "GET", "/leakage/findings/"+w.leakageOf(w.a).ID.String(), nil).expect(t, "vazamento de outro cliente", http.StatusNotFound, "")

	// Achado de auditoria aprovada está travado.
	call(t, preparer, "PATCH", "/findings/"+w.a.String()+"/classification", map[string]any{"classification": "duplicated",
		"rationale": "Tentativa depois da aprovação."}).expect(t, "classificar achado travado", http.StatusConflict, "finding_locked")
	call(t, preparer, "POST", "/audits/"+w.auditID.String()+"/run", nil).expect(t, "reexecutar auditoria aprovada", http.StatusConflict, "audit_finalized")

	// Contestação pelo HTTP: preparar, autorizar (outra pessoa, com MFA), registrar envio, recuperar.
	call(t, preparer, "POST", "/disputes", map[string]any{"finding_ids": []string{w.a.String()}, "counterparty": "Adquirente"}).
		expect(t, "contestação sem auditoria", http.StatusUnprocessableEntity, "")
	created := call(t, preparer, "POST", "/disputes", map[string]any{"audit_id": w.auditID.String(), "finding_ids": []string{w.a.String()},
		"counterparty": "Adquirente Teste S.A.", "grounds": "Taxa acima do percentual contratado na cláusula 4.2."}).
		expect(t, "criação", http.StatusCreated, "")
	disputeID, _ := created.body["id"].(string)
	if created.body["status"] != "draft" || created.body["claimed_amount"] != "15.000000" || created.body["automation"] == nil {
		t.Fatalf("contestação criada: %s", created.raw)
	}
	base := "/disputes/" + disputeID
	call(t, outsider, "GET", base, nil).expect(t, "contestação de outro cliente", http.StatusNotFound, "")
	call(t, outsider, "POST", base+"/authorize", map[string]any{}).expect(t, "autorizar de fora do escopo", http.StatusNotFound, "")
	submit := map[string]any{"channel": "manual", "channel_detail": "Portal da adquirente", "sent_on": w.svc.today(), "protocol": "P-1"}
	call(t, preparer, "POST", base+"/submit", submit).expect(t, "envio sem autorização", http.StatusConflict, "authorization_required")
	call(t, preparer, "POST", base+"/request-authorization", map[string]any{}).expect(t, "pedido de autorização", http.StatusOK, "")
	call(t, preparer, "POST", base+"/authorize", map[string]any{}).expect(t, "preparador autorizando", http.StatusUnprocessableEntity, "segregation_of_duties")
	call(t, authorizerNoMFA, "POST", base+"/authorize", map[string]any{}).expect(t, "autorizar sem MFA", http.StatusForbidden, "mfa_required")
	call(t, preparer, "POST", base+"/submit", submit).expect(t, "envio ainda sem autorização", http.StatusConflict, "authorization_required")
	authorized := call(t, authorizer, "POST", base+"/authorize", map[string]any{"note": "Conferido."}).expect(t, "autorização", http.StatusOK, "")
	if authorized.body["status"] != "authorized" || authorized.body["dossier_hash"] == nil || authorized.body["dossier_intact"] != true ||
		authorized.body["submitted_at"] != nil {
		t.Fatalf("autorizada: %s", authorized.raw)
	}
	automatic := map[string]any{"channel": "api", "channel_detail": "Integração", "sent_on": w.svc.today()}
	call(t, preparer, "POST", base+"/submit", automatic).expect(t, "canal automático", http.StatusUnprocessableEntity, "no_automatic_submission")
	sent := call(t, preparer, "POST", base+"/submit", submit).expect(t, "registro do envio", http.StatusOK, "")
	if sent.body["status"] != "submitted" || sent.body["channel"] != "manual" {
		t.Fatalf("enviada: %s", sent.raw)
	}
	receipt := w.Document(w.f, "receipt")
	recovery := map[string]any{"amount": "15.00", "received_on": w.svc.today(), "evidence_document_id": receipt.String()}
	call(t, preparer, "POST", base+"/recovery", recovery).expect(t, "recuperação sem Idempotency-Key", http.StatusUnprocessableEntity, "")
	call(t, preparer, "POST", base+"/recovery", map[string]any{"amount": "15.00", "received_on": w.svc.today()}, "Idempotency-Key", "k-1").
		expect(t, "recuperação sem comprovação", http.StatusUnprocessableEntity, "")
	recovered := call(t, preparer, "POST", base+"/recovery", recovery, "Idempotency-Key", "k-1").expect(t, "recuperação", http.StatusCreated, "")
	again := call(t, preparer, "POST", base+"/recovery", recovery, "Idempotency-Key", "k-1").expect(t, "recuperação repetida", http.StatusCreated, "")
	if recovered.body["status"] != "recovered" || again.body["recovered_amount"] != "15.000000" || len(again.body["recoveries"].([]any)) != 1 {
		t.Fatalf("recuperação idempotente: %s", again.raw)
	}
	leak := call(t, reader, "GET", "/leakage/findings/"+w.leakageOf(w.a).ID.String(), nil).expect(t, "vazamento", http.StatusOK, "")
	if leak.body["stage"] != "recovered" || leak.body["recovered_amount"] != "15.000000" {
		t.Fatalf("estágio do vazamento pelo HTTP: %s", leak.raw)
	}
	// Nada sensível nas respostas.
	for _, r := range []response{audit, finding, created, authorized, sent, recovered, leak} {
		lower := strings.ToLower(r.raw)
		for _, word := range []string{"password", "secret", "token", "storage_key", "account_number"} {
			if strings.Contains(lower, word) {
				t.Fatalf("resposta contém %q: %s", word, r.raw)
			}
		}
	}
}
