package ai

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

var allPermissions = []string{"ai.read", "ai.use", "ai.review", "ai.consent", "documents.write", "reconciliation.match"}

// TestUnavailableWithoutProvider: sem chave configurada, nada é simulado, gravado nem enfileirado.
func TestUnavailableWithoutProvider(t *testing.T) {
	e := newEnv(t)
	fx := e.fx
	txID := e.seedTx(fx, txSeed{Gross: "100.00", Description: "VENDA BALCAO"})
	svc := e.service(NewAnthropic(AnthropicOptions{APIKey: ""}))
	if svc.Available(context.Background()) {
		t.Fatal("serviço sem chave não pode se dizer disponível")
	}
	router := e.router(svc, principalOf(fx, allPermissions...))

	status := call(t, router, http.MethodGet, "/ai/status", nil).expect(t, "estado", http.StatusOK, "")
	if status.body["available"] != false || status.body["reason"] != "Indisponível: provedor de IA não configurado." ||
		status.body["provider"] != nil || status.body["model"] != nil {
		t.Fatalf("estado sem provedor inesperado: %s", status.raw)
	}
	if purposes, _ := status.body["purposes"].([]any); len(purposes) != 8 {
		t.Fatalf("as oito finalidades deveriam ser listadas mesmo sem provedor: %d", len(purposes))
	}

	id := uuid.NewString()
	res := call(t, router, http.MethodPost, "/ai/analyses",
		map[string]any{"purpose": PurposeTransactionClassification, "entity_id": txID}).
		expect(t, "POST /ai/analyses", http.StatusServiceUnavailable, "ai_unavailable")
	if !strings.Contains(res.raw, "provedor de IA não configurado") {
		t.Fatalf("o pedido de análise precisa dizer por que está indisponível: %s", res.raw)
	}

	for _, route := range []struct {
		path   string
		status int
	}{
		{"/ai/consents", http.StatusOK},
		{"/ai/analyses", http.StatusOK},
		{"/ai/analyses/" + id, http.StatusNotFound},
		{"/ai/proposals", http.StatusOK},
		{"/ai/proposals/" + id, http.StatusNotFound},
		{"/ai/usage", http.StatusOK},
	} {
		call(t, router, http.MethodGet, route.path, nil).expect(t, "GET "+route.path, route.status, "")
	}
	call(t, router, http.MethodPost, "/ai/consents/"+id+"/revoke", map[string]any{"reason": "Pedido do titular."}).
		expect(t, "revogação inexistente", http.StatusNotFound, "")
	for _, path := range []string{"/ai/proposals/" + id + "/accept", "/ai/proposals/" + id + "/reject"} {
		call(t, router, http.MethodPost, path, map[string]any{"justification": "Revisado."}).
			expect(t, "decisão inexistente", http.StatusNotFound, "")
	}

	if e.emu.count() != 0 || e.queue.size() != 0 {
		t.Fatalf("sem provedor houve %d chamada(s) e %d tarefa(s)", e.emu.count(), e.queue.size())
	}
	for _, table := range []string{"ai_consents", "ai_runs", "ai_proposals"} {
		if n := e.count(`SELECT count(*) FROM `+table+` WHERE client_id = $1`, fx.ClientID); n != 0 {
			t.Fatalf("sem provedor foi gravado registro em %s", table)
		}
	}

	// Tarefa que sobrou na fila de quando havia provedor: encerra a análise como falha, sem envio.
	e.consent(fx, PurposeTransactionClassification)
	req, _ := classification(txID)
	run := e.request(fx, req)
	if err := svc.HandleJob(ctxT(t), e.queue.payloadOf(run.ID), 1, 3); err != nil {
		t.Fatal(err)
	}
	if got := e.detail(fx, run.ID); got.Status != StatusFailed || deref(got.FailureCode) != failureUnavailable || e.emu.count() != 0 {
		t.Fatalf("tarefa sem provedor: %s %s, %d chamada(s)", got.Status, deref(got.FailureCode), e.emu.count())
	}
}

// TestConsentAndReadsSurviveMissingKey: sem chave configurada, a revogação de consentimento é
// registrada e as leituras respondem 200.
func TestConsentAndReadsSurviveMissingKey(t *testing.T) {
	e := newEnv(t)
	fx := e.fx
	txID := e.seedTx(fx, txSeed{Gross: "100.00", Description: "VENDA BALCAO"})
	granted := e.consent(fx, PurposeTransactionClassification)
	req, good := classification(txID)
	e.emu.answer(func(emuRequest) string { return good })
	run := e.analyse(fx, req)
	proposal := e.proposal(fx, run)

	svc := e.service(NewAnthropic(AnthropicOptions{APIKey: ""}))
	if svc.Available(context.Background()) {
		t.Fatal("serviço sem chave não pode se dizer disponível")
	}
	router := e.router(svc, principalOf(fx, allPermissions...))
	calls := e.emu.count()

	revoked := call(t, router, http.MethodPost, "/ai/consents/"+granted.ID.String()+"/revoke",
		map[string]any{"reason": "O titular pediu a revogação por escrito em 20/12/2026."}).
		expect(t, "revogação sem chave", http.StatusOK, "")
	if revoked.body["active"] != false || revoked.body["revoked_at"] == nil {
		t.Fatalf("a revogação deveria estar registrada: %s", revoked.raw)
	}
	if n := e.count(`SELECT count(*) FROM ai_consents WHERE id = $1 AND revoked_at IS NOT NULL`, granted.ID); n != 1 {
		t.Fatal("a revogação não foi gravada no banco")
	}
	if n := e.count(`SELECT count(*) FROM activity_logs WHERE action = 'ai.consent_revoked' AND entity_id = $1`,
		granted.ID.String()); n != 1 {
		t.Fatal("a revogação sem provedor precisa deixar trilha")
	}

	call(t, router, http.MethodPost, "/ai/consents", map[string]any{"client_id": fx.ClientID,
		"purpose": PurposeTransactionClassification, "term_version": ConsentTermVersion,
		"evidence_note": "Novo termo assinado em 21/12/2026."}).
		expect(t, "novo consentimento sem chave", http.StatusCreated, "")

	for _, path := range []string{"/ai/consents", "/ai/analyses", "/ai/analyses/" + run.ID.String(), "/ai/proposals",
		"/ai/proposals/" + proposal.ID.String(), "/ai/usage"} {
		call(t, router, http.MethodGet, path, nil).expect(t, "GET "+path+" sem chave", http.StatusOK, "")
	}

	usage := call(t, router, http.MethodGet, "/ai/usage", nil)
	if rows, _ := usage.body["rows"].([]any); len(rows) != 1 {
		t.Fatalf("o uso do mês deveria continuar legível sem chave: %s", usage.raw)
	}
	detail := call(t, router, http.MethodGet, "/ai/analyses/"+run.ID.String(), nil)
	if detail.body["status"] != StatusSucceeded {
		t.Fatalf("o histórico da análise deveria continuar legível sem chave: %.300s", detail.raw)
	}

	decided := call(t, router, http.MethodPost, "/ai/proposals/"+proposal.ID.String()+"/reject",
		map[string]any{"justification": "Revisado por uma pessoa; a proposta não se sustenta."}).
		expect(t, "rejeição sem chave", http.StatusOK, "")
	if decided.body["status"] != ProposalRejected {
		t.Fatalf("a rejeição deveria ter sido registrada: %.300s", decided.raw)
	}

	if e.emu.count() != calls {
		t.Fatalf("sem chave nenhuma rota pode chamar o provedor: %d chamada(s) novas", e.emu.count()-calls)
	}
}

// TestHTTPFlowAndPermissions percorre as rotas com provedor emulado e confere as permissões.
func TestHTTPFlowAndPermissions(t *testing.T) {
	e := newEnv(t)
	fx := e.fx
	txID := e.seedTx(fx, txSeed{Gross: "100.00", Description: "VENDA BALCAO"})
	req, good := classification(txID)
	_ = req
	e.emu.answer(func(emuRequest) string { return good })
	full := e.router(e.svc, principalOf(fx, allPermissions...))
	viewer := e.router(e.svc, principalOf(fx, "ai.read"))
	analyst := e.router(e.svc, principalOf(fx, "ai.read", "ai.use", "ai.review"))
	anonymous := e.router(e.svc, nil)

	call(t, anonymous, http.MethodGet, "/ai/status", nil).expect(t, "sem sessão", http.StatusUnauthorized, "")
	call(t, e.router(e.svc, principalOf(fx)), http.MethodGet, "/ai/status", nil).expect(t, "sem ai.read", http.StatusForbidden, "")

	status := call(t, viewer, http.MethodGet, "/ai/status", nil).expect(t, "estado", http.StatusOK, "")
	if status.body["available"] != true || status.body["provider"] != "anthropic" || status.body["model"] != testModel ||
		status.body["consent_term_version"] != ConsentTermVersion {
		t.Fatalf("estado inesperado: %.300s", status.raw)
	}
	consentBody := map[string]any{"client_id": fx.ClientID, "purpose": PurposeTransactionClassification,
		"term_version": ConsentTermVersion, "evidence_note": "Termo assinado em 10/12/2026."}
	analysisBody := map[string]any{"purpose": PurposeTransactionClassification, "entity_id": txID}

	// Quem só lê não registra consentimento, não pede análise e não decide.
	call(t, viewer, http.MethodPost, "/ai/consents", consentBody).expect(t, "consentimento sem permissão", http.StatusForbidden, "")
	call(t, analyst, http.MethodPost, "/ai/consents", consentBody).expect(t, "analista registrando consentimento", http.StatusForbidden, "")
	call(t, viewer, http.MethodPost, "/ai/analyses", analysisBody).expect(t, "análise sem permissão", http.StatusForbidden, "")

	call(t, full, http.MethodPost, "/ai/analyses", analysisBody).expect(t, "análise sem consentimento", http.StatusConflict, "ai_consent_required")
	consent := call(t, full, http.MethodPost, "/ai/consents", consentBody).expect(t, "consentimento", http.StatusCreated, "")
	if consent.body["active"] != true || consent.body["term_text"] == "" {
		t.Fatalf("consentimento inesperado: %.300s", consent.raw)
	}
	call(t, full, http.MethodPost, "/ai/consents", map[string]any{"client_id": fx.ClientID, "purpose": "x",
		"term_version": ConsentTermVersion, "evidence_note": "y"}).expect(t, "finalidade inválida", http.StatusUnprocessableEntity, "")
	list := call(t, viewer, http.MethodGet, "/ai/consents?client_id="+fx.ClientID.String(), nil).expect(t, "lista de consentimentos", http.StatusOK, "")
	if data, _ := list.body["data"].([]any); len(data) != 1 {
		t.Fatalf("lista de consentimentos: %.300s", list.raw)
	}

	created := call(t, analyst, http.MethodPost, "/ai/analyses", analysisBody).expect(t, "pedido de análise", http.StatusAccepted, "")
	runID, _ := created.body["id"].(string)
	if created.body["status"] != StatusQueued || runID == "" || e.emu.count() != 0 {
		t.Fatalf("o pedido responde 202 com a análise na fila, sem chamar o provedor: %.300s", created.raw)
	}
	if err := e.svc.HandleJob(ctxT(t), e.queue.payloadOf(uuid.MustParse(runID)), 1, 3); err != nil {
		t.Fatal(err)
	}
	detail := call(t, viewer, http.MethodGet, "/ai/analyses/"+runID, nil).expect(t, "detalhe da análise", http.StatusOK, "")
	proposalID, _ := detail.body["proposal_id"].(string)
	if detail.body["status"] != StatusSucceeded || proposalID == "" || detail.body["sent_payload"] == nil {
		t.Fatalf("detalhe da análise: %.300s", detail.raw)
	}
	runs := call(t, viewer, http.MethodGet, "/ai/analyses?status=succeeded&limit=1", nil).expect(t, "histórico", http.StatusOK, "")
	if data, _ := runs.body["data"].([]any); len(data) != 1 {
		t.Fatalf("histórico: %.300s", runs.raw)
	}
	call(t, viewer, http.MethodGet, "/ai/analyses?cursor=xyz", nil).expect(t, "cursor inválido", http.StatusUnprocessableEntity, "")
	call(t, viewer, http.MethodGet, "/ai/proposals?client_id=abc", nil).expect(t, "filtro inválido", http.StatusUnprocessableEntity, "")

	queue := call(t, viewer, http.MethodGet, "/ai/proposals?status=proposed&entity_type=transaction&entity_id="+txID.String(), nil).
		expect(t, "fila de propostas", http.StatusOK, "")
	data, _ := queue.body["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("fila de propostas: %.300s", queue.raw)
	}
	output, _ := data[0].(map[string]any)["output"].(map[string]any)
	for _, block := range []string{"origin", "evidence", "criteria", "confidence", "limitations"} {
		if output[block] == nil {
			t.Fatalf("a proposta listada não traz o bloco %s", block)
		}
	}
	call(t, viewer, http.MethodPost, "/ai/proposals/"+proposalID+"/accept", map[string]any{"justification": "ok"}).
		expect(t, "decisão sem ai.review", http.StatusForbidden, "")
	call(t, analyst, http.MethodPost, "/ai/proposals/"+proposalID+"/accept", map[string]any{"justification": ""}).
		expect(t, "decisão sem justificativa", http.StatusUnprocessableEntity, "")
	accepted := call(t, analyst, http.MethodPost, "/ai/proposals/"+proposalID+"/accept",
		map[string]any{"justification": "Classificação coerente com a descrição."}).expect(t, "aceitação", http.StatusOK, "")
	if accepted.body["status"] != ProposalAccepted {
		t.Fatalf("aceitação: %.300s", accepted.raw)
	}
	call(t, analyst, http.MethodPost, "/ai/proposals/"+proposalID+"/reject", map[string]any{"justification": "Mudei."}).
		expect(t, "segunda decisão", http.StatusConflict, "ai_proposal_decided")
	call(t, viewer, http.MethodGet, "/ai/proposals/"+uuid.NewString(), nil).expect(t, "proposta inexistente", http.StatusNotFound, "")
	call(t, viewer, http.MethodGet, "/ai/proposals/nao-e-uuid", nil).expect(t, "identificador inválido", http.StatusBadRequest, "")
	// A classificação aceita não mexe na transação.
	if got := e.text(`SELECT kind FROM transactions WHERE id = $1`, txID); got != "sale" {
		t.Fatalf("aceitar a proposta alterou a transação: %s", got)
	}

	usage := call(t, viewer, http.MethodGet, "/ai/usage", nil).expect(t, "uso", http.StatusOK, "")
	if rows, _ := usage.body["rows"].([]any); len(rows) != 1 {
		t.Fatalf("uso: %.300s", usage.raw)
	}
	consentID, _ := consent.body["id"].(string)
	call(t, analyst, http.MethodPost, "/ai/consents/"+consentID+"/revoke", map[string]any{"reason": "x"}).
		expect(t, "revogação sem permissão", http.StatusForbidden, "")
	call(t, full, http.MethodPost, "/ai/consents/"+consentID+"/revoke", map[string]any{"reason": ""}).
		expect(t, "revogação sem motivo", http.StatusUnprocessableEntity, "")
	revoked := call(t, full, http.MethodPost, "/ai/consents/"+consentID+"/revoke", map[string]any{"reason": "Pedido do cliente."}).
		expect(t, "revogação", http.StatusOK, "")
	if revoked.body["active"] != false {
		t.Fatalf("revogação: %.300s", revoked.raw)
	}
	call(t, full, http.MethodPost, "/ai/analyses", analysisBody).expect(t, "análise depois da revogação", http.StatusConflict, "ai_consent_required")
}

// TestAPIKeyNeverLeaks: a chave não aparece em resposta da API, em erro, na análise gravada nem na
// trilha — nem quando o próprio provedor a devolve numa mensagem de erro.
func TestAPIKeyNeverLeaks(t *testing.T) {
	e := newEnv(t)
	fx := e.fx
	txID := e.seedTx(fx, txSeed{Gross: "100.00", Description: "VENDA BALCAO"})
	e.consent(fx, PurposeTransactionClassification)
	req, good := classification(txID)
	router := e.router(e.svc, principalOf(fx, allPermissions...))
	var seen []string

	// 1) Sucesso; 2) erro definitivo em que o provedor ecoa a chave; 3) erro de transporte.
	e.emu.answer(func(emuRequest) string { return good })
	ok := e.analyse(fx, req)
	e.emu.on(func(int, emuRequest) emuReply {
		return apiError(http.StatusUnauthorized, "authentication_error", "invalid x-api-key: "+testKey)
	})
	denied := e.analyse(fx, req)
	if denied.Status != StatusFailed || !strings.Contains(deref(denied.FailureReason), "[redigido]") {
		t.Fatalf("o erro do provedor deveria estar registrado com a chave redigida: %s", deref(denied.FailureReason))
	}
	e.emu.server.CloseClientConnections()
	e.emu.on(func(int, emuRequest) emuReply { return emuReply{Status: http.StatusOK, Body: testKey} })
	odd := e.analyse(fx, req)
	seen = append(seen, deref(ok.FailureReason), deref(denied.FailureReason), deref(odd.FailureReason))

	for _, path := range []string{"/ai/status", "/ai/consents", "/ai/analyses", "/ai/analyses/" + ok.ID.String(),
		"/ai/analyses/" + denied.ID.String(), "/ai/analyses/" + odd.ID.String(), "/ai/proposals",
		"/ai/proposals/" + ok.ProposalID.String(), "/ai/usage"} {
		seen = append(seen, call(t, router, http.MethodGet, path, nil).expect(t, path, http.StatusOK, "").raw)
	}
	seen = append(seen,
		e.text(`SELECT string_agg(r::text, ' ') FROM ai_runs r WHERE client_id = $1`, fx.ClientID),
		e.text(`SELECT string_agg(p::text, ' ') FROM ai_proposals p WHERE client_id = $1`, fx.ClientID),
		e.text(`SELECT string_agg(l::text, ' ') FROM activity_logs l WHERE client_id = $1`, fx.ClientID),
		e.text(`SELECT string_agg(n::text, ' ') FROM notifications n WHERE client_id = $1`, fx.ClientID),
		e.text(`SELECT string_agg(c::text, ' ') FROM ai_consents c WHERE client_id = $1`, fx.ClientID))
	for i, text := range seen {
		if strings.Contains(text, testKey) || strings.Contains(text, "CHAVE-FICTICIA") {
			t.Fatalf("a chave de API apareceu no item %d: %.300s", i, text)
		}
		if strings.Contains(strings.ToLower(text), "x-api-key\":") {
			t.Fatalf("o cabeçalho da chave apareceu no item %d", i)
		}
	}
	if e.emu.count() != 3 {
		t.Fatalf("esperava 3 chamadas ao emulador, houve %d", e.emu.count())
	}
}
