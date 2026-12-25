package integrations

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/integrations/provider/contracttest"
	"github.com/sylux/hermes/services/api/internal/integrations/providers/asaas"
	"github.com/sylux/hermes/services/api/internal/integrations/providers/asaas/asaastest"
	"github.com/sylux/hermes/services/api/internal/integrations/providers/contaazul"
	"github.com/sylux/hermes/services/api/internal/integrations/providers/contaazul/contaazultest"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
)

const (
	wrongAPIKey   = "$aact_hmlg_000ChaveErradaDigitadaPeloOperador00000000"
	webhookSecret = "token-do-webhook-emulado-0123456789abcdef"
	fakeAPIKey    = "chave-de-referencia-0001"
	fakeHMACKey   = "segredo-hmac-de-referencia-0001"
)

// fixedNow mantém as janelas de sincronização sobre os dados dos emuladores (jan–mar/2026),
// independentemente do dia em que a suíte roda.
var fixedNow = time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type env struct {
	t         *testing.T
	database  *db.DB
	admin     *pgxpool.Pool
	fx        dbtest.Fixture
	svc       *Service
	router    *gin.Engine
	asaas     *asaastest.Emulator
	contaAzul *contaazultest.Emulator
	fake      *fakeAdapter
	logs      *syncBuffer
	responses []string
	principal *identity.Principal
}

var allPermissions = []string{"integrations.read", "integrations.connect", "integrations.sync", "integrations.write_ops"}

func newEnv(t *testing.T) *env {
	t.Helper()
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	e := &env{t: t, database: database, admin: admin, fx: dbtest.NewFixture(t, admin), logs: &syncBuffer{}}
	e.asaas = asaastest.New(t)
	e.contaAzul = contaazultest.New(t)
	e.fake = &fakeAdapter{apiKey: fakeAPIKey}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.NewCipher(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewJSONHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	registry := DefaultRegistryWith(
		asaas.New(asaas.Options{BaseURL: e.asaas.URL()}),
		contaazul.New(contaazul.Options{BaseURL: e.contaAzul.URL()}),
		e.fake,
	)
	e.svc = NewService(database, cipher, jobs.NewQueue(database, nil, logger), registry, nil, logger)
	e.svc.now = func() time.Time { return fixedNow }
	e.svc.retryWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	e.svc.maxRateWait = 3 * time.Second

	e.principal = &identity.Principal{UserID: e.fx.UserID, FullName: "Analista", Status: "active",
		Permissions: allPermissions, ClientIDs: []uuid.UUID{e.fx.ClientID}}
	gin.SetMode(gin.TestMode)
	e.router = gin.New()
	e.router.Use(httpx.RequestIDMiddleware())
	handler := NewHandler(e.svc, logger)
	v1 := e.router.Group("/api/v1")
	handler.RegisterPublic(v1)
	private := v1.Group("")
	private.Use(func(c *gin.Context) {
		if e.principal != nil {
			c.Set("principal", e.principal)
		}
		c.Next()
	})
	handler.Register(private)
	return e
}

type reply struct {
	status int
	body   map[string]any
	raw    string
}

func (e *env) request(req *http.Request) reply {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	out := reply{status: rec.Code, raw: rec.Body.String()}
	e.responses = append(e.responses, out.raw)
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out.body)
	}
	return out
}

func (e *env) call(method, path string, body any) reply {
	e.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "/api/v1"+path, reader)
	req.Header.Set("Content-Type", "application/json")
	return e.request(req)
}

func (e *env) want(r reply, status int) reply {
	e.t.Helper()
	if r.status != status {
		e.t.Fatalf("status %d, esperado %d: %s", r.status, status, r.raw)
	}
	return r
}

func (e *env) scalar(query string, args ...any) string {
	e.t.Helper()
	var out *string
	if err := e.admin.QueryRow(context.Background(), query, args...).Scan(&out); err != nil {
		e.t.Fatalf("consulta falhou: %v\n%s", err, query)
	}
	if out == nil {
		return ""
	}
	return *out
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	n, err := strconv.Atoi(e.scalar(`SELECT (`+query+`)::text`, args...))
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) audit() ops.Entry {
	user := e.fx.UserID
	return ops.Entry{ActorUserID: &user, ActorType: "user"}
}

func (e *env) create(providerKey string, settings map[string]string) *Connection {
	e.t.Helper()
	c, err := e.svc.Create(context.Background(), e.fx.Scope(), e.audit(), CreateInput{
		CompanyID: e.fx.CompanyID, ProviderKey: providerKey, Settings: settings})
	if err != nil {
		e.t.Fatalf("criação da conexão falhou: %v", err)
	}
	return c
}

func (e *env) credential(id uuid.UUID, kind string, values map[string]string) *Connection {
	e.t.Helper()
	c, err := e.svc.SetCredential(context.Background(), e.fx.Scope(), e.audit(), id, kind, values)
	if err != nil {
		e.t.Fatalf("gravação da credencial falhou: %v", err)
	}
	return c
}

func (e *env) test(id uuid.UUID) *TestResult {
	e.t.Helper()
	result, err := e.svc.Test(context.Background(), e.fx.Scope(), e.audit(), id)
	if err != nil {
		e.t.Fatalf("teste de conexão falhou: %v", err)
	}
	return result
}

// connectedAsaas devolve uma conexão Asaas que passou pelo teste real contra o emulador.
func (e *env) connectedAsaas() uuid.UUID {
	e.t.Helper()
	c := e.create(asaas.Key, map[string]string{"environment": "sandbox"})
	e.credential(c.ID, provider.CredAPIKey, map[string]string{provider.SecretAPIKey: asaastest.APIKey})
	if result := e.test(c.ID); !result.OK {
		e.t.Fatalf("o teste deveria conectar: %s", result.Message)
	}
	return c.ID
}

func (e *env) connectedFake() uuid.UUID {
	e.t.Helper()
	c := e.create(fakeKey, nil)
	e.credential(c.ID, provider.CredAPIKey, map[string]string{provider.SecretAPIKey: fakeAPIKey})
	if result := e.test(c.ID); !result.OK {
		e.t.Fatalf("o teste deveria conectar: %s", result.Message)
	}
	return c.ID
}

func (e *env) startSync(id uuid.UUID, mode string) *SyncRun {
	e.t.Helper()
	run, err := e.svc.StartSync(context.Background(), e.fx.Scope(), e.audit(), id, SyncInput{Mode: mode})
	if err != nil {
		e.t.Fatalf("início da sincronização falhou: %v", err)
	}
	return run
}

func (e *env) job(taskType string, payload any, attempt int) jobs.Job {
	raw, _ := json.Marshal(payload)
	client := e.fx.ClientID
	return jobs.Job{ID: uuid.New(), Queue: QueueName, Type: taskType, ClientID: &client, Payload: raw, Attempt: attempt, MaxAttempts: 5}
}

func (e *env) runSync(run *SyncRun, attempt int) error {
	return e.svc.HandleSync(context.Background(), e.job(TaskSync, syncPayload{SyncID: run.ID}, attempt))
}

// syncAll inicia e executa uma sincronização até o fim.
func (e *env) syncAll(id uuid.UUID, mode string) *SyncRun {
	e.t.Helper()
	run := e.startSync(id, mode)
	if err := e.runSync(run, 1); err != nil {
		e.t.Fatalf("a sincronização deveria terminar: %v", err)
	}
	return e.run(id, run.ID)
}

func (e *env) run(id, syncID uuid.UUID) *SyncRun {
	e.t.Helper()
	run, err := e.svc.GetSync(context.Background(), e.fx.Scope(), id, syncID)
	if err != nil {
		e.t.Fatal(err)
	}
	return run
}

func (e *env) get(id uuid.UUID) *Connection {
	e.t.Helper()
	c, err := e.svc.Get(context.Background(), e.fx.Scope(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *env) transactions() int {
	return e.count(`SELECT count(*) FROM transactions WHERE client_id = $1`, e.fx.ClientID)
}

func TestStateMachineTable(t *testing.T) {
	if len(Statuses) != 10 {
		t.Fatalf("INTEGRATIONS §3 define dez estados, há %d", len(Statuses))
	}
	for _, status := range Statuses {
		if status != StatusConnected && Allowed(status, ActionSync) {
			t.Errorf("sincronizar só é possível em connected, mas é aceito em %s", status)
		}
	}
	for _, status := range []string{StatusNotConfigured, StatusDisconnected, StatusSuspended, StatusConnecting, StatusSyncing} {
		if Allowed(status, ActionTest) {
			t.Errorf("testar a conexão não deveria ser aceito em %s", status)
		}
	}
	if Allowed(StatusConnected, ActionDelete) || !Allowed(StatusDisconnected, ActionDelete) {
		t.Error("exclusão só de conexão não configurada ou desconectada")
	}
}

// Critério: `connected` só após TestConnection real.
func TestConnectedOnlyAfterRealTestConnection(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.create(asaas.Key, map[string]string{"environment": "sandbox"})
	if c.Status != StatusNotConfigured {
		t.Fatalf("conexão nova deveria nascer not_configured, veio %s", c.Status)
	}
	if _, err := e.svc.Test(ctx, e.fx.Scope(), e.audit(), c.ID); err == nil {
		t.Fatal("testar sem credencial deveria ser recusado")
	}
	c = e.credential(c.ID, provider.CredAPIKey, map[string]string{provider.SecretAPIKey: wrongAPIKey})
	if c.Status != StatusAwaitingAuth {
		t.Fatalf("registrar a credencial leva a awaiting_auth, veio %s", c.Status)
	}
	if e.asaas.Requests() != 0 {
		t.Fatalf("nenhuma chamada ao provedor deveria ter ocorrido antes do teste, houve %d", e.asaas.Requests())
	}
	if _, err := e.svc.StartSync(ctx, e.fx.Scope(), e.audit(), c.ID, SyncInput{}); err == nil {
		t.Fatal("sincronizar sem estar conectada deveria ser recusado")
	}
	// Nem escrevendo direto no banco se chega a connected sem verificação.
	if _, err := e.admin.Exec(ctx, `UPDATE integrations SET status = 'connected' WHERE id = $1`, c.ID); err == nil {
		t.Fatal("o banco deveria recusar connected sem last_verified_at")
	}

	result := e.test(c.ID)
	if result.OK || result.Status != StatusAuthExpired {
		t.Fatalf("credencial errada: ok=%v status=%s (%s)", result.OK, result.Status, result.Message)
	}
	if e.asaas.Requests() != 1 {
		t.Fatalf("o teste deveria ter feito uma chamada real, houve %d", e.asaas.Requests())
	}
	if got := e.get(c.ID); got.LastVerifiedAt != nil || got.ConnectedAt != nil {
		t.Fatal("teste que falhou não pode marcar verificação")
	}

	e.credential(c.ID, provider.CredAPIKey, map[string]string{provider.SecretAPIKey: asaastest.APIKey})
	result = e.test(c.ID)
	if !result.OK || result.Status != StatusConnected || result.Report == nil {
		t.Fatalf("credencial válida deveria conectar: %+v", result)
	}
	if e.asaas.Requests() != 2 {
		t.Fatalf("o segundo teste deveria ter feito outra chamada real, total %d", e.asaas.Requests())
	}
	got := e.get(c.ID)
	if got.LastVerifiedAt == nil || got.ExternalAccount == nil || *got.ExternalAccount == "" {
		t.Fatalf("conexão verificada deveria registrar o instante e a conta: %+v", got)
	}
	// Trocar a credencial invalida a verificação: volta a aguardar autenticação.
	if c = e.credential(c.ID, provider.CredAPIKey, map[string]string{provider.SecretAPIKey: asaastest.APIKey}); c.Status != StatusAwaitingAuth {
		t.Fatalf("rotação deveria exigir novo teste, estado %s", c.Status)
	}
	if n := e.count(`SELECT count(*) FROM activity_logs WHERE client_id = $1 AND action = 'integrations.connected'`, e.fx.ClientID); n != 1 {
		t.Fatalf("a conexão deveria ter um registro de trilha, há %d", n)
	}
}

// Critério: sincronização interrompida retoma sem perder nem duplicar.
func TestInterruptedSyncResumesWithoutLossOrDuplication(t *testing.T) {
	e := newEnv(t)
	id := e.connectedAsaas()
	e.asaas.Seed(provider.ResourceCharges, 250)

	run := e.startSync(id, SyncFull)
	if got := e.get(id); got.Status != StatusSyncing {
		t.Fatalf("estado durante a execução: %s", got.Status)
	}
	if _, err := e.svc.StartSync(context.Background(), e.fx.Scope(), e.audit(), id, SyncInput{}); err == nil {
		t.Fatal("uma segunda execução simultânea deveria ser recusada")
	}

	// Interrupção 1: o processo morre logo depois de gravar a primeira página.
	e.svc.pageHook = func(pages int) error {
		if pages == 1 {
			return context.Canceled
		}
		return nil
	}
	if err := e.runSync(run, 1); err == nil {
		t.Fatal("a execução interrompida deveria devolver erro para ser reagendada")
	}
	e.svc.pageHook = nil
	if got := e.run(id, run.ID); got.Status != RunPartial || got.RecordsPromoted != 100 || got.PagesFetched != 1 {
		t.Fatalf("depois da interrupção: %+v", got)
	}
	if n := e.transactions(); n != 100 {
		t.Fatalf("a primeira página deveria estar gravada: %d transações", n)
	}

	// Interrupção 2: o provedor cai na leitura da segunda página e esgota as tentativas internas.
	e.asaas.FailNext(http.StatusServiceUnavailable, nil, `{"errors":[{"description":"indisponível"}]}`, 10)
	if err := e.runSync(run, 2); err == nil {
		t.Fatal("falha do provedor deveria devolver erro para nova tentativa")
	}
	e.asaas.FailNext(0, nil, "", 0)
	if got := e.run(id, run.ID); got.Status != RunPartial || got.RecordsPromoted != 100 || got.ErrorMessage == nil {
		t.Fatalf("depois da falha do provedor: %+v", got)
	}

	before := e.asaas.Requests()
	if err := e.runSync(run, 3); err != nil {
		t.Fatalf("a retomada deveria concluir: %v", err)
	}
	// Retomar do cursor é ler só o que falta: as páginas 2 e 3, não a 1 de novo.
	if calls := e.asaas.Requests() - before; calls != 2 {
		t.Fatalf("a retomada deveria ler 2 páginas, leu %d", calls)
	}
	final := e.run(id, run.ID)
	if final.Status != RunSucceeded || final.RecordsFetched != 250 || final.RecordsPromoted != 250 ||
		final.RecordsDuplicate != 0 || final.PagesFetched != 3 || final.Attempt != 3 {
		t.Fatalf("execução final: %+v", final)
	}
	if n := e.transactions(); n != 250 {
		t.Fatalf("esperadas 250 transações, há %d", n)
	}
	if n := e.count(`SELECT count(DISTINCT source_record_id) FROM transactions WHERE client_id = $1`, e.fx.ClientID); n != 250 {
		t.Fatalf("esperadas 250 identidades distintas, há %d", n)
	}
	if n := e.count(`SELECT count(*) FROM raw_records WHERE client_id = $1 AND source_kind = 'integration' AND integration_sync_id = $2`,
		e.fx.ClientID, run.ID); n != 250 {
		t.Fatalf("esperados 250 raw_records, há %d", n)
	}
	if n := e.count(`SELECT count(*) FROM integration_records WHERE integration_id = $1 AND status = 'promoted'`, id); n != 250 {
		t.Fatalf("esperados 250 registros coletados, há %d", n)
	}
	conn := e.get(id)
	if conn.Status != StatusConnected || conn.LastSyncAt == nil || conn.RecordCount != 250 || conn.NextSyncAt == nil {
		t.Fatalf("conexão depois da sincronização: %+v", conn)
	}
	// Tarefa repetida (entrega "ao menos uma vez") não refaz nada.
	if err := e.runSync(run, 4); err != nil {
		t.Fatal(err)
	}
	// Reprocessar a mesma janela não duplica.
	again := e.syncAll(id, SyncFull)
	if again.RecordsPromoted != 0 || again.RecordsDuplicate != 250 {
		t.Fatalf("releitura da janela: %+v", again)
	}
	if n := e.transactions(); n != 250 {
		t.Fatalf("a releitura não pode criar transações: %d", n)
	}

	// O raw_record segue a convenção do núcleo: hash do JSON canônico do payload armazenado.
	var payload, hash string
	if err := e.admin.QueryRow(context.Background(),
		`SELECT payload::text, payload_hash::text FROM raw_records WHERE client_id = $1 AND source_kind = 'integration' LIMIT 1`,
		e.fx.ClientID).Scan(&payload, &hash); err != nil {
		t.Fatal(err)
	}
	canonical, _, err := canonicalJSON([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(canonical); hex.EncodeToString(sum[:]) != hash {
		t.Fatal("payload_hash do raw_record não fecha com o JSON canônico armazenado")
	}
	if !strings.Contains(payload, `"content_hash"`) || !strings.Contains(payload, `"data"`) {
		t.Fatalf("raw_record fora da convenção: %s", payload)
	}
}

func TestProviderUpdateIsTrackedAndContentChangeIsConflict(t *testing.T) {
	e := newEnv(t)
	id := e.connectedAsaas()
	e.asaas.Put("pay_a", "2026-02-10", "150.75", "PENDING")
	e.asaas.Put("pay_b", "2026-02-11", "80.00", "PENDING")
	if run := e.syncAll(id, SyncFull); run.RecordsPromoted != 2 {
		t.Fatalf("carga inicial: %+v", run)
	}

	e.asaas.Put("pay_a", "2026-02-10", "150.75", "RECEIVED")
	e.asaas.Put("pay_b", "2026-02-11", "95.00", "PENDING")
	run := e.syncAll(id, SyncFull)
	if run.RecordsUpdated != 1 || run.RecordsConflict != 1 || run.RecordsPromoted != 0 {
		t.Fatalf("mudança de estado e mudança de valor: %+v", run)
	}
	if got := e.scalar(`SELECT status FROM transactions WHERE client_id = $1 AND source_record_id = 'id:pay_a'`, e.fx.ClientID); got != "settled" {
		t.Fatalf("a cobrança recebida deveria ficar settled, ficou %s", got)
	}
	if got := e.scalar(`SELECT gross_amount::text FROM transactions WHERE client_id = $1 AND source_record_id = 'id:pay_b'`, e.fx.ClientID); got != "80.000000" {
		t.Fatalf("valor em conflito não pode ser alterado, ficou %s", got)
	}
	if n := e.count(`SELECT count(*) FROM activity_logs WHERE client_id = $1 AND action = 'transactions.provider_updated'
		AND before->>'status' = 'pending' AND after->>'status' = 'settled'`, e.fx.ClientID); n != 1 {
		t.Fatalf("a atualização deveria ter trilha antes/depois, há %d", n)
	}
	if got := e.scalar(`SELECT reason FROM integration_records WHERE integration_id = $1 AND status = 'conflict'`, id); got == "" {
		t.Fatal("conflito sem motivo")
	}
	if n := e.count(`SELECT count(*) FROM notifications WHERE client_id = $1 AND kind = 'integrations.sync_review'`, e.fx.ClientID); n != 1 {
		t.Fatalf("o conflito deveria gerar notificação, há %d", n)
	}
	if n := e.count(`SELECT count(*) FROM raw_records WHERE client_id = $1 AND external_id = 'pay_a'`, e.fx.ClientID); n != 2 {
		t.Fatalf("a nova versão do provedor deveria ter o próprio raw_record, há %d", n)
	}
}

func TestRawIsStoredBeforeNormalizationAndBadRecordIsRejectedAlone(t *testing.T) {
	e := newEnv(t)
	id := e.connectedFake()
	bad := provider.RawRecord{Resource: provider.ResourceTransactions, RecordType: provider.RecordTransaction, ExternalID: "t-2",
		Payload: json.RawMessage(`{"id":"t-2","status":"pending","date":"2026-03-10"}`)}
	float := fakeRecord("t-3", "1e3", "pending")
	e.fake.pages = [][]provider.RawRecord{{fakeRecord("t-1", "10.50", "pending"), bad, float}}
	run := e.syncAll(id, SyncFull)
	if run.RecordsFetched != 3 || run.RecordsPromoted != 1 || run.RecordsRejected != 2 {
		t.Fatalf("contagens: %+v", run)
	}
	if n := e.transactions(); n != 1 {
		t.Fatalf("só o registro válido vira transação, há %d", n)
	}
	if got := e.scalar(`SELECT reason FROM integration_records WHERE integration_id = $1 AND external_id = 't-2'`, id); !strings.Contains(got, "sem valor") {
		t.Fatalf("motivo da rejeição: %q", got)
	}
	if got := e.scalar(`SELECT payload->>'id' FROM integration_records WHERE integration_id = $1 AND external_id = 't-2'`, id); got != "t-2" {
		t.Fatal("o registro rejeitado deveria manter o payload bruto")
	}
	if got := e.scalar(`SELECT reason FROM integration_records WHERE integration_id = $1 AND external_id = 't-3'`, id); !strings.Contains(got, "decimal") {
		t.Fatalf("valor em notação científica deveria ser rejeitado: %q", got)
	}
	// Reler a janela não duplica o válido e continua apontando o que segue rejeitado.
	if again := e.syncAll(id, SyncFull); again.RecordsPromoted != 0 || again.RecordsDuplicate != 1 || again.RecordsRejected != 2 {
		t.Fatalf("releitura: %+v", again)
	}
	if n := e.count(`SELECT count(*) FROM integration_records WHERE integration_id = $1`, id); n != 3 {
		t.Fatalf("a releitura não pode criar novos registros coletados: %d", n)
	}
	// Evidência imutável: nem o papel administrativo altera ou apaga o que foi coletado.
	if _, err := e.admin.Exec(context.Background(), `UPDATE integration_records SET payload = '{}' WHERE integration_id = $1`, id); err == nil {
		t.Fatal("alterar o payload coletado deveria ser recusado")
	}
	if _, err := e.admin.Exec(context.Background(), `DELETE FROM integration_records WHERE integration_id = $1`, id); err == nil {
		t.Fatal("apagar registro coletado deveria ser recusado")
	}
}

func TestSyncFailureModes(t *testing.T) {
	t.Run("429 espera o Retry-After e continua", func(t *testing.T) {
		e := newEnv(t)
		id := e.connectedAsaas()
		e.asaas.Seed(provider.ResourceCharges, 5)
		e.asaas.FailNext(http.StatusTooManyRequests, http.Header{"Retry-After": {"1"}}, `{}`, 1)
		start := time.Now()
		run := e.syncAll(id, SyncFull)
		if run.Status != RunSucceeded || run.RecordsPromoted != 5 {
			t.Fatalf("execução: %+v", run)
		}
		if time.Since(start) < 900*time.Millisecond {
			t.Fatal("o motor deveria ter esperado o Retry-After")
		}
	})
	t.Run("falha transitória tenta de novo dentro da tarefa", func(t *testing.T) {
		e := newEnv(t)
		id := e.connectedFake()
		e.fake.pages = [][]provider.RawRecord{{fakeRecord("t-1", "10.00", "pending")}}
		e.fake.failures = []error{&provider.TransientError{Status: 502, Detail: "gateway"}, &provider.TransientError{Status: 502, Detail: "gateway"}}
		if run := e.syncAll(id, SyncFull); run.Status != RunSucceeded || run.RecordsPromoted != 1 {
			t.Fatalf("execução: %+v", run)
		}
	})
	t.Run("última tentativa encerra com erro legível e notifica", func(t *testing.T) {
		e := newEnv(t)
		id := e.connectedFake()
		for i := 0; i < 8; i++ {
			e.fake.failures = append(e.fake.failures, &provider.TransientError{Status: 503, Detail: "serviço fora do ar"})
		}
		run := e.startSync(id, SyncFull)
		if err := e.runSync(run, 4); err == nil {
			t.Fatal("antes da última tentativa o erro volta ao runner")
		}
		if got := e.run(id, run.ID); got.Status != RunPartial {
			t.Fatalf("estado intermediário: %s", got.Status)
		}
		if err := e.runSync(run, 5); err != nil {
			t.Fatalf("na última tentativa a falha fica registrada na execução: %v", err)
		}
		got := e.run(id, run.ID)
		if got.Status != RunFailed || got.ErrorMessage == nil || got.ErrorCode == nil || *got.ErrorCode != "provider_unavailable" {
			t.Fatalf("execução: %+v", got)
		}
		if conn := e.get(id); conn.Status != StatusConnectionError || conn.LastError == nil {
			t.Fatalf("conexão: %+v", conn)
		}
		if n := e.count(`SELECT count(*) FROM notifications WHERE client_id = $1 AND kind = 'integrations.sync_failed'`, e.fx.ClientID); n != 1 {
			t.Fatalf("notificações: %d", n)
		}
	})
	t.Run("credencial recusada na sincronização vira auth_expired", func(t *testing.T) {
		e := newEnv(t)
		id := e.connectedFake()
		e.fake.failures = []error{provider.ErrUnauthorized}
		run := e.startSync(id, SyncFull)
		if err := e.runSync(run, 1); err != nil {
			t.Fatalf("falha definitiva não é reagendada: %v", err)
		}
		if got := e.run(id, run.ID); got.Status != RunFailed {
			t.Fatalf("execução: %+v", got)
		}
		if conn := e.get(id); conn.Status != StatusAuthExpired {
			t.Fatalf("conexão: %s", conn.Status)
		}
	})
	t.Run("desconectar durante a execução interrompe sem gravar mais nada", func(t *testing.T) {
		e := newEnv(t)
		id := e.connectedFake()
		e.fake.pages = [][]provider.RawRecord{{fakeRecord("t-1", "10.00", "pending")}, {fakeRecord("t-2", "20.00", "pending")}}
		run := e.startSync(id, SyncFull)
		e.svc.pageHook = func(pages int) error {
			if pages == 1 {
				if _, err := e.svc.Disconnect(context.Background(), e.fx.Scope(), e.audit(), id, "teste"); err != nil {
					t.Errorf("desconexão falhou: %v", err)
				}
			}
			return nil
		}
		if err := e.runSync(run, 1); err != nil {
			t.Fatalf("a execução encerrada por outra ação não é erro da tarefa: %v", err)
		}
		if n := e.transactions(); n != 1 {
			t.Fatalf("só a página anterior à desconexão deveria estar gravada: %d", n)
		}
		if got := e.run(id, run.ID); got.Status != RunFailed || got.ErrorCode == nil || *got.ErrorCode != "interrupted" {
			t.Fatalf("execução: %+v", got)
		}
		if n := e.count(`SELECT count(*) FROM integration_credentials WHERE integration_id = $1 AND encrypted_payload IS NOT NULL`, id); n != 0 {
			t.Fatalf("desconectar deveria apagar os segredos do cofre, restam %d", n)
		}
	})
}

func (e *env) webhook(id uuid.UUID, body []byte, headers map[string]string) reply {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/integrations/"+id.String(), bytes.NewReader(body))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	return e.request(req)
}

func (e *env) processEvents(id uuid.UUID) {
	e.t.Helper()
	rows, err := e.admin.Query(context.Background(),
		`SELECT id FROM webhook_events WHERE integration_id = $1 AND status = 'received' ORDER BY received_at`, id)
	if err != nil {
		e.t.Fatal(err)
	}
	var ids []uuid.UUID
	for rows.Next() {
		var eventID uuid.UUID
		_ = rows.Scan(&eventID)
		ids = append(ids, eventID)
	}
	rows.Close()
	for _, eventID := range ids {
		if err := e.svc.HandleWebhook(context.Background(), e.job(TaskWebhook, webhookPayload{EventID: eventID}, 1)); err != nil {
			e.t.Fatalf("processamento do evento falhou: %v", err)
		}
	}
}

// Critério: webhook com assinatura inválida é rejeitado.
func TestWebhookSignatureReplayAndIdempotentProcessing(t *testing.T) {
	e := newEnv(t)
	e.principal = nil // a rota pública não depende de sessão
	id := e.connectedAsaas()
	e.credential(id, provider.CredWebhookSecret, map[string]string{provider.SecretWebhook: webhookSecret})
	body := asaastest.WebhookBody("evt_0001", "PAYMENT_RECEIVED", asaastest.Payment("pay_w1", "2026-02-10", "150.75", "RECEIVED"))

	for name, headers := range map[string]map[string]string{
		"token errado": {"asaas-access-token": "token-que-nao-e-o-cadastrado-000000000000"},
		"sem token":    {},
	} {
		if r := e.webhook(id, body, headers); r.status != http.StatusUnauthorized {
			t.Fatalf("%s: status %d", name, r.status)
		}
	}
	if n := e.count(`SELECT count(*) FROM webhook_events WHERE integration_id = $1 AND status = 'rejected'
		AND NOT signature_valid AND payload IS NULL AND reason IS NOT NULL AND payload_size = $2`, id, len(body)); n != 2 {
		t.Fatalf("as duas rejeições deveriam estar registradas sem o corpo, há %d", n)
	}
	if n := e.count(`SELECT count(*) FROM tasks WHERE client_id = $1 AND task_type = $2`, e.fx.ClientID, TaskWebhook); n != 0 {
		t.Fatalf("evento rejeitado não pode gerar tarefa, há %d", n)
	}
	if n := e.transactions(); n != 0 {
		t.Fatal("evento rejeitado não pode gerar lançamento")
	}

	valid := map[string]string{"asaas-access-token": webhookSecret}
	if r := e.webhook(id, body, valid); r.status != http.StatusOK || r.body["result"] != WebhookAccepted {
		t.Fatalf("evento válido: %d %s", r.status, r.raw)
	}
	// Repetição do mesmo evento (o provedor entrega "ao menos uma vez"): aceita, mas não entra de novo.
	if r := e.webhook(id, body, valid); r.status != http.StatusOK || r.body["result"] != WebhookDuplicate {
		t.Fatalf("evento repetido: %d %s", r.status, r.raw)
	}
	if n := e.count(`SELECT count(*) FROM webhook_events WHERE integration_id = $1 AND signature_valid`, id); n != 1 {
		t.Fatalf("o evento deveria existir uma única vez, há %d", n)
	}
	if n := e.count(`SELECT count(*) FROM tasks WHERE client_id = $1 AND task_type = $2 AND status = 'queued'`, e.fx.ClientID, TaskWebhook); n != 1 {
		t.Fatalf("uma tarefa assíncrona por evento, há %d", n)
	}
	if n := e.transactions(); n != 0 {
		t.Fatal("o processamento é assíncrono: nada é promovido na requisição do webhook")
	}
	if got := e.scalar(`SELECT payload->'payment'->>'id' FROM webhook_events WHERE integration_id = $1 AND signature_valid`, id); got != "pay_w1" {
		t.Fatal("o evento aceito deveria estar guardado como veio")
	}
	if _, err := e.admin.Exec(context.Background(), `UPDATE webhook_events SET payload = '{}' WHERE integration_id = $1 AND signature_valid`, id); err == nil {
		t.Fatal("o corpo do evento é imutável")
	}

	e.processEvents(id)
	if n := e.transactions(); n != 1 {
		t.Fatalf("o evento deveria promover a cobrança, há %d transações", n)
	}
	eventID := uuid.MustParse(e.scalar(`SELECT id::text FROM webhook_events WHERE integration_id = $1 AND signature_valid`, id))
	if err := e.svc.HandleWebhook(context.Background(), e.job(TaskWebhook, webhookPayload{EventID: eventID}, 2)); err != nil {
		t.Fatal(err)
	}
	if n := e.transactions(); n != 1 {
		t.Fatal("reprocessar o evento não pode duplicar")
	}
	if got := e.scalar(`SELECT status FROM webhook_events WHERE id = $1`, eventID); got != EventProcessed {
		t.Fatalf("estado do evento: %s", got)
	}
	// A mesma cobrança chegando depois pela sincronização não duplica a transação.
	e.asaas.Put("pay_w1", "2026-02-10", "150.75", "RECEIVED")
	if run := e.syncAll(id, SyncFull); run.RecordsPromoted != 0 {
		t.Fatalf("a sincronização não pode promover de novo o que o webhook já promoveu: %+v", run)
	}
	if n := e.transactions(); n != 1 {
		t.Fatalf("transações depois da sincronização: %d", n)
	}

	if r := e.webhook(uuid.New(), body, valid); r.status != http.StatusNotFound {
		t.Fatalf("conexão inexistente: %d", r.status)
	}
	if r := e.webhook(id, bytes.Repeat([]byte("a"), MaxWebhookBody+1), valid); r.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("corpo grande demais: %d", r.status)
	}
}

func TestWebhookHMACRejectsTamperingAndOldTimestamp(t *testing.T) {
	e := newEnv(t)
	id := e.connectedFake()
	e.credential(id, provider.CredWebhookSecret, map[string]string{provider.SecretWebhook: fakeHMACKey})
	body := []byte(`{"id":"evt-9","type":"transaction.updated","record":{"id":"t-9","amount":"42.00","status":"settled","date":"2026-03-10"}}`)
	sign := func(at time.Time, payload []byte) map[string]string {
		stamp := strconv.FormatInt(at.Unix(), 10)
		return map[string]string{"X-Ref-Timestamp": stamp, "X-Ref-Signature": provider.SignHMAC([]byte(fakeHMACKey), stamp, payload)}
	}
	tampered := bytes.Replace(body, []byte("42.00"), []byte("9999.00"), 1)
	if r := e.webhook(id, tampered, sign(fixedNow, body)); r.status != http.StatusUnauthorized {
		t.Fatalf("corpo adulterado: %d", r.status)
	}
	// Requisição legítima capturada e reapresentada depois: assinatura confere, carimbo não.
	if r := e.webhook(id, body, sign(fixedNow.Add(-time.Hour), body)); r.status != http.StatusUnauthorized {
		t.Fatalf("carimbo antigo: %d", r.status)
	}
	if got := e.scalar(`SELECT string_agg(reason, ' | ' ORDER BY received_at) FROM webhook_events WHERE integration_id = $1 AND status = 'rejected'`, id); !strings.Contains(got, "inválida") || !strings.Contains(got, "reapresentada") {
		t.Fatalf("motivos das rejeições: %q", got)
	}
	if r := e.webhook(id, body, sign(fixedNow, body)); r.status != http.StatusOK {
		t.Fatalf("assinatura válida: %d %s", r.status, r.raw)
	}
	e.processEvents(id)
	if n := e.transactions(); n != 1 {
		t.Fatalf("transações: %d", n)
	}
	// Sem segredo cadastrado, nada é aceito.
	if _, err := e.svc.RevokeCredential(context.Background(), e.fx.Scope(), e.audit(), id, provider.CredWebhookSecret, "rotação"); err != nil {
		t.Fatal(err)
	}
	other := []byte(`{"id":"evt-10","type":"x"}`)
	if r := e.webhook(id, other, sign(fixedNow, other)); r.status != http.StatusUnauthorized {
		t.Fatalf("sem segredo: %d", r.status)
	}
}

// Critério: capacidade não suportada aparece como indisponível com a razão.
func TestUnsupportedCapabilityIsUnavailableWithReason(t *testing.T) {
	e := newEnv(t)
	catalog := e.want(e.call(http.MethodGet, "/integrations/catalog", nil), http.StatusOK)
	seen := map[string]map[string]any{}
	for _, raw := range catalog.body["data"].([]any) {
		item := raw.(map[string]any)
		seen[item["key"].(string)] = item
		for _, rawCap := range item["capabilities"].([]any) {
			capability := rawCap.(map[string]any)
			reason, _ := capability["reason"].(string)
			if capability["supported"] == false && strings.TrimSpace(reason) == "" {
				t.Errorf("%s/%s: capacidade indisponível sem razão", item["key"], capability["key"])
			}
			if capability["key"] == provider.CapWriteOperations && capability["supported"] != false {
				t.Errorf("%s: nenhuma escrita no provedor está implementada", item["key"])
			}
		}
	}
	for _, key := range []string{asaas.Key, contaazul.Key} {
		if seen[key]["implementation"] != provider.ImplUnvalidated || seen[key]["connectable"] != true {
			t.Errorf("%s deveria aparecer como implementado e não validado: %v", key, seen[key]["implementation"])
		}
		if note, _ := seen[key]["implementation_note"].(string); !strings.Contains(note, "credencial real") {
			t.Errorf("%s: a nota precisa dizer que não houve validação com credencial real: %q", key, note)
		}
	}
	for _, key := range []string{"pluggy", "belvo", "openfinance"} {
		if seen[key]["implementation"] != provider.ImplInvestigated || seen[key]["connectable"] != false {
			t.Errorf("%s deveria aparecer só como investigação: %v", key, seen[key])
		}
	}
	if r := e.call(http.MethodPost, "/integrations", map[string]any{"company_id": e.fx.CompanyID, "provider_key": "pluggy"}); r.status != http.StatusUnprocessableEntity || !strings.HasSuffix(r.body["type"].(string), "capability_unavailable") {
		t.Fatalf("conectar provedor sem adaptador: %d %s", r.status, r.raw)
	}

	created := e.want(e.call(http.MethodPost, "/integrations", map[string]any{"company_id": e.fx.CompanyID, "provider_key": contaazul.Key}), http.StatusCreated)
	id := created.body["id"].(string)
	caps := e.want(e.call(http.MethodGet, "/integrations/"+id+"/capabilities", nil), http.StatusOK)
	found := false
	for _, raw := range caps.body["capabilities"].([]any) {
		capability := raw.(map[string]any)
		if capability["key"] == provider.CapWebhooks {
			found = true
			if capability["supported"] != false || !strings.Contains(capability["reason"].(string), "webhooks") {
				t.Fatalf("webhooks da Conta Azul: %v", capability)
			}
		}
	}
	if !found {
		t.Fatal("capacidade webhooks ausente")
	}
	for name, r := range map[string]reply{
		"escrita no provedor":            e.call(http.MethodPost, "/integrations/"+id+"/operations", map[string]any{"operation": "create_charge"}),
		"segredo de webhook sem webhook": e.call(http.MethodPut, "/integrations/"+id+"/credentials/webhook_secret", map[string]any{"values": map[string]string{"webhook_secret": webhookSecret}}),
	} {
		if r.status != http.StatusUnprocessableEntity || !strings.HasSuffix(r.body["type"].(string), "capability_unavailable") || r.body["detail"] == "" {
			t.Fatalf("%s: %d %s", name, r.status, r.raw)
		}
	}
	if r := e.webhook(uuid.MustParse(id), []byte(`{}`), nil); r.status != http.StatusNotFound {
		t.Fatalf("rota de webhook de provedor sem webhook: %d", r.status)
	}

	// Capacidade que depende da configuração: extrato do Asaas só com conta vinculada.
	asaasID := e.connectedAsaas()
	conn := e.get(asaasID)
	for _, capability := range conn.Capabilities {
		if capability.Key == provider.CapBankStatements && (capability.Supported || !strings.Contains(capability.Reason, "Vincule")) {
			t.Fatalf("extrato sem conta vinculada: %+v", capability)
		}
	}
	e.asaas.Seed(provider.ResourceStatements, 12)
	if run := e.syncAll(asaasID, SyncFull); run.Skipped["statements"] == "" {
		t.Fatalf("a execução deveria dizer por que o extrato não foi lido: %+v", run)
	}
	linked := e.want(e.call(http.MethodPut, "/integrations/"+asaasID.String()+"/account", map[string]any{"financial_account_id": e.fx.AccountID}), http.StatusOK)
	if linked.body["financial_account"] == nil {
		t.Fatal("conta não vinculada")
	}
	run := e.syncAll(asaasID, SyncFull)
	if run.RecordsPromoted != 12 || len(run.Skipped) != 0 {
		t.Fatalf("extrato com conta vinculada: %+v", run)
	}
	if n := e.count(`SELECT count(*) FROM financial_movements WHERE client_id = $1 AND financial_account_id = $2
		AND source_kind = 'integration' AND balance_after IS NOT NULL`, e.fx.ClientID, e.fx.AccountID); n != 12 {
		t.Fatalf("movimentações do extrato: %d", n)
	}
}

func TestOAuthFlowRefreshAndExpiry(t *testing.T) {
	e := newEnv(t)
	created := e.want(e.call(http.MethodPost, "/integrations", map[string]any{"company_id": e.fx.CompanyID, "provider_key": contaazul.Key}), http.StatusCreated)
	path := "/integrations/" + created.body["id"].(string)
	id := uuid.MustParse(created.body["id"].(string))
	redirect := map[string]any{"redirect_uri": "https://hermes.exemplo.test/integracoes"}
	if r := e.call(http.MethodPost, path+"/authorize", redirect); r.status != http.StatusConflict {
		t.Fatalf("autorizar sem a aplicação registrada: %d %s", r.status, r.raw)
	}
	e.want(e.call(http.MethodPut, path+"/credentials/oauth_client", map[string]any{"values": map[string]string{
		"client_id": contaazultest.ClientID, "client_secret": contaazultest.ClientSecret}}), http.StatusOK)
	if r := e.call(http.MethodPost, path+"/test-connection", nil); r.status != http.StatusConflict {
		t.Fatalf("testar antes do consentimento: %d %s", r.status, r.raw)
	}
	if r := e.call(http.MethodPost, path+"/authorize", map[string]any{"redirect_uri": "javascript:alert(1)"}); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("redirect_uri inválido: %d", r.status)
	}
	auth := e.want(e.call(http.MethodPost, path+"/authorize", redirect), http.StatusOK)
	target, err := url.Parse(strings.Replace(auth.body["authorization_url"].(string), "/#/", "/", 1))
	if err != nil {
		t.Fatal(err)
	}
	state := target.Query().Get("state")
	if state == "" || strings.Contains(auth.raw, contaazultest.ClientSecret) {
		t.Fatalf("URL de autorização: %s", auth.raw)
	}
	if r := e.call(http.MethodPost, "/integrations/oauth/complete", map[string]any{"state": "estado-forjado", "code": contaazultest.AuthCode}); r.status != http.StatusConflict {
		t.Fatalf("state forjado: %d %s", r.status, r.raw)
	}
	done := e.want(e.call(http.MethodPost, "/integrations/oauth/complete", map[string]any{"state": state, "code": contaazultest.AuthCode}), http.StatusOK)
	if done.body["ok"] != true || done.body["status"] != StatusConnected {
		t.Fatalf("conclusão do consentimento: %s", done.raw)
	}
	if r := e.call(http.MethodPost, "/integrations/oauth/complete", map[string]any{"state": state, "code": contaazultest.AuthCode}); r.status != http.StatusConflict {
		t.Fatalf("o state não pode ser reutilizado: %d", r.status)
	}

	e.contaAzul.Seed(provider.ResourceReceivables, 30)
	e.contaAzul.Seed(provider.ResourcePayables, 20)
	run := e.syncAll(id, SyncFull)
	if run.RecordsPromoted != 50 {
		t.Fatalf("carga: %+v", run)
	}
	if n := e.count(`SELECT count(*) FROM transactions WHERE client_id = $1 AND direction = 'outflow'`, e.fx.ClientID); n != 20 {
		t.Fatalf("contas a pagar: %d", n)
	}

	// Token de acesso vencido: o motor renova, guarda o novo par e segue.
	fingerprint := e.scalar(`SELECT fingerprint::text FROM integration_credentials WHERE integration_id = $1 AND kind = 'oauth_token' AND revoked_at IS NULL`, id)
	e.contaAzul.ExpireAccess()
	if run := e.syncAll(id, SyncIncremental); run.Status != RunSucceeded {
		t.Fatalf("sincronização com token vencido: %+v", run)
	}
	if got := e.scalar(`SELECT fingerprint::text FROM integration_credentials WHERE integration_id = $1 AND kind = 'oauth_token' AND revoked_at IS NULL`, id); got == fingerprint {
		t.Fatal("o novo par de tokens deveria ter sido gravado")
	}
	if n := e.count(`SELECT count(*) FROM integration_credentials WHERE integration_id = $1 AND revoked_at IS NOT NULL AND encrypted_payload IS NOT NULL`, id); n != 0 {
		t.Fatal("credencial substituída não pode manter o segredo")
	}

	// Autorização revogada no provedor: não há como renovar.
	e.contaAzul.ExpireAccess()
	e.contaAzul.RevokeRefresh()
	failed := e.startSync(id, SyncIncremental)
	if err := e.runSync(failed, 1); err != nil {
		t.Fatalf("autorização expirada é falha definitiva, não reagendada: %v", err)
	}
	if got := e.run(id, failed.ID); got.Status != RunFailed || got.ErrorCode == nil || *got.ErrorCode != "auth_expired" {
		t.Fatalf("execução: %+v", got)
	}
	conn := e.get(id)
	if conn.Status != StatusAuthExpired {
		t.Fatalf("conexão: %s", conn.Status)
	}
	reauth := false
	for _, action := range conn.AllowedActions {
		reauth = reauth || action == ActionAuthorize
	}
	if !reauth {
		t.Fatalf("auth_expired deveria permitir nova autorização: %v", conn.AllowedActions)
	}
	if n := e.count(`SELECT count(*) FROM notifications WHERE client_id = $1 AND kind = 'integrations.sync_failed'`, e.fx.ClientID); n != 1 {
		t.Fatalf("a expiração deveria notificar, há %d", n)
	}
}

// Critério: nenhuma credencial em log ou resposta de API.
func TestNoSecretInResponsesLogsOrTrail(t *testing.T) {
	e := newEnv(t)
	post := func(path string, body any) reply { return e.call(http.MethodPost, path, body) }

	// Asaas: chave errada, chave certa, token de webhook, falhas do provedor que ecoam a chave.
	created := e.want(post("/integrations", map[string]any{"company_id": e.fx.CompanyID, "provider_key": asaas.Key,
		"settings": map[string]string{"environment": "sandbox"}}), http.StatusCreated)
	asaasPath := "/integrations/" + created.body["id"].(string)
	asaasID := uuid.MustParse(created.body["id"].(string))
	put := func(path string, values map[string]string) reply {
		return e.want(e.call(http.MethodPut, path, map[string]any{"values": values}), http.StatusOK)
	}
	put(asaasPath+"/credentials/api_key", map[string]string{"api_key": wrongAPIKey})
	if r := e.want(post(asaasPath+"/test-connection", nil), http.StatusOK); r.body["ok"] != false {
		t.Fatalf("chave errada deveria falhar: %s", r.raw)
	}
	put(asaasPath+"/credentials/api_key", map[string]string{"api_key": asaastest.APIKey})
	e.asaas.FailNext(http.StatusInternalServerError, nil, "falha interna ao validar a chave "+asaastest.APIKey, 1)
	if r := e.want(post(asaasPath+"/test-connection", nil), http.StatusOK); r.body["ok"] != false {
		t.Fatalf("falha do provedor deveria aparecer no teste: %s", r.raw)
	}
	if r := e.want(post(asaasPath+"/test-connection", nil), http.StatusOK); r.body["ok"] != true {
		t.Fatalf("teste deveria conectar: %s", r.raw)
	}
	put(asaasPath+"/credentials/webhook_secret", map[string]string{"webhook_secret": webhookSecret})
	e.asaas.Seed(provider.ResourceCharges, 3)
	e.asaas.FailNext(http.StatusBadRequest, nil, `{"errors":[{"description":"access_token `+asaastest.APIKey+` recusado"}]}`, 1)
	run := e.want(post(asaasPath+"/sync", map[string]any{"mode": "full"}), http.StatusAccepted)
	_ = e.svc.HandleSync(context.Background(), e.job(TaskSync, syncPayload{SyncID: uuid.MustParse(run.body["id"].(string))}, 1))
	e.want(post(asaasPath+"/test-connection", nil), http.StatusOK)
	e.webhook(asaasID, asaastest.WebhookBody("evt_s1", "PAYMENT_CREATED", asaastest.Payment("pay_s1", "2026-02-10", "10.00", "PENDING")),
		map[string]string{"asaas-access-token": webhookSecret})
	e.processEvents(asaasID)

	// Conta Azul: client_secret, código de autorização e tokens.
	created = e.want(post("/integrations", map[string]any{"company_id": e.fx.CompanyID, "provider_key": contaazul.Key}), http.StatusCreated)
	caPath := "/integrations/" + created.body["id"].(string)
	caID := uuid.MustParse(created.body["id"].(string))
	put(caPath+"/credentials/oauth_client", map[string]string{"client_id": contaazultest.ClientID, "client_secret": contaazultest.ClientSecret})
	auth := e.want(post(caPath+"/authorize", map[string]any{"redirect_uri": "https://hermes.exemplo.test/integracoes"}), http.StatusOK)
	target, _ := url.Parse(strings.Replace(auth.body["authorization_url"].(string), "/#/", "/", 1))
	e.want(post("/integrations/oauth/complete", map[string]any{"state": target.Query().Get("state"), "code": contaazultest.AuthCode}), http.StatusOK)
	secrets := []string{wrongAPIKey, asaastest.APIKey, webhookSecret, contaazultest.ClientSecret, contaazultest.AuthCode}
	tokens := e.contaAzul.Session()
	secrets = append(secrets, tokens.Secret(provider.SecretAccessToken), tokens.Secret(provider.SecretRefreshToken))
	e.contaAzul.Seed(provider.ResourceReceivables, 3)
	e.contaAzul.ExpireAccess()
	e.contaAzul.FailNext(http.StatusInternalServerError, nil, "erro ao processar Bearer "+tokens.Secret(provider.SecretAccessToken), 1)
	run = e.want(post(caPath+"/sync", nil), http.StatusAccepted)
	_ = e.svc.HandleSync(context.Background(), e.job(TaskSync, syncPayload{SyncID: uuid.MustParse(run.body["id"].(string))}, 1))
	tokens = e.contaAzul.Session()
	secrets = append(secrets, tokens.Secret(provider.SecretAccessToken), tokens.Secret(provider.SecretRefreshToken))

	// Todas as leituras da API, inclusive histórico, registros coletados e eventos.
	for _, path := range []string{"/integrations", "/integrations/catalog", asaasPath, caPath, asaasPath + "/syncs", caPath + "/syncs",
		asaasPath + "/records", caPath + "/records", asaasPath + "/webhook-events", asaasPath + "/capabilities"} {
		e.want(e.call(http.MethodGet, path, nil), http.StatusOK)
	}
	e.want(post(caPath+"/disconnect", map[string]any{"reason": "fim do teste"}), http.StatusOK)
	e.want(post(asaasPath+"/suspend", map[string]any{"reason": "auditoria"}), http.StatusOK)
	e.want(post(asaasPath+"/resume", nil), http.StatusOK)

	haystacks := map[string]string{
		"respostas da API": strings.Join(e.responses, "\n"),
		"logs capturados":  e.logs.String(),
	}
	for _, table := range []string{"activity_logs", "notifications", "integrations", "integration_credentials", "integration_syncs",
		"integration_records", "webhook_events", "tasks", "raw_records"} {
		haystacks["tabela "+table] = e.scalar(`SELECT string_agg(row_to_json(t)::text, E'\n') FROM `+table+` t WHERE client_id = $1`, e.fx.ClientID)
	}
	if haystacks["tabela activity_logs"] == "" || haystacks["logs capturados"] == "" || len(e.responses) < 20 {
		t.Fatal("a varredura precisa de material: trilha, logs e respostas não podem estar vazios")
	}
	// Os provedores emulados ecoaram a chave e o token nas respostas de erro: a marca do redator prova
	// que esse caminho foi exercitado, e não apenas que nada passou por ele.
	if !strings.Contains(haystacks["tabela integrations"]+haystacks["tabela integration_syncs"]+haystacks["respostas da API"], "[redigido]") {
		t.Fatal("o eco do segredo pelo provedor deveria aparecer redigido em algum lugar")
	}
	for _, secret := range secrets {
		if len(secret) < 12 {
			t.Fatalf("segredo de teste curto demais para uma varredura confiável: %q", secret)
		}
		for where, text := range haystacks {
			if strings.Contains(text, secret) {
				t.Errorf("segredo %s… encontrado em %s", secret[:10], where)
			}
		}
	}
	// O que a API mostra da credencial são só metadados.
	detail := e.want(e.call(http.MethodGet, asaasPath, nil), http.StatusOK)
	credential := detail.body["credentials"].([]any)[0].(map[string]any)
	if credential["configured"] != true || len(credential["fingerprint"].(string)) != 12 || credential["rotated_at"] == nil {
		t.Fatalf("metadados da credencial: %v", credential)
	}
	for field := range credential {
		if !map[string]bool{"kind": true, "label": true, "required": true, "configured": true, "fingerprint": true,
			"rotated_at": true, "expires_at": true, "managed": true}[field] {
			t.Errorf("campo inesperado na credencial devolvida: %s", field)
		}
	}
	if n := e.count(`SELECT count(*) FROM integration_credentials WHERE integration_id = $1 AND encrypted_payload IS NOT NULL`, caID); n != 0 {
		t.Fatalf("desconectar deveria ter apagado os segredos da Conta Azul, restam %d", n)
	}
}

func TestScopeIsolationAndPermissions(t *testing.T) {
	e := newEnv(t)
	id := e.connectedAsaas()
	other := dbtest.NewFixture(t, e.admin)
	ctx := context.Background()
	if _, err := e.svc.Get(ctx, other.Scope(), id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("conexão de outro cliente deveria ser inexistente: %v", err)
	}
	if _, err := e.svc.StartSync(ctx, other.Scope(), e.audit(), id, SyncInput{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sincronizar conexão de outro cliente: %v", err)
	}
	if _, err := e.svc.Create(ctx, other.Scope(), e.audit(), CreateInput{CompanyID: e.fx.CompanyID, ProviderKey: asaas.Key,
		Settings: map[string]string{"environment": "sandbox"}}); err == nil {
		t.Fatal("criar conexão em empresa de outro cliente deveria falhar")
	}
	if _, err := e.svc.SetAccount(ctx, e.fx.Scope(), e.audit(), id, &other.AccountID); err == nil {
		t.Fatal("vincular conta de outro cliente deveria falhar")
	}

	path := "/integrations/" + id.String()
	e.principal = &identity.Principal{UserID: other.UserID, Status: "active", Permissions: allPermissions, ClientIDs: []uuid.UUID{other.ClientID}}
	for _, r := range []reply{e.call(http.MethodGet, path, nil), e.call(http.MethodPost, path+"/sync", nil),
		e.call(http.MethodGet, path+"/syncs", nil), e.call(http.MethodPost, path+"/disconnect", nil)} {
		if r.status != http.StatusNotFound {
			t.Fatalf("fora do escopo deveria ser 404, veio %d: %s", r.status, r.raw)
		}
	}
	if r := e.want(e.call(http.MethodGet, "/integrations", nil), http.StatusOK); len(r.body["data"].([]any)) != 0 {
		t.Fatal("a listagem não pode mostrar conexões de outro cliente")
	}
	e.principal = &identity.Principal{UserID: e.fx.UserID, Status: "active", Permissions: []string{"integrations.read"}, ClientIDs: []uuid.UUID{e.fx.ClientID}}
	e.want(e.call(http.MethodGet, path, nil), http.StatusOK)
	for _, r := range []reply{e.call(http.MethodPost, path+"/sync", nil), e.call(http.MethodPost, path+"/disconnect", nil),
		e.call(http.MethodPut, path+"/credentials/api_key", map[string]any{"values": map[string]string{"api_key": wrongAPIKey}})} {
		if r.status != http.StatusForbidden {
			t.Fatalf("sem permissão deveria ser 403, veio %d", r.status)
		}
	}
	// Uma conexão viva por empresa e provedor.
	e.principal.Permissions = allPermissions
	if r := e.call(http.MethodPost, "/integrations", map[string]any{"company_id": e.fx.CompanyID, "provider_key": asaas.Key,
		"settings": map[string]string{"environment": "sandbox"}}); r.status != http.StatusConflict {
		t.Fatalf("conexão duplicada: %d %s", r.status, r.raw)
	}
}

func TestLifecycleSuspendResumeDisconnectDelete(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.connectedFake()
	if _, err := e.svc.Suspend(ctx, e.fx.Scope(), e.audit(), id, ""); err == nil {
		t.Fatal("suspender exige motivo")
	}
	if c, err := e.svc.Suspend(ctx, e.fx.Scope(), e.audit(), id, "auditoria interna"); err != nil || c.Status != StatusSuspended {
		t.Fatalf("suspensão: %v", err)
	}
	if _, err := e.svc.StartSync(ctx, e.fx.Scope(), e.audit(), id, SyncInput{}); err == nil {
		t.Fatal("conexão suspensa não sincroniza")
	}
	c, err := e.svc.Resume(ctx, e.fx.Scope(), e.audit(), id)
	if err != nil || c.Status != StatusAwaitingAuth {
		t.Fatalf("reativar não devolve connected sem novo teste: %v %+v", err, c)
	}
	if err := e.svc.Delete(ctx, e.fx.Scope(), e.audit(), id); err == nil {
		t.Fatal("excluir exige desconectar antes")
	}
	if c, err = e.svc.Disconnect(ctx, e.fx.Scope(), e.audit(), id, "encerramento do contrato"); err != nil || c.Status != StatusDisconnected {
		t.Fatalf("desconexão: %v", err)
	}
	if got := e.scalar(`SELECT string_agg(action, ',') FROM activity_logs WHERE client_id = $1 AND entity_id = $2`,
		e.fx.ClientID, id.String()); !strings.Contains(got, "integrations.suspended") || !strings.Contains(got, "integrations.resumed") ||
		!strings.Contains(got, "integrations.disconnected") {
		t.Fatalf("trilha do ciclo de vida: %s", got)
	}
	if err := e.svc.Delete(ctx, e.fx.Scope(), e.audit(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Get(ctx, e.fx.Scope(), id); !errors.Is(err, ErrNotFound) {
		t.Fatal("conexão excluída não deveria ser encontrada")
	}
	// A exclusão é lógica e libera a empresa para uma nova conexão com o mesmo provedor.
	if n := e.count(`SELECT count(*) FROM integrations WHERE id = $1 AND deleted_at IS NOT NULL`, id); n != 1 {
		t.Fatal("a linha deveria permanecer")
	}
	e.create(fakeKey, nil)
}

func TestHousekeepingReconcilesStuckAndSchedulesDue(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.connectedFake()
	e.fake.pages = [][]provider.RawRecord{{fakeRecord("t-1", "10.00", "pending")}}

	// Agendamento: a conexão conectada cujo horário chegou ganha uma execução incremental.
	if n, err := e.svc.ScheduleDue(ctx); err != nil || n != 0 {
		t.Fatalf("antes do horário nada é agendado: %d %v", n, err)
	}
	if _, err := e.admin.Exec(ctx, `UPDATE integrations SET next_sync_at = $2 WHERE id = $1`, id, fixedNow.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.ScheduleDue(ctx); err != nil || n < 1 {
		t.Fatalf("agendamento: %d %v", n, err)
	}
	runID := uuid.MustParse(e.scalar(`SELECT id::text FROM integration_syncs WHERE integration_id = $1 AND trigger_kind = 'scheduled'`, id))

	// A tarefa morre sem executar: a execução e a conexão não podem ficar presas para sempre.
	if _, err := e.admin.Exec(ctx, `UPDATE tasks SET status = 'dead_letter' WHERE client_id = $1 AND task_type = $2`, e.fx.ClientID, TaskSync); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.ReconcileStuck(ctx); err != nil || n != 0 {
		t.Fatalf("dentro da tolerância nada muda: %d %v", n, err)
	}
	e.svc.now = func() time.Time { return time.Now().Add(time.Hour) }
	if _, err := e.svc.ReconcileStuck(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.run(id, runID); got.Status != RunFailed || got.ErrorCode == nil || *got.ErrorCode != "interrupted" {
		t.Fatalf("execução presa: %+v", got)
	}
	if conn := e.get(id); conn.Status != StatusConnectionError {
		t.Fatalf("conexão depois da reconciliação: %s", conn.Status)
	}
}

func TestBucketLimitsRate(t *testing.T) {
	b := newBucket(10, 2)
	now := time.Now()
	if b.take(now) != 0 || b.take(now) != 0 {
		t.Fatal("a rajada deveria passar sem espera")
	}
	if wait := b.take(now); wait < 90*time.Millisecond || wait > 110*time.Millisecond {
		t.Fatalf("a terceira chamada deveria esperar ~100ms, esperaria %s", wait)
	}
	if wait := b.take(now.Add(time.Second)); wait != 0 {
		t.Fatalf("depois de um segundo há ficha: %s", wait)
	}
}

func TestDefaultRegistryIsHonest(t *testing.T) {
	for _, entry := range DefaultRegistry().Entries() {
		d := entry.Descriptor
		if err := provider.ValidateDescriptor(d); err != nil {
			t.Errorf("%s: %v", d.Key, err)
		}
		if entry.Adapter == nil && (len(d.Resources) != 0 || d.Implementation == provider.ImplUnvalidated) {
			t.Errorf("%s: provedor sem adaptador não pode parecer implementado", d.Key)
		}
		if entry.Adapter != nil && d.Implementation != provider.ImplUnvalidated {
			t.Errorf("%s: sem credencial real, o adaptador só pode ser declarado como não validado", d.Key)
		}
	}
	_ = fmt.Sprint
}

func TestTransportFailureMidPaginationResumesFromCursor(t *testing.T) {
	e := newEnv(t)
	id := e.connectedAsaas()
	e.asaas.Seed(provider.ResourceCharges, 250)
	run := e.startSync(id, SyncFull)

	body := e.asaas.PageBody(provider.ResourceCharges, contracttest.PageSpec{
		Items:     []json.RawMessage{e.asaas.Record(provider.ResourceCharges, nil)},
		MorePages: true,
	})
	e.asaas.InjectAfter(1, contracttest.Fault{
		Status: http.StatusOK, Raw: true, Cut: len(body) / 2, Body: body,
		Header: contracttest.Header("Content-Type", "application/json", "Content-Length", strconv.Itoa(len(body))),
	}, 20)
	if err := e.runSync(run, 1); err == nil {
		t.Fatal("resposta interrompida é passageira: a tarefa deveria devolver erro para ser reagendada")
	}
	e.asaas.ClearFaults()
	partial := e.run(id, run.ID)
	if partial.Status != RunPartial || partial.PagesFetched != 1 || partial.RecordsPromoted != 100 {
		t.Fatalf("depois da queda de conexão: %+v", partial)
	}
	if n := e.transactions(); n != 100 {
		t.Fatalf("a primeira página deveria estar gravada: %d transações", n)
	}
	if partial.ErrorMessage == nil || strings.Contains(*partial.ErrorMessage, asaastest.APIKey) {
		t.Fatalf("mensagem da falha ausente ou com a credencial dentro: %v", partial.ErrorMessage)
	}

	if err := e.runSync(run, 2); err != nil {
		t.Fatalf("a retomada deveria concluir: %v", err)
	}
	final := e.run(id, run.ID)
	if final.Status != RunSucceeded || final.RecordsFetched != 250 || final.RecordsPromoted != 250 ||
		final.RecordsDuplicate != 0 || final.PagesFetched != 3 {
		t.Fatalf("execução final: %+v", final)
	}
	if n := e.transactions(); n != 250 {
		t.Fatalf("esperadas 250 transações, há %d", n)
	}
	if n := e.count(`SELECT count(DISTINCT source_record_id) FROM transactions WHERE client_id = $1`, e.fx.ClientID); n != 250 {
		t.Fatalf("esperadas 250 identidades distintas, há %d", n)
	}
}

func TestUnauthorizedMidPaginationEndsRunDefinitively(t *testing.T) {
	e := newEnv(t)
	id := e.connectedAsaas()
	e.asaas.Seed(provider.ResourceCharges, 250)
	run := e.startSync(id, SyncFull)

	e.asaas.InjectAfter(1, contracttest.Fault{Status: http.StatusUnauthorized, Header: contracttest.JSONHeader(),
		Body: `{"errors":[{"code":"invalid_access_token","description":"a chave ` + asaastest.APIKey + ` foi revogada"}]}`}, 20)
	if err := e.runSync(run, 1); err != nil {
		t.Fatalf("401 é definitivo: a tarefa não pode pedir nova tentativa, veio %v", err)
	}
	e.asaas.ClearFaults()
	failed := e.run(id, run.ID)
	if failed.Status != RunFailed || failed.ErrorCode == nil || *failed.ErrorCode != "unauthorized" {
		t.Fatalf("execução depois do 401: %+v", failed)
	}
	if failed.ErrorMessage == nil || strings.Contains(*failed.ErrorMessage, asaastest.APIKey) {
		t.Fatalf("mensagem da falha ausente ou com a credencial dentro: %v", failed.ErrorMessage)
	}
	if conn := e.get(id); conn.Status != StatusAuthExpired {
		t.Fatalf("a conexão deveria pedir nova credencial, está em %s", conn.Status)
	}
	if n := e.transactions(); n != 100 {
		t.Fatalf("a página já gravada não pode se perder: %d transações", n)
	}
	if strings.Contains(e.logs.String(), asaastest.APIKey) {
		t.Fatal("a credencial apareceu no log")
	}
}

func TestUnstorableProviderRecordFailsWithReadableReason(t *testing.T) {
	nul, err := json.Marshal("Taxa" + string(rune(0)) + "extra")
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 1600)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	longID, err := json.Marshal(hex.EncodeToString(raw)[:3000])
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name      string
		overrides map[string]string
		want      string
	}{
		{"byte nulo no conteúdo", map[string]string{contracttest.FieldDescription: string(nul)}, "byte nulo"},
		{"identificador longo demais", map[string]string{contracttest.FieldExternalID: string(longID)}, "identificador de 3000 bytes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.connectedAsaas()
			e.asaas.Seed(provider.ResourceCharges, 0)
			body := e.asaas.PageBody(provider.ResourceCharges, contracttest.PageSpec{
				Items: []json.RawMessage{e.asaas.Record(provider.ResourceCharges, c.overrides)},
			})
			run := e.startSync(id, SyncFull)
			e.asaas.Inject(contracttest.Fault{Status: http.StatusOK, Header: contracttest.JSONHeader(), Body: body}, 20)
			err := e.runSync(run, 1)
			e.asaas.ClearFaults()
			if err != nil {
				t.Fatalf("o registro não é gravável: repetir não resolve e a tarefa não pode pedir nova tentativa, veio %v", err)
			}
			got := e.run(id, run.ID)
			if got.Status != RunFailed || got.ErrorCode == nil || *got.ErrorCode != "provider_protocol" {
				t.Fatalf("execução: %+v", got)
			}
			if got.ErrorMessage == nil || !strings.Contains(*got.ErrorMessage, c.want) {
				t.Fatalf("a mensagem deveria dizer %q, veio %v", c.want, got.ErrorMessage)
			}
		})
	}
}
