package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/documents"
	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/reconciliation"
)

// testKey é uma credencial fictícia: só existe para os testes provarem que ela não vaza. Nenhum teste
// fala com o provedor real — o cliente aponta para um servidor HTTP local que emula a Messages API.
const (
	testKey   = "sk-ant-teste-CHAVE-FICTICIA-0123456789"
	testModel = "claude-sonnet-5-5"
)

// --- emulador da Messages API ---

type emuRequest struct {
	Header http.Header
	Raw    []byte
	Body   struct {
		Model     string `json:"model"`
		MaxTokens int    `json:"max_tokens"`
		System    string `json:"system"`
		Messages  []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		OutputConfig struct {
			Format struct {
				Type   string          `json:"type"`
				Schema json.RawMessage `json:"schema"`
			} `json:"format"`
		} `json:"output_config"`
	}
	Keys map[string]json.RawMessage
}

// User devolve o conteúdo da mensagem do usuário: é ali que vai o dado do cliente.
func (r emuRequest) User() string {
	if len(r.Body.Messages) == 0 {
		return ""
	}
	return r.Body.Messages[0].Content
}

type emuReply struct {
	Status  int
	Body    string
	Headers map[string]string
	Delay   time.Duration
}

type emulator struct {
	t        *testing.T
	server   *httptest.Server
	mu       sync.Mutex
	requests []emuRequest
	respond  func(n int, req emuRequest) emuReply
}

func newEmulator(t *testing.T) *emulator {
	t.Helper()
	e := &emulator{t: t}
	e.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		req := emuRequest{Header: r.Header.Clone(), Raw: raw}
		_ = json.Unmarshal(raw, &req.Body)
		_ = json.Unmarshal(raw, &req.Keys)
		e.mu.Lock()
		e.requests = append(e.requests, req)
		n := len(e.requests)
		respond := e.respond
		e.mu.Unlock()

		// O contrato da Messages API: caminho, método e os três cabeçalhos obrigatórios.
		switch {
		case r.Method != http.MethodPost || r.URL.Path != "/v1/messages":
			writeReply(w, apiError(http.StatusNotFound, "not_found_error", "rota inexistente"))
			return
		case r.Header.Get("x-api-key") != testKey:
			writeReply(w, apiError(http.StatusUnauthorized, "authentication_error", "invalid x-api-key"))
			return
		case r.Header.Get("anthropic-version") == "" || !strings.HasPrefix(r.Header.Get("content-type"), "application/json"):
			writeReply(w, apiError(http.StatusBadRequest, "invalid_request_error", "cabeçalho obrigatório ausente"))
			return
		}
		reply := apiError(http.StatusInternalServerError, "api_error", "sem resposta programada")
		if respond != nil {
			reply = respond(n, req)
		}
		if reply.Delay > 0 {
			select {
			case <-time.After(reply.Delay):
			case <-r.Context().Done():
				return
			}
		}
		writeReply(w, reply)
	}))
	t.Cleanup(e.server.Close)
	return e
}

func writeReply(w http.ResponseWriter, reply emuReply) {
	w.Header().Set("content-type", "application/json")
	w.Header().Set("request-id", "req_teste_"+uuid.NewString()[:8])
	for name, value := range reply.Headers {
		w.Header().Set(name, value)
	}
	w.WriteHeader(reply.Status)
	_, _ = io.WriteString(w, reply.Body)
}

func (e *emulator) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.requests)
}

func (e *emulator) last() emuRequest {
	e.t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.requests) == 0 {
		e.t.Fatal("o emulador não recebeu nenhuma requisição")
	}
	return e.requests[len(e.requests)-1]
}

func (e *emulator) on(respond func(n int, req emuRequest) emuReply) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.respond = respond
}

// answer programa a resposta de texto, calculada a partir da requisição recebida.
func (e *emulator) answer(text func(req emuRequest) string) {
	e.on(func(_ int, req emuRequest) emuReply { return message(text(req), "end_turn", 1000, 500) })
}

// message monta uma resposta 200 no formato da Messages API, com um bloco de raciocínio antes do
// texto (como o modelo padrão devolve) para provar que só o texto é lido.
func message(text, stopReason string, in, out int64) emuReply {
	raw, _ := json.Marshal(map[string]any{
		"id": "msg_teste", "type": "message", "role": "assistant", "model": testModel,
		"content": []map[string]any{
			{"type": "thinking", "thinking": "", "signature": "assinatura-de-teste"},
			{"type": "text", "text": text},
		},
		"stop_reason": stopReason, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": in, "output_tokens": out, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0},
	})
	return emuReply{Status: http.StatusOK, Body: string(raw)}
}

func apiError(status int, kind, text string) emuReply {
	raw, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"type": kind, "message": text},
		"request_id": "req_erro_teste"})
	return emuReply{Status: status, Body: string(raw)}
}

var refPattern = regexp.MustCompile(`"ref":"([^"]+)"`)

// refsIn devolve os refs com o prefixo dado presentes no dado enviado, na ordem em que aparecem.
func refsIn(req emuRequest, prefix string) []string {
	var out []string
	for _, match := range refPattern.FindAllStringSubmatch(req.User(), -1) {
		if strings.HasPrefix(match[1], prefix) {
			out = append(out, match[1])
		}
	}
	return out
}

// answerJSON monta uma resposta válida, com os cinco blocos, apontando os refs dados como fonte.
func answerJSON(sources []string, items ...any) string {
	if items == nil {
		items = []any{}
	}
	evidence := []map[string]any{}
	for _, source := range sources {
		evidence = append(evidence, map[string]any{"ref": source, "excerpt": "", "note": "Registro analisado."})
	}
	raw, _ := json.Marshal(map[string]any{
		"summary":     "Resumo da proposta de teste.",
		"origin":      map[string]any{"description": "Análise dos registros enviados.", "sources": sources},
		"evidence":    evidence,
		"criteria":    []string{"Comparação dos campos enviados."},
		"confidence":  map[string]any{"level": "medium", "rationale": "Os dados sustentam a proposta apenas em parte."},
		"limitations": []string{"A análise considerou somente os dados enviados."},
		"items":       items,
	})
	return string(raw)
}

// --- dublês ---

type fixedSettings struct {
	mu     sync.Mutex
	values map[string]string
}

func defaultSettings() *fixedSettings {
	return &fixedSettings{values: map[string]string{KeyMaxOutputTokens: "16000", KeyRequestTimeout: "30",
		KeyMonthlyBudget: "2000000", KeyPriceInputMTok: "2.00", KeyPriceOutputMTok: "10.00"}}
}

func (f *fixedSettings) set(key, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values[key] = value
}

func (f *fixedSettings) Decimal(_ context.Context, key string) (decimal.Decimal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return decimal.NewFromString(f.values[key])
}

func (f *fixedSettings) Int(_ context.Context, key string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int
	_, err := fmt.Sscanf(f.values[key], "%d", &n)
	return n, err
}

// fakeQueue registra o que foi enfileirado; os testes executam a tarefa chamando HandleJob.
type fakeQueue struct {
	mu       sync.Mutex
	payloads []json.RawMessage
	keys     []string
	notified int
}

func (q *fakeQueue) EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, _ *uuid.UUID,
	payload any, idempotencyKey string) (uuid.UUID, error) {
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
		return uuid.Nil, err
	}
	if queue != QueueName || taskType != TaskType {
		return uuid.Nil, fmt.Errorf("fila ou tipo inesperado: %s %s", queue, taskType)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return uuid.Nil, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.payloads, q.keys = append(q.payloads, raw), append(q.keys, idempotencyKey)
	return uuid.New(), nil
}

func (q *fakeQueue) Notify(context.Context, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.notified++
}

func (q *fakeQueue) size() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.payloads)
}

func (q *fakeQueue) payloadOf(runID uuid.UUID) json.RawMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, key := range q.keys {
		if key == TaskType+":"+runID.String() {
			return q.payloads[i]
		}
	}
	return nil
}

// --- ambiente ---

type env struct {
	t        *testing.T
	app      *db.DB
	admin    *pgxpool.Pool
	fx       dbtest.Fixture
	settings *fixedSettings
	queue    *fakeQueue
	emu      *emulator
	svc      *Service
	recon    *reconciliation.Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, app: dbtest.App(t), admin: dbtest.Admin(t), settings: defaultSettings(), queue: &fakeQueue{}}
	e.fx = dbtest.NewFixture(t, e.admin)
	e.emu = newEmulator(t)
	e.recon = reconciliation.NewService(reconciliation.NewRepository(e.app), ops.NewSettings(e.app), e.queue2())
	e.svc = e.service(e.provider(-1))
	return e
}

// queue2 devolve uma fila à parte para a conciliação: ela nunca é acionada nestes testes.
func (e *env) queue2() reconciliation.Queue { return &reconQueue{} }

type reconQueue struct{}

func (reconQueue) EnqueueTx(context.Context, pgx.Tx, string, string, *uuid.UUID, any, string) (uuid.UUID, error) {
	return uuid.New(), nil
}
func (reconQueue) Notify(context.Context, string) {}

// provider devolve o cliente real da Messages API apontado para o emulador local.
func (e *env) provider(retries int) Provider {
	return NewAnthropic(AnthropicOptions{APIKey: testKey, BaseURL: e.emu.server.URL, MaxRetries: retries,
		RetryBackoff: 5 * time.Millisecond})
}

func (e *env) service(provider Provider) *Service {
	docs := documents.NewService(documents.NewRepository(e.app, documents.RetentionPolicy{FiscalYears: 5, ContractYears: 10}),
		nil, nil, nil)
	return NewService(e.app, e.settings, e.queue, provider, Options{Model: testModel, Documents: docs, Reconciliation: e.recon})
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

var info = RequestInfo{RequestID: "teste-ia", IP: "127.0.0.1", UserAgent: "teste"}

func all(string) bool { return true }

func (e *env) consent(fx dbtest.Fixture, purpose string) *Consent {
	e.t.Helper()
	out, err := e.svc.GrantConsent(ctxT(e.t), fx.Scope(), GrantConsentRequest{ClientID: fx.ClientID.String(), Purpose: purpose,
		TermVersion: ConsentTermVersion, EvidenceNote: "Termo assinado pelo representante legal em 10/12/2026."}, info)
	if err != nil {
		e.t.Fatalf("registro de consentimento (%s): %v", purpose, err)
	}
	return out
}

func (e *env) request(fx dbtest.Fixture, req AnalysisRequest) *Run {
	e.t.Helper()
	run, err := e.svc.RequestAnalysis(ctxT(e.t), fx.Scope(), req, info)
	if err != nil {
		e.t.Fatalf("pedido de análise (%s): %v", req.Purpose, err)
	}
	if run.Status != StatusQueued {
		e.t.Fatalf("análise recém-pedida deveria estar na fila: %+v", run)
	}
	return run
}

// job executa a tarefa da análise como o worker faria, na tentativa informada (de 3).
func (e *env) job(run *Run, attempt int) error {
	e.t.Helper()
	payload := e.queue.payloadOf(run.ID)
	if payload == nil {
		e.t.Fatalf("a análise %s não foi enfileirada", run.ID)
	}
	return e.svc.HandleJob(ctxT(e.t), payload, attempt, maxJobAttempts)
}

func (e *env) detail(fx dbtest.Fixture, id uuid.UUID) *RunDetail {
	e.t.Helper()
	out, err := e.svc.GetRun(ctxT(e.t), fx.Scope(), id)
	if err != nil {
		e.t.Fatalf("leitura da análise: %v", err)
	}
	return out
}

// analyse pede a análise, executa a tarefa e devolve a análise encerrada.
func (e *env) analyse(fx dbtest.Fixture, req AnalysisRequest) *RunDetail {
	e.t.Helper()
	run := e.request(fx, req)
	if err := e.job(run, 1); err != nil {
		e.t.Fatalf("tarefa da análise (%s): %v", req.Purpose, err)
	}
	return e.detail(fx, run.ID)
}

// proposal exige que a análise tenha terminado com proposta e a devolve.
func (e *env) proposal(fx dbtest.Fixture, run *RunDetail) *Proposal {
	e.t.Helper()
	if run.Status != StatusSucceeded || run.ProposalID == nil {
		e.t.Fatalf("a análise deveria ter gerado proposta: status %s, código %v, motivo %v", run.Status,
			deref(run.FailureCode), deref(run.FailureReason))
	}
	out, err := e.svc.GetProposal(ctxT(e.t), fx.Scope(), *run.ProposalID)
	if err != nil {
		e.t.Fatalf("leitura da proposta: %v", err)
	}
	return out
}

func deref(value *string) string {
	if value == nil {
		return "<nulo>"
	}
	return *value
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.admin.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		e.t.Fatalf("contagem falhou: %v", err)
	}
	return n
}

func (e *env) text(query string, args ...any) string {
	e.t.Helper()
	var out *string
	if err := e.admin.QueryRow(context.Background(), query, args...).Scan(&out); err != nil {
		e.t.Fatalf("leitura falhou: %v", err)
	}
	if out == nil {
		return ""
	}
	return *out
}

// --- dados ---

func at(day int) time.Time { return time.Date(2026, 3, day, 15, 0, 0, 0, time.UTC) }

func (e *env) seedRaw(clientID uuid.UUID, recordType string) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO raw_records (client_id, source_kind, provider_key, record_type, payload, payload_hash)
		VALUES ($1, 'manual', 'teste', $2, '{"origem":"teste"}'::jsonb, repeat('a', 64)) RETURNING id`,
		clientID, recordType).Scan(&id)
	if err != nil {
		e.t.Fatalf("raw_record: %v", err)
	}
	return id
}

type txSeed struct {
	Gross       string
	Fee         *string
	Kind        string
	Description string
	Name        *string
	TaxID       *string
	When        time.Time
}

func sp(v string) *string { return &v }

func (e *env) seedTx(f dbtest.Fixture, s txSeed) uuid.UUID {
	e.t.Helper()
	if s.When.IsZero() {
		s.When = at(10)
	}
	if s.Kind == "" {
		s.Kind = "sale"
	}
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO transactions (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, raw_record_id, direction, kind, gross_amount, fee_amount, currency, occurred_at,
		        competence_date, counterparty_name, counterparty_tax_id, description, status, idempotency_key)
		VALUES ($1, $2, $3, 'file', 'file:vendas', $4, $5, 'inflow', $6, $7::numeric, $8::numeric, 'BRL', $9,
		        ($9::timestamptz AT TIME ZONE 'America/Sao_Paulo')::date, $10, $11, $12, 'settled', $13)
		RETURNING id`,
		f.ClientID, f.CompanyID, f.AccountID, "h:"+uuid.NewString()+"#1", e.seedRaw(f.ClientID, "transaction"), s.Kind,
		s.Gross, s.Fee, s.When, s.Name, s.TaxID, s.Description, uuid.NewString()).Scan(&id)
	if err != nil {
		e.t.Fatalf("transação: %v", err)
	}
	return id
}

func (e *env) seedMov(f dbtest.Fixture, amount, description string, name *string, when time.Time) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO financial_movements (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, direction, amount, currency, occurred_at, description, counterparty_name,
		        raw_record_id, idempotency_key)
		VALUES ($1, $2, $3, 'file', 'file:extrato', $4, 'inflow', $5::numeric, 'BRL', $6, $7, $8, $9, $10)
		RETURNING id`,
		f.ClientID, f.CompanyID, f.AccountID, "h:"+uuid.NewString()+"#1", amount, when, description, name,
		e.seedRaw(f.ClientID, "bank_movement"), uuid.NewString()).Scan(&id)
	if err != nil {
		e.t.Fatalf("movimentação: %v", err)
	}
	return id
}

// seedDocument cria um documento com texto já extraído, uma página por argumento.
func (e *env) seedDocument(f dbtest.Fixture, pages ...string) uuid.UUID {
	e.t.Helper()
	ctx := context.Background()
	var docID, versionID uuid.UUID
	if err := e.admin.QueryRow(ctx, `
		INSERT INTO documents (client_id, company_id, doc_type, title, current_version, retention_basis)
		VALUES ($1, $2, 'contract', 'Contrato de credenciamento', 1, 'contractual') RETURNING id`,
		f.ClientID, f.CompanyID).Scan(&docID); err != nil {
		e.t.Fatalf("documento: %v", err)
	}
	if err := e.admin.QueryRow(ctx, `
		INSERT INTO document_versions (client_id, document_id, version, file_name, mime_type, file_size, storage_key,
		        checksum_sha256, detected_format, text_status, page_count)
		VALUES ($1, $2, 1, 'contrato.pdf', 'application/pdf', 1024, $3, repeat('b', 64), 'pdf', 'ready', $4) RETURNING id`,
		f.ClientID, docID, "teste/"+uuid.NewString(), len(pages)).Scan(&versionID); err != nil {
		e.t.Fatalf("versão do documento: %v", err)
	}
	for i, text := range pages {
		if _, err := e.admin.Exec(ctx, `INSERT INTO document_pages (client_id, document_version_id, page_number, text)
			VALUES ($1, $2, $3, $4)`, f.ClientID, versionID, i+1, text); err != nil {
			e.t.Fatalf("página do documento: %v", err)
		}
	}
	return docID
}

type auditSeed struct {
	AuditID, FindingID, EvidenceID, TransactionID uuid.UUID
}

// seedAudit cria uma auditoria com um achado vigente (sem base documental) e uma evidência de cálculo.
func (e *env) seedAudit(f dbtest.Fixture) auditSeed {
	e.t.Helper()
	ctx := context.Background()
	var out auditSeed
	out.TransactionID = e.seedTx(f, txSeed{Gross: "45.90", Kind: "fee", Description: "TARIFA MANUTENCAO CONTA 12345-6"})
	if err := e.admin.QueryRow(ctx, `
		INSERT INTO audits (client_id, company_id, title, category, period_start, period_end, engine_version,
		        ruleset_version, ruleset, created_by)
		VALUES ($1, $2, 'Auditoria de tarifas de março', 'bank_tariffs', '2026-03-01', '2026-03-31', 'teste', 'teste',
		        '{}'::jsonb, $3) RETURNING id`, f.ClientID, f.CompanyID, f.UserID).Scan(&out.AuditID); err != nil {
		e.t.Fatalf("auditoria: %v", err)
	}
	if err := e.admin.QueryRow(ctx, `
		INSERT INTO audit_findings (client_id, audit_id, company_id, fact_kind, fact_key, transaction_id, raw_record_id,
		        fee_type, occurred_on, charged_value, currency, origin, rule_key, rule_version, data_source, confidence,
		        rationale, limitations, requires_validation, engine_classification, classification, result_hash)
		VALUES ($1, $2, $3, 'fee_transaction', $4, $5, $6, 'bank_tariff', '2026-03-10', 45.90, 'BRL', 'engine',
		        'no_basis', 'v1', 'file', 0.80, 'Tarifa cobrada sem documento que a sustente na conta 12345-6.',
		        'Não há contrato cadastrado para o período.', true, 'no_documentary_basis_found',
		        'no_documentary_basis_found', repeat('c', 64)) RETURNING id`,
		f.ClientID, out.AuditID, f.CompanyID, "tx:"+out.TransactionID.String(), out.TransactionID,
		e.seedRaw(f.ClientID, "transaction")).Scan(&out.FindingID); err != nil {
		e.t.Fatalf("achado: %v", err)
	}
	if err := e.admin.QueryRow(ctx, `
		INSERT INTO audit_evidences (client_id, audit_finding_id, evidence_type, origin, note, hash)
		VALUES ($1, $2, 'calculation', 'engine', 'Valor cobrado conforme a linha do extrato.', repeat('d', 64))
		RETURNING id`, f.ClientID, out.FindingID).Scan(&out.EvidenceID); err != nil {
		e.t.Fatalf("evidência: %v", err)
	}
	return out
}

func (e *env) seedDispute(f dbtest.Fixture, audit auditSeed, counterparty string) uuid.UUID {
	e.t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	if err := e.admin.QueryRow(ctx, `
		INSERT INTO disputes (client_id, audit_id, counterparty, grounds, claimed_amount, currency, created_by)
		VALUES ($1, $2, $3, $4, 45.90, 'BRL', $5) RETURNING id`, f.ClientID, audit.AuditID, counterparty,
		"Cobrança feita por "+counterparty+" sem base contratual.", f.UserID).Scan(&id); err != nil {
		e.t.Fatalf("contestação: %v", err)
	}
	if _, err := e.admin.Exec(ctx, `
		INSERT INTO dispute_findings (client_id, dispute_id, audit_finding_id, claimed_amount, added_by)
		VALUES ($1, $2, $3, 45.90, $4)`, f.ClientID, id, audit.FindingID, f.UserID); err != nil {
		e.t.Fatalf("achado da contestação: %v", err)
	}
	return id
}

// --- HTTP ---

func (e *env) router(svc *Service, principal *identity.Principal) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(httpx.RequestIDMiddleware())
	router.Use(func(c *gin.Context) {
		if principal != nil {
			c.Set("principal", principal)
		}
		c.Next()
	})
	NewHandler(svc).Register(router.Group("/api/v1"))
	return router
}

func principalOf(fx dbtest.Fixture, permissions ...string) *identity.Principal {
	return &identity.Principal{UserID: fx.UserID, FullName: "Analista de teste", Status: "active", MFAEnabled: true,
		Permissions: permissions, ClientIDs: []uuid.UUID{fx.ClientID}}
}

type httpResult struct {
	status int
	body   map[string]any
	raw    string
}

func call(t *testing.T, router *gin.Engine, method, path string, body any) httpResult {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(raw)))
	out := httpResult{status: rec.Code, raw: rec.Body.String()}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out.body); err != nil {
			t.Fatalf("%s %s: resposta não é JSON: %s", method, path, out.raw)
		}
	}
	return out
}

// expect confere o status e, quando informado, o código do problema (último segmento de "type").
func (r httpResult) expect(t *testing.T, what string, status int, code string) httpResult {
	t.Helper()
	if r.status != status {
		t.Fatalf("%s: status %d, esperado %d — %.500s", what, r.status, status, r.raw)
	}
	if code != "" {
		kind, _ := r.body["type"].(string)
		if !strings.HasSuffix(kind, "/"+code) && kind != code {
			t.Fatalf("%s: código %q, esperado %q — %.500s", what, kind, code, r.raw)
		}
	}
	return r
}

var reconciliationInfo = reconciliation.RequestInfo{RequestID: "teste-ia"}
