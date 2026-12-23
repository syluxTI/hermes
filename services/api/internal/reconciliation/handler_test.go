package reconciliation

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
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

var allPermissions = []string{"reconciliation.read", "reconciliation.run", "reconciliation.match", "reconciliation.approve"}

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

func data(r response) []map[string]any {
	list, _ := r.body["data"].([]any)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		entry, _ := item.(map[string]any)
		out = append(out, entry)
	}
	return out
}

// Cada rota exige a sua permissão; sem principal, 401.
func TestHTTPPermissions(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	id := uuid.NewString()
	routes := []struct {
		method, path, permission string
	}{
		{"GET", "/reconciliation/summary", "reconciliation.read"},
		{"GET", "/reconciliation/runs", "reconciliation.read"},
		{"GET", "/reconciliation/runs/" + id, "reconciliation.read"},
		{"GET", "/reconciliation/runs/" + id + "/items", "reconciliation.read"},
		{"GET", "/reconciliation/items", "reconciliation.read"},
		{"GET", "/reconciliation/items/" + id, "reconciliation.read"},
		{"GET", "/reconciliation/review-queue", "reconciliation.read"},
		{"GET", "/reconciliation/records/transactions/" + id + "/candidates", "reconciliation.read"},
		{"GET", "/reconciliation/records/movements/" + id + "/history", "reconciliation.read"},
		{"POST", "/reconciliation/runs", "reconciliation.run"},
		{"POST", "/reconciliation/items/" + id + "/approve", "reconciliation.approve"},
		{"POST", "/reconciliation/items/" + id + "/reject", "reconciliation.approve"},
		{"POST", "/reconciliation/items/" + id + "/unmatch", "reconciliation.match"},
		{"POST", "/reconciliation/matches", "reconciliation.match"},
	}
	anonymous := newRouter(e.service, nil)
	for _, route := range routes {
		if got := call(t, anonymous, route.method, route.path, map[string]any{}); got.status != 401 {
			t.Errorf("%s %s sem autenticação: %d", route.method, route.path, got.status)
		}
		var others []string
		for _, p := range allPermissions {
			if p != route.permission {
				others = append(others, p)
			}
		}
		without := newRouter(e.service, principalFor(f, others...))
		if got := call(t, without, route.method, route.path, map[string]any{}); got.status != 403 {
			t.Errorf("%s %s sem %s: %d %s", route.method, route.path, route.permission, got.status, got.raw)
		}
		with := newRouter(e.service, principalFor(f, route.permission))
		if got := call(t, with, route.method, route.path, map[string]any{}); got.status == 401 || got.status == 403 || got.status >= 500 {
			t.Errorf("%s %s com %s: %d %s", route.method, route.path, route.permission, got.status, got.raw)
		}
	}
	if n := e.count(`SELECT count(*) FROM reconciliation_runs WHERE client_id = $1`, f.ClientID); n != 0 {
		t.Errorf("as chamadas inválidas criaram %d execução(ões)", n)
	}
}

// Contrato HTTP de ponta a ponta: iniciar execução, consultar, filtrar com cursor, decidir.
func TestHTTPContract(t *testing.T) {
	e := newEnv(t)
	f := dbtest.NewFixture(t, e.admin)
	g := dbtest.NewFixture(t, e.admin)
	router := newRouter(e.service, principalFor(f, allPermissions...))
	foreign := newRouter(e.service, principalFor(g, allPermissions...))

	exact := e.seedTx(f, txSeed{ExternalID: "HTTP-0001", Gross: "150.00", OccurredAt: day(10)})
	e.seedMov(f, movSeed{Amount: "150.00", OccurredAt: day(10), Document: str("HTTP-0001")})
	tx := e.seedTx(f, txSeed{Gross: "300.00", OccurredAt: day(11), Description: "PIX RECEBIDO CLIENTE GAMA"})
	movA := e.seedMov(f, movSeed{Amount: "300.00", OccurredAt: day(11), Description: "PIX RECEBIDO CLIENTE GAMA"})
	e.seedMov(f, movSeed{Amount: "300.00", OccurredAt: day(11), Description: "PIX RECEBIDO CLIENTE GAMA"})
	lone := e.seedTx(f, txSeed{Gross: "45.00", OccurredAt: day(12), Description: "Venda avulsa"})
	loneMov := e.seedMov(f, movSeed{Amount: "44.00", OccurredAt: day(20), Description: "DEPOSITO"})

	// --- Iniciar execução -------------------------------------------------------------------------
	bad := call(t, router, "POST", "/reconciliation/runs", map[string]any{"client_id": f.ClientID, "period_start": "2026-03-31", "period_end": "2026-03-01"})
	if bad.status != 422 || errorCodes(bad)["period_end"] != "before_period_start" {
		t.Fatalf("período invertido: %d %s", bad.status, bad.raw)
	}
	if got := call(t, router, "POST", "/reconciliation/runs", `{"client_id":`); got.status != 400 {
		t.Errorf("JSON inválido: %d", got.status)
	}
	if got := call(t, router, "POST", "/reconciliation/runs", map[string]any{"client_id": g.ClientID, "period_start": "2026-03-01", "period_end": "2026-03-31"}); got.status != 422 || errorCodes(got)["client_id"] != "not_found" {
		t.Errorf("cliente fora da carteira: %d %s", got.status, got.raw)
	}
	created := call(t, router, "POST", "/reconciliation/runs", map[string]any{"client_id": f.ClientID, "period_start": "2026-03-01", "period_end": "2026-03-31"})
	if created.status != 202 || created.body["status"] != "queued" || created.body["counts"] != nil ||
		created.body["engine_version"] != engine.Version || created.body["ruleset_version"] != engine.RulesetVersion {
		t.Fatalf("criação: %d %s", created.status, created.raw)
	}
	ruleset, _ := created.body["ruleset"].(map[string]any)
	if ruleset["amount_tolerance_absolute"] != "0.01" || ruleset["auto_match_confidence"] != "0.9" || len(ruleset["weights"].([]any)) != 13 {
		t.Errorf("o ruleset congelado deveria vir com tolerâncias em texto decimal e os 13 pesos: %v", ruleset)
	}
	runID := created.body["id"].(string)
	if err := e.service.Execute(ctxT(t), uuid.MustParse(runID)); err != nil {
		t.Fatal(err)
	}

	// --- Consultar execução -----------------------------------------------------------------------
	run := call(t, router, "GET", "/reconciliation/runs/"+runID, nil)
	counts, _ := run.body["counts"].(map[string]any)
	if run.status != 200 || run.body["status"] != "completed" || counts["auto_reconciled"] != float64(1) ||
		counts["awaiting_review"] != float64(3) || counts["unmatched"] != float64(2) || counts["items"] != float64(6) {
		t.Fatalf("execução concluída: %d %s", run.status, run.raw)
	}
	if got := call(t, foreign, "GET", "/reconciliation/runs/"+runID, nil); got.status != 404 {
		t.Errorf("execução de outro cliente: %d", got.status)
	}
	if got := call(t, router, "GET", "/reconciliation/runs/"+uuid.NewString(), nil); got.status != 404 {
		t.Errorf("execução inexistente: %d", got.status)
	}
	if got := call(t, router, "GET", "/reconciliation/runs/abc", nil); got.status != 400 {
		t.Errorf("identificador inválido: %d", got.status)
	}
	if got := call(t, router, "GET", "/reconciliation/runs?status=completed&client_id="+f.ClientID.String(), nil); got.status != 200 || len(data(got)) != 1 {
		t.Errorf("listagem de execuções: %d %s", got.status, got.raw)
	}
	if got := call(t, router, "GET", "/reconciliation/runs?status=acabou", nil); got.status != 422 || errorCodes(got)["status"] != "invalid_value" {
		t.Errorf("filtro inválido: %d %s", got.status, got.raw)
	}
	if got := call(t, foreign, "GET", "/reconciliation/runs/"+runID+"/items", nil); got.status != 404 {
		t.Errorf("resultados de execução de outro cliente: %d", got.status)
	}

	// --- Resultados com filtros e cursor ----------------------------------------------------------
	var seqs []float64
	path := "/reconciliation/runs/" + runID + "/items?limit=4"
	for pages := 0; ; pages++ {
		got := call(t, router, "GET", path, nil)
		if got.status != 200 {
			t.Fatalf("resultados: %d %s", got.status, got.raw)
		}
		for _, item := range data(got) {
			seqs = append(seqs, item["seq"].(float64))
		}
		page, _ := got.body["page"].(map[string]any)
		if page["has_more"] != true {
			break
		}
		if pages > 3 {
			t.Fatal("o cursor não avança")
		}
		path = "/reconciliation/runs/" + runID + "/items?limit=4&cursor=" + page["next_cursor"].(string)
	}
	if len(seqs) != 6 {
		t.Fatalf("paginação: %v", seqs)
	}
	for i, seq := range seqs {
		if seq != float64(i+1) {
			t.Errorf("os resultados de uma execução vêm na ordem do motor, sem repetir nem pular: %v", seqs)
			break
		}
	}
	if got := call(t, router, "GET", "/reconciliation/items?cursor=xyz", nil); got.status != 422 || errorCodes(got)["cursor"] != "invalid_cursor" {
		t.Errorf("cursor inválido: %d %s", got.status, got.raw)
	}
	if got := call(t, router, "GET", "/reconciliation/items?status=unmatched,auto_reconciled&currency=brl", nil); got.status != 200 || len(data(got)) != 3 {
		t.Errorf("filtro por estados: %d %s", got.status, got.raw)
	}
	if got := call(t, router, "GET", "/reconciliation/items?status=unmatched&status=nada", nil); got.status != 422 {
		t.Errorf("estado inválido: %d", got.status)
	}
	if got := call(t, router, "GET", "/reconciliation/items?match_type=exact&origin=engine&transaction_id="+exact.String(), nil); got.status != 200 || len(data(got)) != 1 {
		t.Errorf("filtro por tipo e transação: %d %s", got.status, got.raw)
	}
	if got := call(t, router, "GET", "/reconciliation/items?currency=USD", nil); got.status != 200 || len(data(got)) != 0 {
		t.Errorf("filtro por moeda sem resultado: %d %s", got.status, got.raw)
	}
	if got := call(t, foreign, "GET", "/reconciliation/items?client_id="+f.ClientID.String(), nil); got.status != 200 || len(data(got)) != 0 {
		t.Errorf("listagem pedindo cliente fora da carteira: %d %s", got.status, got.raw)
	}

	// --- Fila de revisão e detalhe ----------------------------------------------------------------
	queue := call(t, router, "GET", "/reconciliation/review-queue?transaction_id="+tx.String(), nil)
	if queue.status != 200 || len(data(queue)) != 1 || data(queue)[0]["status"] != "awaiting_review" || data(queue)[0]["candidate_count"] != float64(2) {
		t.Fatalf("fila de revisão: %d %s", queue.status, queue.raw)
	}
	if got := call(t, router, "GET", "/reconciliation/review-queue", nil); len(data(got)) != 3 {
		t.Errorf("a fila deveria ter os três resultados ambíguos: %d", len(data(got)))
	}
	itemID := data(queue)[0]["id"].(string)
	detail := call(t, router, "GET", "/reconciliation/items/"+itemID, nil)
	candidates, _ := detail.body["candidates"].([]any)
	if detail.status != 200 || len(candidates) != 2 || detail.body["justification"] == "" {
		t.Fatalf("detalhe: %d %s", detail.status, detail.raw)
	}
	first, _ := candidates[0].(map[string]any)
	explained, _ := first["criteria"].([]any)
	record, _ := first["record"].(map[string]any)
	if len(explained) != 13 || first["confidence"] != "1.0000" || record["amount"] != "300.000000" || record["kind"] != "movement" {
		t.Errorf("candidato com explicação por critério e dinheiro em texto decimal: %v", first)
	}
	if got := call(t, foreign, "GET", "/reconciliation/items/"+itemID, nil); got.status != 404 {
		t.Errorf("detalhe de outro cliente: %d", got.status)
	}
	// Nenhuma resposta carrega número de conta ou segredo: a conta aparece só pelo nome de exibição.
	for _, forbidden := range []string{"account_number", "branch", "password", "secret", "token"} {
		if strings.Contains(detail.raw, forbidden) {
			t.Errorf("a resposta do detalhe contém %q", forbidden)
		}
	}

	// --- Decisões ---------------------------------------------------------------------------------
	if got := call(t, router, "POST", "/reconciliation/items/"+itemID+"/approve", map[string]any{"justification": "  "}); got.status != 422 || errorCodes(got)["justification"] != "required" {
		t.Errorf("aprovação sem justificativa: %d %s", got.status, got.raw)
	}
	if got := call(t, router, "POST", "/reconciliation/items/"+itemID+"/approve", map[string]any{"justification": "Sem candidato."}); got.status != 422 || errorCodes(got)["candidate_id"] != "required" {
		t.Errorf("aprovação sem candidato: %d %s", got.status, got.raw)
	}
	if got := call(t, router, "POST", "/reconciliation/items/"+itemID+"/approve", map[string]any{"justification": "Candidato torto.", "candidate_id": "abc"}); got.status != 422 || errorCodes(got)["candidate_id"] != "invalid_uuid" {
		t.Errorf("candidato inválido: %d %s", got.status, got.raw)
	}
	if got := call(t, router, "POST", "/reconciliation/items/"+itemID+"/approve", map[string]any{"justification": "Candidato alheio.", "candidate_id": uuid.NewString()}); got.status != 422 || errorCodes(got)["candidate_id"] != "not_found" {
		t.Errorf("candidato inexistente: %d %s", got.status, got.raw)
	}
	if got := call(t, foreign, "POST", "/reconciliation/items/"+itemID+"/approve", map[string]any{"justification": "De fora do escopo.", "candidate_id": first["id"]}); got.status != 404 {
		t.Errorf("aprovação por outro cliente: %d", got.status)
	}
	approved := call(t, router, "POST", "/reconciliation/items/"+itemID+"/approve", map[string]any{"justification": "Comprovante confere.", "candidate_id": first["id"]})
	if approved.status != 200 || approved.body["origin"] != "manual" || approved.body["status"] != "reconciled_with_remarks" ||
		approved.body["previous_item_id"] != itemID {
		t.Fatalf("aprovação: %d %s", approved.status, approved.raw)
	}
	reviewer, _ := approved.body["reviewed_by"].(map[string]any)
	if reviewer["id"] != f.UserID.String() || approved.body["reviewed_at"] == nil {
		t.Errorf("aprovação sem autor ou instante: %v", reviewer)
	}
	if got := call(t, router, "POST", "/reconciliation/items/"+itemID+"/approve", map[string]any{"justification": "De novo.", "candidate_id": first["id"]}); got.status != 409 || !strings.HasSuffix(got.body["type"].(string), "/reconciliation_item_inactive") {
		t.Errorf("decisão sobre resultado encerrado: %d %s", got.status, got.raw)
	}
	newID := approved.body["id"].(string)
	if got := call(t, router, "POST", "/reconciliation/items/"+newID+"/reject", map[string]any{"justification": "Não está pendente."}); got.status != 409 || !strings.HasSuffix(got.body["type"].(string), "/reconciliation_not_pending") {
		t.Errorf("rejeitar o que não está pendente: %d %s", got.status, got.raw)
	}
	undone := call(t, router, "POST", "/reconciliation/items/"+newID+"/unmatch", map[string]any{"justification": "Associado ao crédito errado."})
	if undone.status != 200 || undone.body["active"] != false || undone.body["end_kind"] != "unmatched" {
		t.Fatalf("desassociação: %d %s", undone.status, undone.raw)
	}
	if got := call(t, router, "POST", "/reconciliation/items/"+newID+"/unmatch", map[string]any{"justification": "Associado ao crédito errado."}); got.status != 409 {
		t.Errorf("desassociar duas vezes: %d", got.status)
	}

	// --- Associação manual ------------------------------------------------------------------------
	if got := call(t, router, "POST", "/reconciliation/matches", map[string]any{"transaction_ids": []string{lone.String()}, "movement_ids": []string{}, "justification": "Sem movimentação."}); got.status != 422 || errorCodes(got)["movement_ids"] != "required" {
		t.Errorf("associação manual incompleta: %d %s", got.status, got.raw)
	}
	manual := call(t, router, "POST", "/reconciliation/matches", map[string]any{
		"transaction_ids": []string{lone.String()}, "movement_ids": []string{loneMov.String()},
		"justification": "Cliente pagou com desconto combinado por telefone."})
	if manual.status != 201 || manual.body["status"] != "divergent" || manual.body["amount_difference"] != "-1.000000" ||
		manual.body["match_type"] != "manual" || manual.body["cardinality"] != "1:1" {
		t.Fatalf("associação manual: %d %s", manual.status, manual.raw)
	}
	if got := call(t, foreign, "POST", "/reconciliation/matches", map[string]any{"transaction_ids": []string{tx.String()},
		"movement_ids": []string{movA.String()}, "justification": "De fora do escopo."}); got.status != 422 || errorCodes(got)["transaction_ids"] != "not_found" {
		t.Errorf("associação manual por outro cliente: %d %s", got.status, got.raw)
	}

	// --- Candidatos, histórico e resumo -----------------------------------------------------------
	live := call(t, router, "GET", "/reconciliation/records/transactions/"+tx.String()+"/candidates", nil)
	liveList, _ := live.body["candidates"].([]any)
	if live.status != 200 || len(liveList) != 2 || live.body["ruleset_version"] != engine.RulesetVersion {
		t.Fatalf("candidatos ao vivo: %d %s", live.status, live.raw)
	}
	rejectedCount := 0
	for _, raw := range liveList {
		if c, _ := raw.(map[string]any); c["rejected"] == true {
			rejectedCount++
		}
	}
	if rejectedCount != 1 {
		t.Errorf("o par desassociado deveria aparecer como rejeitado: %d", rejectedCount)
	}
	if got := call(t, router, "GET", "/reconciliation/records/contas/"+tx.String()+"/candidates", nil); got.status != 404 {
		t.Errorf("tipo de registro inexistente: %d", got.status)
	}
	if got := call(t, foreign, "GET", "/reconciliation/records/transactions/"+tx.String()+"/candidates", nil); got.status != 404 {
		t.Errorf("candidatos de outro cliente: %d", got.status)
	}
	history := call(t, router, "GET", "/reconciliation/records/transactions/"+tx.String()+"/history", nil)
	past, _ := history.body["items"].([]any)
	if history.status != 200 || len(past) != 2 {
		t.Fatalf("histórico: %d %s", history.status, history.raw)
	}
	latest, _ := past[0].(map[string]any)
	events, _ := latest["events"].([]any)
	if latest["id"] != newID || len(events) != 2 {
		t.Errorf("o histórico deveria começar pela associação aprovada e desfeita, com os dois eventos: %v", latest["id"])
	}
	if got := call(t, foreign, "GET", "/reconciliation/records/transactions/"+tx.String()+"/history", nil); got.status != 404 {
		t.Errorf("histórico de outro cliente: %d", got.status)
	}
	summary := call(t, router, "GET", "/reconciliation/summary?date_from=2026-03-01&date_to=2026-03-31", nil)
	rows, _ := summary.body["transactions"].([]any)
	if summary.status != 200 || len(rows) != 3 {
		t.Fatalf("resumo: %d %s", summary.status, summary.raw)
	}
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		if row["currency"] != "BRL" {
			t.Errorf("linha do resumo sem moeda: %v", row)
		}
		if _, isText := row["amount"].(string); !isText {
			t.Errorf("dinheiro no resumo deve ser texto decimal: %v", row["amount"])
		}
	}
	if got := call(t, router, "GET", "/reconciliation/summary?date_from=2026-03-31&date_to=2026-03-01", nil); got.status != 422 {
		t.Errorf("período invertido no resumo: %d", got.status)
	}
	if got := call(t, router, "GET", "/reconciliation/summary?date_from=31/03/2026", nil); got.status != 422 || errorCodes(got)["date_from"] != "invalid_date" {
		t.Errorf("data inválida no resumo: %d %s", got.status, got.raw)
	}
}
