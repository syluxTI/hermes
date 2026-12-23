package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

func classification(txID uuid.UUID) (AnalysisRequest, string) {
	ref := "transaction:" + txID.String()
	return AnalysisRequest{Purpose: PurposeTransactionClassification, EntityID: txID.String()},
		answerJSON([]string{ref}, map[string]any{"transaction_ref": ref, "proposed_kind": "sale",
			"proposed_category": "Venda", "rationale": "Descrição."})
}

// TestAnthropicClientFollowsMessagesContract confere o que o cliente envia: caminho, cabeçalhos,
// corpo com saída estruturada, sem ferramentas e sem parâmetros de amostragem.
func TestAnthropicClientFollowsMessagesContract(t *testing.T) {
	emu := newEmulator(t)
	emu.on(func(int, emuRequest) emuReply { return message(`{"ok":true}`, "end_turn", 12, 34) })
	provider := NewAnthropic(AnthropicOptions{APIKey: testKey, BaseURL: emu.server.URL})
	if provider.Name() != "anthropic" {
		t.Fatalf("nome do provedor: %s", provider.Name())
	}
	schema := json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`)
	out, err := provider.Complete(context.Background(), ProviderRequest{Model: testModel, MaxTokens: 4096,
		System: "instruções", User: "conteúdo", Schema: schema})
	if err != nil {
		t.Fatalf("chamada: %v", err)
	}
	if out.Text != `{"ok":true}` || out.StopReason != "end_turn" || out.InputTokens != 12 || out.OutputTokens != 34 ||
		out.Calls != 1 || out.MessageID != "msg_teste" || !strings.HasPrefix(out.RequestID, "req_teste_") {
		t.Fatalf("resposta lida de forma inesperada: %+v", out)
	}
	sent := emu.last()
	if sent.Header.Get("x-api-key") != testKey || sent.Header.Get("anthropic-version") != "2026-10-21" ||
		sent.Header.Get("content-type") != "application/json" {
		t.Fatalf("cabeçalhos fora do contrato: %v", sent.Header)
	}
	if sent.Header.Get("authorization") != "" || sent.Header.Get("anthropic-beta") != "" {
		t.Fatal("o cliente não deveria enviar authorization nem cabeçalho beta")
	}
	if sent.Body.Model != testModel || sent.Body.MaxTokens != 4096 || sent.Body.System != "instruções" ||
		len(sent.Body.Messages) != 1 || sent.Body.Messages[0].Role != "user" || sent.Body.Messages[0].Content != "conteúdo" ||
		sent.Body.OutputConfig.Format.Type != "json_schema" || string(sent.Body.OutputConfig.Format.Schema) != string(schema) {
		t.Fatalf("corpo fora do contrato: %s", sent.Raw)
	}
	allowed := map[string]bool{"model": true, "max_tokens": true, "system": true, "messages": true, "output_config": true}
	for key := range sent.Keys {
		if !allowed[key] {
			t.Fatalf("campo %q enviado: o corpo só leva model, max_tokens, system, messages e output_config", key)
		}
	}
	if strings.Contains(string(out.SentBody), testKey) || strings.Contains(string(out.Raw), testKey) {
		t.Fatal("a chave aparece no corpo guardado")
	}
	if NewAnthropic(AnthropicOptions{}) != nil || NewAnthropic(AnthropicOptions{APIKey: "   "}) != nil {
		t.Fatal("sem chave não pode existir provedor")
	}
}

// TestAnthropicClientRetriesOnlyTransientErrors: 429, 5xx e 529 são repetidos com recuo; 400, 401,
// 403, 404, 413 e o teto de gasto não são.
func TestAnthropicClientRetriesOnlyTransientErrors(t *testing.T) {
	newClient := func(emu *emulator) Provider {
		return NewAnthropic(AnthropicOptions{APIKey: testKey, BaseURL: emu.server.URL, MaxRetries: 2, RetryBackoff: 20 * time.Millisecond})
	}
	req := ProviderRequest{Model: testModel, MaxTokens: 100, System: "s", User: "u", Schema: json.RawMessage(`{"type":"object"}`)}

	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, 529, http.StatusGatewayTimeout} {
		emu := newEmulator(t)
		emu.on(func(n int, _ emuRequest) emuReply {
			if n < 3 {
				return apiError(status, "overloaded_error", "tente de novo")
			}
			return message("{}", "end_turn", 1, 1)
		})
		started := time.Now()
		out, err := newClient(emu).Complete(context.Background(), req)
		if err != nil || out.Calls != 3 || emu.count() != 3 {
			t.Fatalf("status %d: esperava sucesso na terceira tentativa: %v, %d requisição(ões)", status, err, emu.count())
		}
		// Recuo exponencial: 20 ms e depois 40 ms.
		if elapsed := time.Since(started); elapsed < 55*time.Millisecond {
			t.Fatalf("status %d: repetiu sem recuo (%s)", status, elapsed)
		}
	}

	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden,
		http.StatusNotFound, http.StatusRequestEntityTooLarge} {
		emu := newEmulator(t)
		emu.on(func(int, emuRequest) emuReply { return apiError(status, "invalid_request_error", "definitivo") })
		_, err := newClient(emu).Complete(context.Background(), req)
		var perr *ProviderError
		if !errors.As(err, &perr) || perr.Transient || perr.Status != status || emu.count() != 1 || perr.Calls != 1 {
			t.Fatalf("status %d: erro definitivo não pode ser repetido: %v, %d requisição(ões)", status, err, emu.count())
		}
	}

	// Transitório até o fim: o erro volta marcado como transitório, depois de 1 + 2 tentativas.
	emu := newEmulator(t)
	emu.on(func(int, emuRequest) emuReply { return apiError(529, "overloaded_error", "sobrecarga") })
	_, err := newClient(emu).Complete(context.Background(), req)
	var perr *ProviderError
	if !errors.As(err, &perr) || !perr.Transient || emu.count() != 3 || perr.Calls != 3 {
		t.Fatalf("esperava erro transitório depois de 3 requisições: %v, %d", err, emu.count())
	}

	// Teto de gasto do mês: 429 que não adianta repetir.
	emu = newEmulator(t)
	emu.on(func(int, emuRequest) emuReply {
		return emuReply{Status: http.StatusTooManyRequests, Body: `{"type":"error","error":{"type":"rate_limit_error",
			"message":"limite de gasto atingido","details":{"error_code":"enforced_spend_limit_reached"}}}`}
	})
	_, err = newClient(emu).Complete(context.Background(), req)
	if !errors.As(err, &perr) || perr.Transient || emu.count() != 1 || perr.Code != "enforced_spend_limit_reached" {
		t.Fatalf("teto de gasto não pode ser repetido: %v, %d requisição(ões)", err, emu.count())
	}

	// O provedor manda não repetir: a palavra dele prevalece sobre o status.
	emu = newEmulator(t)
	emu.on(func(int, emuRequest) emuReply {
		reply := apiError(http.StatusInternalServerError, "api_error", "não repita")
		reply.Headers = map[string]string{"x-should-retry": "false"}
		return reply
	})
	if _, err = newClient(emu).Complete(context.Background(), req); emu.count() != 1 || err == nil {
		t.Fatalf("x-should-retry: false deveria impedir a repetição: %d requisição(ões)", emu.count())
	}

	// retry-after é respeitado.
	emu = newEmulator(t)
	emu.on(func(n int, _ emuRequest) emuReply {
		if n == 1 {
			reply := apiError(http.StatusTooManyRequests, "rate_limit_error", "aguarde")
			reply.Headers = map[string]string{"retry-after": "1"}
			return reply
		}
		return message("{}", "end_turn", 1, 1)
	})
	started := time.Now()
	if _, err = newClient(emu).Complete(context.Background(), req); err != nil || time.Since(started) < 900*time.Millisecond {
		t.Fatalf("retry-after de 1 s não foi respeitado: %v em %s", err, time.Since(started))
	}

	// Resposta 200 fora do contrato não é aproveitada.
	emu = newEmulator(t)
	emu.on(func(int, emuRequest) emuReply { return emuReply{Status: http.StatusOK, Body: `<html>proxy</html>`} })
	if _, err = newClient(emu).Complete(context.Background(), req); !errors.As(err, &perr) || perr.Type != "unreadable_response" {
		t.Fatalf("resposta fora do contrato deveria ser erro: %v", err)
	}
}

// TestJobRetriesTransientProviderErrorThroughQueue: falha transitória devolve a análise à fila e pede
// nova tentativa; na última tentativa a análise é encerrada como falha. Erro definitivo não repete.
func TestJobRetriesTransientProviderErrorThroughQueue(t *testing.T) {
	e := newEnv(t)
	fx := e.fx
	txID := e.seedTx(fx, txSeed{Gross: "100.00", Description: "VENDA BALCAO"})
	e.consent(fx, PurposeTransactionClassification)
	req, good := classification(txID)

	e.emu.on(func(n int, _ emuRequest) emuReply {
		if n == 1 {
			return apiError(529, "overloaded_error", "sobrecarga")
		}
		return message(good, "end_turn", 1000, 500)
	})
	run := e.request(fx, req)
	if err := e.job(run, 1); err == nil {
		t.Fatal("falha transitória com tentativas restantes deveria pedir nova tentativa à fila")
	}
	waiting := e.detail(fx, run.ID)
	if waiting.Status != StatusQueued || waiting.ProviderCalls != 1 || waiting.FinishedAt != nil {
		t.Fatalf("a análise deveria ter voltado para a fila: %+v", waiting.Run)
	}
	if err := e.job(run, 2); err != nil {
		t.Fatalf("segunda tentativa: %v", err)
	}
	done := e.detail(fx, run.ID)
	if done.Status != StatusSucceeded || done.ProviderCalls != 2 || e.emu.count() != 2 {
		t.Fatalf("esperava sucesso na segunda tentativa com 2 chamadas: %+v (%d)", done.Run, e.emu.count())
	}
	// Tarefa repetida depois do fim não chama o provedor de novo.
	if err := e.job(run, 3); err != nil || e.emu.count() != 2 {
		t.Fatalf("tarefa repetida refez a chamada: %v, %d", err, e.emu.count())
	}

	// Transitório até a última tentativa: falha definitiva, sem pedir mais tentativas.
	e.emu.on(func(int, emuRequest) emuReply {
		return apiError(http.StatusInternalServerError, "api_error", "erro interno")
	})
	run = e.request(fx, req)
	if err := e.job(run, 1); err == nil {
		t.Fatal("primeira tentativa deveria pedir repetição")
	}
	if err := e.job(run, maxJobAttempts); err != nil {
		t.Fatalf("na última tentativa a tarefa encerra a análise em vez de pedir repetição: %v", err)
	}
	failed := e.detail(fx, run.ID)
	if failed.Status != StatusFailed || deref(failed.FailureCode) != failureProvider || failed.ProviderCalls != 2 {
		t.Fatalf("esperava falha definitiva: %+v", failed.Run)
	}

	// Erro definitivo do provedor: uma chamada, nenhuma repetição.
	before := e.emu.count()
	e.emu.on(func(int, emuRequest) emuReply {
		return apiError(http.StatusBadRequest, "invalid_request_error", "inválido")
	})
	run = e.request(fx, req)
	if err := e.job(run, 1); err != nil {
		t.Fatalf("erro definitivo não deve pedir nova tentativa: %v", err)
	}
	if got := e.detail(fx, run.ID); got.Status != StatusFailed || e.emu.count() != before+1 {
		t.Fatalf("erro 400: status %s, %d chamada(s)", got.Status, e.emu.count()-before)
	}
}

// TestGracefulShutdownKeepsAnalysisQueued: cancelamento por desligamento é transitório — a análise
// volta para a fila, mesmo na última tentativa, e a reexecução vai até o fim.
func TestGracefulShutdownKeepsAnalysisQueued(t *testing.T) {
	e := newEnv(t)
	fx := e.fx
	txID := e.seedTx(fx, txSeed{Gross: "100.00", Description: "VENDA BALCAO"})
	e.consent(fx, PurposeTransactionClassification)
	req, good := classification(txID)
	e.emu.on(func(int, emuRequest) emuReply {
		reply := message(good, "end_turn", 1000, 500)
		reply.Delay = 5 * time.Second
		return reply
	})
	run := e.request(fx, req)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	err := e.svc.HandleJob(ctx, e.queue.payloadOf(run.ID), maxJobAttempts, maxJobAttempts)
	cancel()
	if err == nil {
		t.Fatal("desligamento durante a chamada deveria pedir nova tentativa à fila")
	}
	waiting := e.detail(fx, run.ID)
	if waiting.Status != StatusQueued || waiting.FinishedAt != nil || waiting.FailureCode != nil {
		t.Fatalf("desligamento não pode encerrar a análise como falha definitiva: %+v", waiting.Run)
	}

	e.emu.answer(func(emuRequest) string { return good })
	if err := e.job(run, 1); err != nil {
		t.Fatalf("reexecução depois do restart: %v", err)
	}
	if done := e.detail(fx, run.ID); done.Status != StatusSucceeded || done.ProposalID == nil {
		t.Fatalf("depois do restart a análise deveria ir até o fim: %+v", done.Run)
	}
}

// TestRequestTimeoutIsEnforced: a chamada é abandonada no tempo limite configurado e tratada como
// falha transitória.
func TestRequestTimeoutIsEnforced(t *testing.T) {
	e := newEnv(t)
	fx := e.fx
	txID := e.seedTx(fx, txSeed{Gross: "100.00", Description: "VENDA BALCAO"})
	e.consent(fx, PurposeTransactionClassification)
	req, good := classification(txID)
	e.settings.set(KeyRequestTimeout, "1")
	e.emu.on(func(int, emuRequest) emuReply {
		reply := message(good, "end_turn", 1, 1)
		reply.Delay = 5 * time.Second
		return reply
	})
	run := e.request(fx, req)
	started := time.Now()
	err := e.job(run, 1)
	if err == nil || time.Since(started) > 4*time.Second {
		t.Fatalf("a chamada deveria ter sido abandonada em ~1 s e pedido repetição: %v em %s", err, time.Since(started))
	}
	if got := e.detail(fx, run.ID); got.Status != StatusQueued || got.ProposalID != nil {
		t.Fatalf("depois do tempo limite a análise deveria voltar para a fila: %+v", got.Run)
	}
}

// TestTokenLimitBudgetAndUsage: limite de tokens por chamada, uso e custo registrados, orçamento
// mensal por cliente.
func TestTokenLimitBudgetAndUsage(t *testing.T) {
	e := newEnv(t)
	fx := e.fx
	other := dbtest.NewFixture(t, e.admin)
	txID := e.seedTx(fx, txSeed{Gross: "100.00", Description: "VENDA BALCAO"})
	otherTx := e.seedTx(other, txSeed{Gross: "50.00", Description: "VENDA OUTRO CLIENTE"})
	e.consent(fx, PurposeTransactionClassification)
	e.consent(other, PurposeTransactionClassification)
	req, good := classification(txID)
	e.settings.set(KeyMaxOutputTokens, "4321")
	e.settings.set(KeyMonthlyBudget, "2500")
	e.emu.answer(func(emuRequest) string { return good })
	ctx := ctxT(t)

	run := e.analyse(fx, req)
	if e.emu.last().Body.MaxTokens != 4321 {
		t.Fatalf("limite de tokens por chamada não foi aplicado: %d", e.emu.last().Body.MaxTokens)
	}
	// 1000 tokens de entrada a US$ 2/MTok + 500 de saída a US$ 10/MTok = 0,002 + 0,005.
	if run.InputTokens == nil || *run.InputTokens != 1000 || *run.OutputTokens != 500 || deref(run.EstimatedCostUSD) != "0.007000" {
		t.Fatalf("uso ou custo registrados errados: %v %v %s", run.InputTokens, run.OutputTokens, deref(run.EstimatedCostUSD))
	}
	e.analyse(fx, req) // 3000 tokens no mês: acima do orçamento de 2500
	calls := e.emu.count()
	_, err := e.svc.RequestAnalysis(ctx, fx.Scope(), req, info)
	if conflictCode(err) != "ai_budget_exceeded" || e.emu.count() != calls {
		t.Fatalf("orçamento esgotado deveria recusar o pedido sem chamar o provedor: %v", err)
	}
	// O orçamento é por cliente: o outro cliente continua podendo pedir.
	otherReq, otherGood := classification(otherTx)
	e.emu.answer(func(emuRequest) string { return otherGood })
	if got := e.analyse(other, otherReq); got.Status != StatusSucceeded {
		t.Fatalf("o orçamento de um cliente bloqueou outro: %s", got.Status)
	}

	usage, err := e.svc.Usage(ctx, fx.Scope(), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(usage.Rows) != 1 || usage.MonthlyTokenBudget != 2500 || len(usage.Clients) != 1 {
		t.Fatalf("uso do mês inesperado: %+v", usage)
	}
	row := usage.Rows[0]
	if row.Analyses != 2 || row.Succeeded != 2 || row.ProviderCalls != 2 || row.InputTokens != 2000 || row.OutputTokens != 1000 ||
		row.EstimatedCostUSD != "0.014000" || usage.Clients[0].TokensUsed != 3000 {
		t.Fatalf("linha de uso inesperada: %+v / %+v", row, usage.Clients[0])
	}
	if past, err := e.svc.Usage(ctx, fx.Scope(), nil, "2020-01"); err != nil || len(past.Rows) != 0 {
		t.Fatalf("mês sem uso deveria vir vazio: %v %+v", err, past)
	}
	var invalid *validationError
	if _, err := e.svc.Usage(ctx, fx.Scope(), nil, "janeiro"); !errors.As(err, &invalid) {
		t.Fatalf("mês inválido deveria ser recusado: %v", err)
	}

	// Resposta cortada pelo limite de tokens não vira proposta.
	e.settings.set(KeyMonthlyBudget, "0") // zero desliga o orçamento
	e.emu.on(func(int, emuRequest) emuReply { return message(good[:40], "max_tokens", 1000, 4321) })
	cut := e.analyse(fx, req)
	if cut.Status != StatusRejected || deref(cut.FailureCode) != failureTruncated || cut.ProposalID != nil {
		t.Fatalf("resposta cortada deveria ser rejeitada: %s %s", cut.Status, deref(cut.FailureCode))
	}
}

// TestRequestValidationAndDuplicates cobre as recusas do pedido de análise.
func TestRequestValidationAndDuplicates(t *testing.T) {
	e := newEnv(t)
	fx := e.fx
	txID := e.seedTx(fx, txSeed{Gross: "100.00", Description: "VENDA BALCAO"})
	e.consent(fx, PurposeTransactionClassification)
	e.consent(fx, PurposeAnomalyDetection)
	ctx := ctxT(t)
	bad := []AnalysisRequest{
		{Purpose: "invented", EntityID: txID.String()},
		{Purpose: PurposeTransactionClassification, EntityID: "abc"},
		{Purpose: PurposeTransactionClassification, EntityID: uuid.NewString()},
		{Purpose: PurposeTransactionClassification, EntityID: fx.CompanyID.String()}, // empresa não é transação
		{Purpose: PurposeAnomalyDetection, EntityID: fx.CompanyID.String()},          // sem período
		{Purpose: PurposeAnomalyDetection, EntityID: fx.CompanyID.String(), PeriodStart: "2026-03-31", PeriodEnd: "2026-03-01"},
		{Purpose: PurposeAnomalyDetection, EntityID: fx.CompanyID.String(), PeriodStart: "2024-01-01", PeriodEnd: "2026-03-01"},
	}
	for i, req := range bad {
		var invalid *validationError
		if _, err := e.svc.RequestAnalysis(ctx, fx.Scope(), req, info); !errors.As(err, &invalid) {
			t.Fatalf("pedido inválido %d deveria ser recusado com erro de campo: %v", i, err)
		}
	}
	req, _ := classification(txID)
	run := e.request(fx, req)
	if _, err := e.svc.RequestAnalysis(ctx, fx.Scope(), req, info); conflictCode(err) != "ai_analysis_in_progress" {
		t.Fatalf("análise duplicada em andamento deveria ser recusada: %v", err)
	}
	if e.queue.size() != 1 || e.queue.notified != 1 || e.emu.count() != 0 {
		t.Fatalf("fila: %d tarefa(s), %d aviso(s); provedor: %d chamada(s)", e.queue.size(), e.queue.notified, e.emu.count())
	}

	// Contexto impossível encerra a análise sem chamar o provedor: período sem transações.
	empty := e.analyse(fx, AnalysisRequest{Purpose: PurposeAnomalyDetection, EntityID: fx.CompanyID.String(),
		PeriodStart: "2025-01-01", PeriodEnd: "2025-01-31"})
	if empty.Status != StatusFailed || deref(empty.FailureCode) != "empty_context" || e.emu.count() != 0 {
		t.Fatalf("período vazio: %s %s, %d chamada(s)", empty.Status, deref(empty.FailureCode), e.emu.count())
	}

	// Análise cuja tarefa sumiu da fila é encerrada pela rotina de manutenção, sem envio.
	n, err := e.svc.reconcileStuck(ctx, []uuid.UUID{run.ID}, 0)
	if err != nil || n != 1 {
		t.Fatalf("rotina de análises presas: %d, %v", n, err)
	}
	lost := e.detail(fx, run.ID)
	if lost.Status != StatusFailed || deref(lost.FailureCode) != failureTaskLost || e.emu.count() != 0 {
		t.Fatalf("análise presa: %s %s", lost.Status, deref(lost.FailureCode))
	}
	if n, err := e.svc.reconcileStuck(ctx, []uuid.UUID{run.ID}, 0); err != nil || n != 0 {
		t.Fatalf("a rotina deveria ser idempotente: %d, %v", n, err)
	}
	// Análise encerrada é imutável no banco, mesmo para o papel da IA.
	_, err = e.admin.Exec(ctx, `UPDATE ai_runs SET status = 'succeeded', failure_code = NULL, failure_reason = NULL WHERE id = $1`, run.ID)
	if err == nil {
		t.Fatal("o banco deixou reabrir uma análise encerrada")
	}
	// Quem pediu é avisado do desfecho.
	if got := e.count(`SELECT count(*) FROM notifications WHERE client_id = $1 AND user_id = $2 AND kind = 'ai.analysis_finished'`,
		fx.ClientID, fx.UserID); got != 1 {
		t.Fatalf("notificações de desfecho: %d, esperado 1 (a do período vazio)", got)
	}
}

func TestMaskIdentifiers(t *testing.T) {
	cases := map[string]string{
		"CPF 123.456.789-09 ok":            "CPF ***.***.***-** ok",
		"cpf 12345678909":                  "cpf ***********",
		"CNPJ 12.345.678/0001-90.":         "CNPJ **.***.***/****-**.",
		"cnpj 12345678000190":              "cnpj **************",
		"AG 1234-5 CC 0098765-X":           "AG ****-* CC *******-*",
		"cartao 4111111111111111":          "cartao ****************",
		"R$ 1.234,56 em 10/03/2026, 2,5%":  "R$ 1.234,56 em 10/03/2026, 2,5%",
		"pedido 4471 parcela 3/12":         "pedido 4471 parcela 3/12",
		"prazo de 30 dias e multa de 1500": "prazo de 30 dias e multa de 1500",
		"":                                 "",
		"Cláusula 5ª — taxa de 2,49% a.m.": "Cláusula 5ª — taxa de 2,49% a.m.",
	}
	for in, want := range cases {
		got := maskIdentifiers(in)
		if got != want {
			t.Errorf("maskIdentifiers(%q) = %q, esperado %q", in, got, want)
		}
		if len(got) != len(in) {
			t.Errorf("a máscara mudou o comprimento de %q", in)
		}
	}
	names := newPseudonyms()
	a, b, c := "Padaria Estrela", "  padaria   ESTRELA ", "Outra"
	if *names.label(&a) != "CONTRAPARTE-1" || *names.label(&b) != "CONTRAPARTE-1" || *names.label(&c) != "CONTRAPARTE-2" || names.label(nil) != nil {
		t.Fatal("rótulos de contraparte instáveis")
	}
	if got := replaceFold("Pago a BANCO EXEMPLO s.a. e Banco Exemplo S.A.", "Banco Exemplo S.A.", "[X]"); got != "Pago a [X] e [X]" {
		t.Fatalf("replaceFold: %q", got)
	}
}
