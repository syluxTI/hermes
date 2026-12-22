package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// ---------- apoio ----------

type env struct {
	t     *testing.T
	app   *db.DB
	admin *pgxpool.Pool
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return &env{t: t, app: dbtest.App(t), admin: dbtest.Admin(t)}
}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// queueName devolve uma fila exclusiva do teste e agenda a remoção das tarefas dela.
func (e *env) queueName() string {
	e.t.Helper()
	name := "test-" + uuid.NewString()
	e.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := e.admin.Exec(ctx, `DELETE FROM tasks WHERE queue = $1`, name); err != nil {
			e.t.Logf("limpeza da fila %s não concluída: %v", name, err)
		}
	})
	return name
}

func redisClient(t *testing.T) *redis.Client {
	t.Helper()
	url := os.Getenv("HERMES_REDIS_URL")
	if url == "" {
		t.Skip("HERMES_REDIS_URL não definida: teste com Redis ignorado")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatalf("HERMES_REDIS_URL inválida: %v", err)
	}
	client := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		t.Fatalf("Redis de teste indisponível: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

type taskRow struct {
	Status       string
	Attempts     int
	MaxAttempts  int
	LastError    *string
	LockToken    *string
	ScheduledFor time.Time
	StartedAt    *time.Time
	FinishedAt   *time.Time
	Now          time.Time
}

func (e *env) task(id uuid.UUID) taskRow {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var r taskRow
	err := e.admin.QueryRow(ctx, `
		SELECT status, attempts, max_attempts, last_error, lock_token, scheduled_for, started_at, finished_at, now()
		  FROM tasks WHERE id = $1`, id).
		Scan(&r.Status, &r.Attempts, &r.MaxAttempts, &r.LastError, &r.LockToken, &r.ScheduledFor, &r.StartedAt, &r.FinishedAt, &r.Now)
	if err != nil {
		e.t.Fatalf("leitura da tarefa %s falhou: %v", id, err)
	}
	return r
}

func (e *env) waitStatus(id uuid.UUID, status string, timeout time.Duration) taskRow {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		r := e.task(id)
		if r.Status == status {
			return r
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("tarefa %s não chegou a %q em %v: status=%s tentativas=%d erro=%v",
				id, status, timeout, r.Status, r.Attempts, deref(r.LastError))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (e *env) adminExec(sql string, args ...any) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := e.admin.Exec(ctx, sql, args...); err != nil {
		e.t.Fatalf("comando administrativo falhou: %v", err)
	}
}

func (e *env) countInQueue(queue string) int {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var n int
	if err := e.admin.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE queue = $1`, queue).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func deref(s *string) string {
	if s == nil {
		return "<nulo>"
	}
	return *s
}

func (e *env) enqueue(q *Queue, p Params) uuid.UUID {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id, err := q.EnqueueWith(ctx, db.UnrestrictedScope(nil), p)
	if err != nil {
		e.t.Fatalf("enfileiramento falhou: %v", err)
	}
	return id
}

// startRunner executa Run em segundo plano e devolve a função que encerra e espera o retorno.
func startRunner(t *testing.T, r *Runner) (stop func() time.Duration) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	var once sync.Once
	var elapsed time.Duration
	stop = func() time.Duration {
		once.Do(func() {
			start := time.Now()
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Run devolveu erro: %v", err)
				}
			case <-time.After(30 * time.Second):
				t.Errorf("Run não retornou após o cancelamento")
			}
			elapsed = time.Since(start)
		})
		return elapsed
	}
	t.Cleanup(func() { stop() })
	return stop
}

func fastOptions(queue string) RunnerOptions {
	return RunnerOptions{
		Queues:            []string{queue},
		Concurrency:       2,
		PollInterval:      50 * time.Millisecond,
		VisibilityTimeout: 5 * time.Second,
		ShutdownGrace:     5 * time.Second,
		BackoffBase:       40 * time.Millisecond,
		BackoffMax:        200 * time.Millisecond,
	}
}

// ---------- testes sem banco ----------

func TestPermanent(t *testing.T) {
	if Permanent(nil) != nil {
		t.Error("Permanent(nil) deveria ser nil")
	}
	base := errors.New("arquivo ilegível")
	err := fmt.Errorf("contexto: %w", Permanent(base))
	if !IsPermanent(err) {
		t.Error("erro encadeado deveria ser reconhecido como permanente")
	}
	if !errors.Is(err, base) {
		t.Error("Permanent deveria preservar a cadeia de erros")
	}
	if IsPermanent(base) || IsPermanent(nil) {
		t.Error("erro comum não é permanente")
	}
}

func TestSanitizeError(t *testing.T) {
	cases := map[string]string{
		"dial postgres://hermes_app:s3nh4Forte@db:5432/hermes falhou": "s3nh4Forte",
		"redis://default:outroSegredo@cache:6379 recusou":             "outroSegredo",
		"cabeçalho Authorization: Bearer abcdef0123456789.xyz":        "abcdef0123456789",
		"falha password=hunter2 ao autenticar":                        "hunter2",
		`resposta {"api_key": "sk-live-123456"} inválida`:             "sk-live-123456",
		"senha: minhaSenha123; tente de novo":                         "minhaSenha123",
		"token=eyJhbGciOi.payload.assinatura expirado":                "eyJhbGciOi",
	}
	for input, secret := range cases {
		got := sanitizeError(input)
		if strings.Contains(got, secret) {
			t.Errorf("segredo %q não foi removido: %q", secret, got)
		}
		if !strings.Contains(got, "[redigido]") {
			t.Errorf("marca de redação ausente: %q", got)
		}
	}
	if got := sanitizeError("linha 1\n\tlinha 2"); got != "linha 1 linha 2" {
		t.Errorf("quebras de linha não foram achatadas: %q", got)
	}
	long := sanitizeError(strings.Repeat("ç", 5000))
	if n := len([]rune(long)); n != maxErrorLength {
		t.Errorf("mensagem truncada tem %d caracteres, esperado %d", n, maxErrorLength)
	}
	if plain := "linha 12: valor inválido na coluna Data"; sanitizeError(plain) != plain {
		t.Errorf("mensagem comum foi alterada: %q", sanitizeError(plain))
	}
}

func TestBackoffExponencialComTetoEJitter(t *testing.T) {
	r := NewRunner(NewQueue(nil, nil, quietLogger()), RunnerOptions{
		Queues: []string{"x"}, BackoffBase: time.Second, BackoffMax: 10 * time.Second,
	})
	want := map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 3: 4 * time.Second, 4: 8 * time.Second, 5: 10 * time.Second, 60: 10 * time.Second}
	for attempt, full := range want {
		distinct := map[time.Duration]bool{}
		for i := 0; i < 200; i++ {
			d := r.backoff(attempt)
			if d < full/2 || d > full {
				t.Fatalf("tentativa %d: backoff %v fora de [%v, %v]", attempt, d, full/2, full)
			}
			distinct[d] = true
		}
		if len(distinct) < 10 {
			t.Errorf("tentativa %d: sem variação aleatória (%d valores distintos)", attempt, len(distinct))
		}
	}
}

func TestRunnerOpcoesPadraoEValidacao(t *testing.T) {
	o := RunnerOptions{}.withDefaults()
	if o.Concurrency != 4 || o.PollInterval != 5*time.Second || o.VisibilityTimeout != 2*time.Minute ||
		o.ShutdownGrace != 30*time.Second || o.BackoffBase != 5*time.Second || o.BackoffMax != 15*time.Minute || o.JobTimeout != 0 {
		t.Errorf("padrões inesperados: %+v", o)
	}
	r := NewRunner(NewQueue(nil, nil, nil), RunnerOptions{})
	if err := r.Run(context.Background()); err == nil {
		t.Error("Run sem filas deveria devolver erro")
	}
}

func TestNotifySemRedisNaoFazNada(t *testing.T) {
	q := NewQueue(nil, nil, nil)
	q.Notify(context.Background(), "qualquer")
}

// ---------- enfileiramento ----------

func TestEnqueueTxIdempotente(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()
	otherQueue := e.queueName()
	ctx := context.Background()
	scope := db.UnrestrictedScope(nil)

	var first, second, third, noKeyA, noKeyB, other uuid.UUID
	err := e.app.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if first, err = q.EnqueueTx(ctx, tx, queue, "tipo.a", nil, map[string]any{"n": 1}, "chave-1"); err != nil {
			return err
		}
		// Repetição na mesma transação: mesmo ID, e a transação continua utilizável.
		if second, err = q.EnqueueTx(ctx, tx, queue, "tipo.a", nil, map[string]any{"n": 2}, "chave-1"); err != nil {
			return err
		}
		if noKeyA, err = q.EnqueueTx(ctx, tx, queue, "tipo.a", nil, nil, ""); err != nil {
			return err
		}
		if noKeyB, err = q.EnqueueTx(ctx, tx, queue, "tipo.a", nil, nil, ""); err != nil {
			return err
		}
		if other, err = q.EnqueueTx(ctx, tx, otherQueue, "tipo.a", nil, nil, "chave-1"); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("transação de enfileiramento falhou: %v", err)
	}
	// Repetição em outra transação, depois do commit.
	err = e.app.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if third, err = q.EnqueueTx(ctx, tx, queue, "tipo.a", nil, nil, "chave-1"); err != nil {
			return err
		}
		// A transação do chamador não foi abortada pelo conflito.
		var one int
		return tx.QueryRow(ctx, `SELECT 1`).Scan(&one)
	})
	if err != nil {
		t.Fatalf("segunda transação falhou: %v", err)
	}

	if first != second || first != third {
		t.Errorf("repetição criou IDs diferentes: %s, %s, %s", first, second, third)
	}
	if noKeyA == noKeyB {
		t.Error("tarefas sem chave de idempotência deveriam ser distintas")
	}
	if other == first {
		t.Error("a mesma chave em outra fila deveria criar outra tarefa")
	}
	if n := e.countInQueue(queue); n != 3 {
		t.Errorf("esperado 3 tarefas na fila, há %d", n)
	}

	row := e.task(first)
	if row.Status != "queued" || row.Attempts != 0 || row.MaxAttempts != 5 {
		t.Errorf("estado inicial inesperado: %+v", row)
	}
	var payload string
	if err := e.admin.QueryRow(ctx, `SELECT payload::text FROM tasks WHERE id = $1`, first).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if payload != `{"n": 1}` {
		t.Errorf("payload da primeira inserção deveria ser preservado, veio %s", payload)
	}
	if err := e.admin.QueryRow(ctx, `SELECT payload::text FROM tasks WHERE id = $1`, noKeyA).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if payload != `{}` {
		t.Errorf("payload nulo deveria virar objeto vazio, veio %s", payload)
	}
}

func TestEnqueueConcorrenteMesmaChave(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	const n = 12
	ids := make([]uuid.UUID, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ids[i], errs[i] = q.Enqueue(context.Background(), db.UnrestrictedScope(nil), queue, "tipo.a", nil, nil, "mesma-chave")
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("enfileiramento concorrente %d falhou: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("IDs divergentes: %s e %s", ids[i], ids[0])
		}
	}
	if got := e.countInQueue(queue); got != 1 {
		t.Fatalf("esperado 1 tarefa, há %d", got)
	}
}

func TestEnqueueValidaEntrada(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	ctx := context.Background()
	scope := db.UnrestrictedScope(nil)
	if _, err := q.Enqueue(ctx, scope, "", "tipo", nil, nil, ""); err == nil {
		t.Error("fila vazia deveria falhar")
	}
	if _, err := q.Enqueue(ctx, scope, e.queueName(), " ", nil, nil, ""); err == nil {
		t.Error("tipo vazio deveria falhar")
	}
	if _, err := q.Enqueue(ctx, scope, e.queueName(), "tipo", nil, make(chan int), ""); err == nil {
		t.Error("payload não serializável deveria falhar")
	}
}

func TestEnqueueRespeitaEscopo(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()
	ctx := context.Background()
	mine := dbtest.NewFixture(t, e.admin)
	theirs := dbtest.NewFixture(t, e.admin)

	// Escopo restrito enfileira para o próprio cliente.
	own, err := q.Enqueue(ctx, mine.Scope(), queue, "tipo.a", &mine.ClientID, nil, "k-cliente")
	if err != nil {
		t.Fatalf("enfileiramento no próprio escopo falhou: %v", err)
	}
	again, err := q.Enqueue(ctx, mine.Scope(), queue, "tipo.a", &mine.ClientID, nil, "k-cliente")
	if err != nil || again != own {
		t.Fatalf("repetição no escopo restrito: id=%s err=%v", again, err)
	}
	// Escopo restrito também pode enfileirar tarefa sem cliente (a política de escrita permite),
	// embora não consiga lê-la depois: a repetição com a mesma chave não cria outra tarefa, mas
	// também não tem como devolver o ID, e a transação segue válida.
	if _, err := q.Enqueue(ctx, mine.Scope(), queue, "tipo.a", nil, nil, ""); err != nil {
		t.Fatalf("enfileiramento sem cliente em escopo restrito falhou: %v", err)
	}
	if _, err := q.Enqueue(ctx, mine.Scope(), queue, "tipo.a", nil, nil, "k-sem-cliente"); err != nil {
		t.Fatalf("enfileiramento sem cliente e com chave em escopo restrito falhou: %v", err)
	}
	err = e.app.InScope(ctx, mine.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		if _, err := q.EnqueueTx(ctx, tx, queue, "tipo.a", nil, nil, "k-sem-cliente"); !errors.Is(err, ErrIdempotencyConflict) {
			return fmt.Errorf("esperado ErrIdempotencyConflict, veio %v", err)
		}
		var one int
		return tx.QueryRow(ctx, `SELECT 1`).Scan(&one)
	})
	if err != nil {
		t.Fatal(err)
	}
	// No escopo irrestrito (worker, administrador) a mesma repetição devolve o ID.
	if id, err := q.Enqueue(ctx, db.UnrestrictedScope(nil), queue, "tipo.a", nil, nil, "k-sem-cliente"); err != nil || id == uuid.Nil {
		t.Fatalf("repetição no escopo irrestrito: id=%s err=%v", id, err)
	}
	// Nunca para o cliente de outra carteira.
	if _, err := q.Enqueue(ctx, mine.Scope(), queue, "tipo.a", &theirs.ClientID, nil, ""); err == nil {
		t.Fatal("enfileirar para cliente fora do escopo deveria ser barrado pela RLS")
	}

	// Chave já usada por tarefa de outra carteira: erro claro, sem abortar a transação do chamador.
	err = e.app.InScope(ctx, theirs.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := q.EnqueueTx(ctx, tx, queue, "tipo.a", &theirs.ClientID, nil, "k-cliente")
		if !errors.Is(err, ErrIdempotencyConflict) {
			return fmt.Errorf("esperado ErrIdempotencyConflict, veio %v", err)
		}
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
			return fmt.Errorf("transação abortada pelo conflito: %w", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := e.countInQueue(queue); n != 3 {
		t.Errorf("esperado 3 tarefas, há %d", n)
	}
}

// ---------- execução ----------

func TestExecucaoComSucessoEntregaOJob(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, redisClient(t), quietLogger())
	queue := e.queueName()
	fx := dbtest.NewFixture(t, e.admin)

	got := make(chan Job, 1)
	r := NewRunner(q, fastOptions(queue))
	r.Handle("tipo.eco", func(ctx context.Context, job Job) error {
		got <- job
		return nil
	})
	startRunner(t, r)

	id, err := q.Enqueue(context.Background(), fx.Scope(), queue, "tipo.eco", &fx.ClientID,
		map[string]string{"ingestion_id": "abc"}, "eco-1")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case job := <-got:
		if job.ID != id || job.Queue != queue || job.Type != "tipo.eco" || job.Attempt != 1 || job.MaxAttempts != 5 {
			t.Errorf("job inesperado: %+v", job)
		}
		if job.ClientID == nil || *job.ClientID != fx.ClientID {
			t.Errorf("client_id não entregue: %v", job.ClientID)
		}
		var payload map[string]string
		if err := json.Unmarshal(job.Payload, &payload); err != nil || payload["ingestion_id"] != "abc" {
			t.Errorf("payload inesperado: %s (%v)", job.Payload, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("tarefa não foi executada")
	}
	row := e.waitStatus(id, "succeeded", 5*time.Second)
	if row.Attempts != 1 || row.FinishedAt == nil || row.StartedAt == nil || row.LockToken != nil || row.LastError != nil {
		t.Errorf("estado final inesperado: %+v", row)
	}
}

func TestConcorrenciaCadaTarefaExecutaUmaVez(t *testing.T) {
	e := newEnv(t)
	rdb := redisClient(t)
	q := NewQueue(e.app, rdb, quietLogger())
	queue := e.queueName()

	const tasks = 80
	const runners = 4
	var mu sync.Mutex
	runs := make(map[uuid.UUID]int, tasks)
	var total atomic.Int64

	for i := 0; i < runners; i++ {
		opts := fastOptions(queue)
		opts.Concurrency = 4
		r := NewRunner(q, opts)
		r.Handle("tipo.conta", func(ctx context.Context, job Job) error {
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			runs[job.ID]++
			mu.Unlock()
			total.Add(1)
			return nil
		})
		startRunner(t, r)
	}

	ids := make([]uuid.UUID, tasks)
	var wg sync.WaitGroup
	for i := 0; i < tasks; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, err := q.Enqueue(context.Background(), db.UnrestrictedScope(nil), queue, "tipo.conta", nil, map[string]int{"i": i}, "")
			if err != nil {
				t.Errorf("enfileiramento %d falhou: %v", i, err)
				return
			}
			ids[i] = id
		}(i)
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}

	for _, id := range ids {
		row := e.waitStatus(id, "succeeded", 30*time.Second)
		if row.Attempts != 1 {
			t.Errorf("tarefa %s com %d tentativas, esperado 1", id, row.Attempts)
		}
	}
	// Dá tempo para uma eventual execução duplicada aparecer.
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(runs) != tasks || total.Load() != tasks {
		t.Fatalf("esperado %d execuções de %d tarefas distintas; houve %d de %d", tasks, tasks, total.Load(), len(runs))
	}
	for id, n := range runs {
		if n != 1 {
			t.Errorf("tarefa %s executada %d vezes", id, n)
		}
	}
}

func TestErroAgendaNovaTentativaComBackoff(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	opts := fastOptions(queue)
	opts.BackoffBase = time.Hour
	opts.BackoffMax = 4 * time.Hour
	r := NewRunner(q, opts)
	var calls atomic.Int64
	r.Handle("tipo.falha", func(ctx context.Context, job Job) error {
		calls.Add(1)
		return errors.New("provedor indisponível em postgres://app:segredoDoBanco@host/db\ncom password=abc123")
	})
	startRunner(t, r)

	id := e.enqueue(q, Params{Queue: queue, Type: "tipo.falha"})
	deadline := time.Now().Add(10 * time.Second)
	var row taskRow
	for {
		row = e.task(id)
		if row.Status == "queued" && row.Attempts == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tarefa não voltou à fila após a falha: %+v", row)
		}
		time.Sleep(20 * time.Millisecond)
	}
	wait := row.ScheduledFor.Sub(row.Now)
	if wait < 29*time.Minute || wait > time.Hour {
		t.Errorf("primeira nova tentativa em %v, esperado entre 30min e 1h (base 1h com jitter)", wait)
	}
	if row.LockToken != nil || row.FinishedAt != nil {
		t.Errorf("tarefa reenfileirada não deveria manter trava nem data de término: %+v", row)
	}
	if row.LastError == nil || !strings.Contains(*row.LastError, "provedor indisponível") {
		t.Fatalf("last_error ausente: %v", deref(row.LastError))
	}
	if strings.Contains(*row.LastError, "segredoDoBanco") || strings.Contains(*row.LastError, "abc123") || strings.Contains(*row.LastError, "\n") {
		t.Errorf("last_error contém segredo ou quebra de linha: %q", *row.LastError)
	}
	time.Sleep(300 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Errorf("tarefa em backoff foi executada %d vezes, esperado 1", n)
	}

	// Segunda falha: o backoff dobra.
	e.adminExec(`UPDATE tasks SET scheduled_for = now() WHERE id = $1`, id)
	deadline = time.Now().Add(10 * time.Second)
	for {
		row = e.task(id)
		if row.Status == "queued" && row.Attempts == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("segunda tentativa não ocorreu: %+v", row)
		}
		time.Sleep(20 * time.Millisecond)
	}
	wait = row.ScheduledFor.Sub(row.Now)
	if wait < 59*time.Minute || wait > 2*time.Hour {
		t.Errorf("segunda nova tentativa em %v, esperado entre 1h e 2h", wait)
	}
}

func TestRetryAteOSucesso(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	r := NewRunner(q, fastOptions(queue))
	var mu sync.Mutex
	var attempts []int
	r.Handle("tipo.instavel", func(ctx context.Context, job Job) error {
		mu.Lock()
		attempts = append(attempts, job.Attempt)
		mu.Unlock()
		if job.Attempt < 3 {
			return errors.New("falha transitória")
		}
		return nil
	})
	startRunner(t, r)

	id := e.enqueue(q, Params{Queue: queue, Type: "tipo.instavel"})
	row := e.waitStatus(id, "succeeded", 15*time.Second)
	if row.Attempts != 3 || row.LastError != nil {
		t.Errorf("estado final inesperado: tentativas=%d erro=%v", row.Attempts, deref(row.LastError))
	}
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(attempts) != "[1 2 3]" {
		t.Errorf("sequência de tentativas = %v, esperado [1 2 3]", attempts)
	}
}

func TestDeadLetterAoEsgotarTentativas(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	r := NewRunner(q, fastOptions(queue))
	var calls atomic.Int64
	r.Handle("tipo.falha", func(ctx context.Context, job Job) error {
		calls.Add(1)
		return errors.New("sempre falha")
	})
	startRunner(t, r)

	id := e.enqueue(q, Params{Queue: queue, Type: "tipo.falha", MaxAttempts: 3})
	row := e.waitStatus(id, "dead_letter", 15*time.Second)
	if row.Attempts != 3 || row.FinishedAt == nil || row.LockToken != nil || deref(row.LastError) != "sempre falha" {
		t.Errorf("estado final inesperado: %+v erro=%v", row, deref(row.LastError))
	}
	time.Sleep(400 * time.Millisecond)
	if n := calls.Load(); n != 3 {
		t.Errorf("handler chamado %d vezes, esperado 3", n)
	}
}

func TestErroPermanenteVaiDiretoParaDeadLetter(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	r := NewRunner(q, fastOptions(queue))
	var calls atomic.Int64
	r.Handle("tipo.permanente", func(ctx context.Context, job Job) error {
		calls.Add(1)
		return fmt.Errorf("leitura: %w", Permanent(errors.New("arquivo não é um OFX válido")))
	})
	startRunner(t, r)

	id := e.enqueue(q, Params{Queue: queue, Type: "tipo.permanente"})
	row := e.waitStatus(id, "dead_letter", 10*time.Second)
	if row.Attempts != 1 || !strings.Contains(deref(row.LastError), "arquivo não é um OFX válido") {
		t.Errorf("estado final inesperado: tentativas=%d erro=%v", row.Attempts, deref(row.LastError))
	}
	time.Sleep(300 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Errorf("erro permanente foi repetido: %d chamadas", n)
	}
}

func TestPanicNoHandlerViraErroEORunnerSegue(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	opts := fastOptions(queue)
	opts.Concurrency = 1
	r := NewRunner(q, opts)
	r.Handle("tipo.panico", func(ctx context.Context, job Job) error {
		var m map[string]int
		m["x"] = 1
		return nil
	})
	r.Handle("tipo.ok", func(ctx context.Context, job Job) error { return nil })
	startRunner(t, r)

	bad := e.enqueue(q, Params{Queue: queue, Type: "tipo.panico", MaxAttempts: 2})
	good := e.enqueue(q, Params{Queue: queue, Type: "tipo.ok"})

	row := e.waitStatus(bad, "dead_letter", 15*time.Second)
	if row.Attempts != 2 || !strings.Contains(deref(row.LastError), "pânico no handler") {
		t.Errorf("panic deveria ser tratado como erro repetível: tentativas=%d erro=%v", row.Attempts, deref(row.LastError))
	}
	e.waitStatus(good, "succeeded", 10*time.Second)
}

func TestTipoSemHandlerEErroPermanenteClaro(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	r := NewRunner(q, fastOptions(queue))
	startRunner(t, r)

	id := e.enqueue(q, Params{Queue: queue, Type: "tipo.desconhecido"})
	row := e.waitStatus(id, "dead_letter", 10*time.Second)
	if row.Attempts != 1 || !strings.Contains(deref(row.LastError), `nenhum handler registrado para o tipo de tarefa "tipo.desconhecido"`) {
		t.Errorf("mensagem inesperada: tentativas=%d erro=%v", row.Attempts, deref(row.LastError))
	}
}

func TestTarefaHumanaEOutrasFilasNuncaSaoReivindicadas(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()
	otherQueue := e.queueName()
	fx := dbtest.NewFixture(t, e.admin)

	// Tarefa humana na fila atendida, com prioridade máxima; tarefa de sistema em fila não atendida;
	// tarefa agendada para o futuro.
	human := e.enqueue(q, Params{Queue: queue, Type: "tipo.ok", Priority: 1})
	e.adminExec(`UPDATE tasks SET assigned_to_user_id = $2 WHERE id = $1`, human, fx.UserID)
	foreign := e.enqueue(q, Params{Queue: otherQueue, Type: "tipo.ok", Priority: 1})
	future := e.enqueue(q, Params{Queue: queue, Type: "tipo.ok", Priority: 1, ScheduledFor: time.Now().Add(time.Hour)})
	// Tarefa humana "em andamento" com data vencida não pode ser tomada como trava expirada.
	humanRunning := e.enqueue(q, Params{Queue: queue, Type: "tipo.ok", Priority: 1})
	e.adminExec(`UPDATE tasks SET assigned_to_user_id = $2, status = 'running', attempts = 5,
	                    scheduled_for = now() - interval '1 hour' WHERE id = $1`, humanRunning, fx.UserID)

	var mu sync.Mutex
	var seen []uuid.UUID
	r := NewRunner(q, fastOptions(queue))
	r.Handle("tipo.ok", func(ctx context.Context, job Job) error {
		mu.Lock()
		seen = append(seen, job.ID)
		mu.Unlock()
		return nil
	})
	startRunner(t, r)

	sentinel := e.enqueue(q, Params{Queue: queue, Type: "tipo.ok", Priority: 500})
	e.waitStatus(sentinel, "succeeded", 10*time.Second)
	time.Sleep(300 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] != sentinel {
		t.Fatalf("o runner executou tarefas que não devia: %v", seen)
	}
	for name, id := range map[string]uuid.UUID{"humana": human, "outra fila": foreign, "futura": future} {
		if row := e.task(id); row.Status != "queued" || row.Attempts != 0 || row.LockToken != nil {
			t.Errorf("tarefa %s foi tocada: %+v", name, row)
		}
	}
	if row := e.task(humanRunning); row.Status != "running" || row.Attempts != 5 {
		t.Errorf("tarefa humana em andamento foi tocada: %+v", row)
	}
}

func TestOrdemPorPrioridadeEAgendamento(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	base := time.Now().Add(-time.Hour)
	low := e.enqueue(q, Params{Queue: queue, Type: "t", Priority: 200, ScheduledFor: base})
	lateHigh := e.enqueue(q, Params{Queue: queue, Type: "t", Priority: 10, ScheduledFor: base.Add(10 * time.Minute)})
	earlyHigh := e.enqueue(q, Params{Queue: queue, Type: "t", Priority: 10, ScheduledFor: base})
	normal := e.enqueue(q, Params{Queue: queue, Type: "t", ScheduledFor: base})

	var mu sync.Mutex
	var order []uuid.UUID
	opts := fastOptions(queue)
	opts.Concurrency = 1
	r := NewRunner(q, opts)
	r.Handle("t", func(ctx context.Context, job Job) error {
		mu.Lock()
		order = append(order, job.ID)
		mu.Unlock()
		return nil
	})
	startRunner(t, r)

	for _, id := range []uuid.UUID{low, lateHigh, earlyHigh, normal} {
		e.waitStatus(id, "succeeded", 10*time.Second)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []uuid.UUID{earlyHigh, lateHigh, normal, low}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Errorf("ordem de execução = %v, esperado %v", order, want)
	}
}

// ---------- trava, heartbeat e recuperação ----------

func TestRecuperaTarefaComTravaExpirada(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	// Worker "morto": a tarefa ficou running com a trava vencida.
	orphan := e.enqueue(q, Params{Queue: queue, Type: "tipo.ok"})
	e.adminExec(`UPDATE tasks SET status = 'running', attempts = 1, lock_token = 'worker-morto',
	                    started_at = now() - interval '10 minutes', scheduled_for = now() - interval '1 minute'
	              WHERE id = $1`, orphan)
	// Trava ainda válida de outro worker vivo: não pode ser tomada.
	alive := e.enqueue(q, Params{Queue: queue, Type: "tipo.ok"})
	e.adminExec(`UPDATE tasks SET status = 'running', attempts = 1, lock_token = 'worker-vivo',
	                    started_at = now(), scheduled_for = now() + interval '10 minutes'
	              WHERE id = $1`, alive)
	// Trava vencida com tentativas esgotadas: vai para dead_letter sem executar.
	exhausted := e.enqueue(q, Params{Queue: queue, Type: "tipo.ok", MaxAttempts: 2})
	e.adminExec(`UPDATE tasks SET status = 'running', attempts = 2, lock_token = 'worker-morto',
	                    scheduled_for = now() - interval '1 minute' WHERE id = $1`, exhausted)

	var mu sync.Mutex
	seen := map[uuid.UUID]int{}
	r := NewRunner(q, fastOptions(queue))
	r.Handle("tipo.ok", func(ctx context.Context, job Job) error {
		mu.Lock()
		seen[job.ID] = job.Attempt
		mu.Unlock()
		return nil
	})
	startRunner(t, r)

	row := e.waitStatus(orphan, "succeeded", 10*time.Second)
	if row.Attempts != 2 {
		t.Errorf("tarefa recuperada deveria estar na tentativa 2, está em %d", row.Attempts)
	}
	dead := e.waitStatus(exhausted, "dead_letter", 10*time.Second)
	if dead.Attempts != 2 || dead.LockToken != nil || !strings.Contains(deref(dead.LastError), "trava expirada") {
		t.Errorf("tarefa esgotada: %+v erro=%v", dead, deref(dead.LastError))
	}
	time.Sleep(300 * time.Millisecond)
	if row := e.task(alive); row.Status != "running" || deref(row.LockToken) != "worker-vivo" || row.Attempts != 1 {
		t.Errorf("tarefa com trava válida foi tocada: %+v", row)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[orphan] != 2 {
		t.Errorf("execuções inesperadas: %v", seen)
	}
}

func TestWorkerMortoTemTarefaAssumidaPorOutro(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	// Um "worker" reivindica a tarefa e some sem renovar a trava (processo morto).
	dead := NewRunner(q, RunnerOptions{Queues: []string{queue}, VisibilityTimeout: 400 * time.Millisecond})
	id := e.enqueue(q, Params{Queue: queue, Type: "tipo.ok"})
	c, ok, err := dead.claim(context.Background())
	if err != nil || !ok || c.job.ID != id {
		t.Fatalf("reivindicação inicial falhou: ok=%v err=%v", ok, err)
	}
	// Enquanto a trava vale, ninguém mais pega.
	if _, again, err := dead.claim(context.Background()); err != nil || again {
		t.Fatalf("tarefa com trava válida foi reivindicada de novo: ok=%v err=%v", again, err)
	}

	got := make(chan Job, 1)
	r := NewRunner(q, fastOptions(queue))
	r.Handle("tipo.ok", func(ctx context.Context, job Job) error {
		got <- job
		return nil
	})
	startRunner(t, r)

	select {
	case job := <-got:
		if job.ID != id || job.Attempt != 2 {
			t.Errorf("job inesperado: %+v", job)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("tarefa do worker morto não foi assumida")
	}
	e.waitStatus(id, "succeeded", 5*time.Second)

	// O worker antigo "ressuscita" e tenta concluir com o token velho: não tem efeito.
	applied, err := dead.finalize(`
		UPDATE tasks SET status = 'dead_letter', lock_token = NULL
		 WHERE id = $1 AND lock_token = $2 AND status = 'running'`, c.job.ID, c.token)
	if err != nil || applied {
		t.Fatalf("conclusão com trava antiga não deveria ter efeito: applied=%v err=%v", applied, err)
	}
	if row := e.task(id); row.Status != "succeeded" {
		t.Errorf("estado alterado por worker sem trava: %+v", row)
	}
}

func TestHeartbeatMantemTarefaLongaComUmUnicoWorker(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	var calls atomic.Int64
	for i := 0; i < 2; i++ {
		opts := fastOptions(queue)
		opts.VisibilityTimeout = 450 * time.Millisecond
		r := NewRunner(q, opts)
		r.Handle("tipo.longa", func(ctx context.Context, job Job) error {
			calls.Add(1)
			select {
			case <-time.After(2 * time.Second):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		startRunner(t, r)
	}

	id := e.enqueue(q, Params{Queue: queue, Type: "tipo.longa"})
	row := e.waitStatus(id, "succeeded", 15*time.Second)
	if row.Attempts != 1 || calls.Load() != 1 {
		t.Errorf("tarefa longa deveria rodar uma única vez: tentativas=%d chamadas=%d", row.Attempts, calls.Load())
	}
}

func TestTravaPerdidaNaoPermiteConcluir(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	opts := fastOptions(queue)
	opts.VisibilityTimeout = 300 * time.Millisecond
	r := NewRunner(q, opts)
	started := make(chan uuid.UUID, 1)
	canceled := make(chan struct{})
	r.Handle("tipo.roubada", func(ctx context.Context, job Job) error {
		started <- job.ID
		select {
		case <-ctx.Done():
			close(canceled)
		case <-time.After(10 * time.Second):
		}
		// Mesmo devolvendo sucesso, quem perdeu a trava não pode concluir a tarefa.
		return nil
	})
	startRunner(t, r)

	id := e.enqueue(q, Params{Queue: queue, Type: "tipo.roubada"})
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("tarefa não iniciou")
	}
	// Outro worker assumiu a tarefa (trava nova, ainda válida).
	e.adminExec(`UPDATE tasks SET lock_token = 'outro-worker', scheduled_for = now() + interval '10 minutes' WHERE id = $1`, id)

	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("handler não foi cancelado após a perda da trava")
	}
	time.Sleep(300 * time.Millisecond)
	row := e.task(id)
	if row.Status != "running" || deref(row.LockToken) != "outro-worker" || row.Attempts != 1 {
		t.Errorf("worker sem trava alterou a tarefa: %+v token=%v", row, deref(row.LockToken))
	}
}

func TestJobTimeoutCancelaOHandler(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	opts := fastOptions(queue)
	opts.JobTimeout = 150 * time.Millisecond
	r := NewRunner(q, opts)
	r.Handle("tipo.lenta", func(ctx context.Context, job Job) error {
		<-ctx.Done()
		return ctx.Err()
	})
	startRunner(t, r)

	id := e.enqueue(q, Params{Queue: queue, Type: "tipo.lenta", MaxAttempts: 1})
	row := e.waitStatus(id, "dead_letter", 10*time.Second)
	if !strings.Contains(deref(row.LastError), "deadline exceeded") {
		t.Errorf("erro inesperado: %v", deref(row.LastError))
	}
}

// ---------- desligamento ----------

func TestDesligamentoGraciosoEsperaOHandler(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	opts := fastOptions(queue)
	opts.ShutdownGrace = 10 * time.Second
	r := NewRunner(q, opts)
	started := make(chan struct{})
	var sawCancel atomic.Bool
	r.Handle("tipo.media", func(ctx context.Context, job Job) error {
		close(started)
		select {
		case <-time.After(600 * time.Millisecond):
		case <-ctx.Done():
			sawCancel.Store(true)
		}
		return nil
	})
	stop := startRunner(t, r)

	id := e.enqueue(q, Params{Queue: queue, Type: "tipo.media"})
	waiting := e.enqueue(q, Params{Queue: queue, Type: "tipo.media", ScheduledFor: time.Now().Add(300 * time.Millisecond)})
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("tarefa não iniciou")
	}
	elapsed := stop()

	if sawCancel.Load() {
		t.Error("o handler foi cancelado antes do fim do prazo de carência")
	}
	if elapsed < 400*time.Millisecond || elapsed > 5*time.Second {
		t.Errorf("Run retornou em %v; deveria esperar o handler (~600ms) e não o prazo inteiro", elapsed)
	}
	if row := e.task(id); row.Status != "succeeded" || row.Attempts != 1 {
		t.Errorf("tarefa em curso deveria ter concluído: %+v", row)
	}
	// Depois do pedido de desligamento nada novo é reivindicado.
	time.Sleep(500 * time.Millisecond)
	if row := e.task(waiting); row.Status != "queued" || row.Attempts != 0 {
		t.Errorf("tarefa reivindicada após o desligamento: %+v", row)
	}
}

func TestDesligamentoDevolveOQueNaoTerminouSemConsumirTentativa(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	opts := fastOptions(queue)
	opts.ShutdownGrace = 300 * time.Millisecond
	r := NewRunner(q, opts)
	started := make(chan struct{}, 2)
	unblock := make(chan struct{})
	// Um handler que respeita o contexto e outro que o ignora (preso em E/S, por exemplo).
	r.Handle("tipo.coopera", func(ctx context.Context, job Job) error {
		started <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	})
	r.Handle("tipo.teimoso", func(ctx context.Context, job Job) error {
		started <- struct{}{}
		<-unblock
		return nil
	})
	stop := startRunner(t, r)

	polite := e.enqueue(q, Params{Queue: queue, Type: "tipo.coopera"})
	stubborn := e.enqueue(q, Params{Queue: queue, Type: "tipo.teimoso"})
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("tarefas não iniciaram")
		}
	}
	elapsed := stop()
	if elapsed < 250*time.Millisecond || elapsed > 300*time.Millisecond+forcedStopWait+3*time.Second {
		t.Errorf("Run retornou em %v, fora do esperado para carência de 300ms", elapsed)
	}

	for name, id := range map[string]uuid.UUID{"cooperativa": polite, "teimosa": stubborn} {
		row := e.task(id)
		if row.Status != "queued" || row.Attempts != 0 || row.LockToken != nil || row.StartedAt != nil {
			t.Errorf("tarefa %s deveria voltar à fila sem tentativa consumida: %+v", name, row)
		}
		if row.ScheduledFor.After(row.Now) {
			t.Errorf("tarefa %s devolvida deveria estar imediatamente elegível", name)
		}
	}

	// O handler teimoso termina depois: como já não tem a trava, não conclui nada.
	close(unblock)
	time.Sleep(400 * time.Millisecond)
	if row := e.task(stubborn); row.Status != "queued" || row.Attempts != 0 {
		t.Errorf("handler tardio alterou tarefa já devolvida: %+v", row)
	}

	// Um novo runner retoma as tarefas na tentativa 1.
	r2 := NewRunner(q, fastOptions(queue))
	attempts := make(chan int, 2)
	ok := func(ctx context.Context, job Job) error { attempts <- job.Attempt; return nil }
	r2.Handle("tipo.coopera", ok)
	r2.Handle("tipo.teimoso", ok)
	startRunner(t, r2)
	e.waitStatus(polite, "succeeded", 10*time.Second)
	e.waitStatus(stubborn, "succeeded", 10*time.Second)
	for i := 0; i < 2; i++ {
		if a := <-attempts; a != 1 {
			t.Errorf("tarefa retomada na tentativa %d, esperado 1", a)
		}
	}
}

func TestRunNaoPodeSerChamadoDuasVezesAoMesmoTempo(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	r := NewRunner(q, fastOptions(e.queueName()))
	startRunner(t, r)
	time.Sleep(100 * time.Millisecond)
	if err := r.Run(context.Background()); err == nil {
		t.Error("segundo Run simultâneo deveria devolver erro")
	}
}

// ---------- Redis ----------

func TestFuncionaSemRedis(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()

	r := NewRunner(q, fastOptions(queue))
	r.Handle("tipo.ok", func(ctx context.Context, job Job) error { return nil })
	startRunner(t, r)

	id, err := q.Enqueue(context.Background(), db.UnrestrictedScope(nil), queue, "tipo.ok", nil, nil, "")
	if err != nil {
		t.Fatalf("enfileiramento sem Redis falhou: %v", err)
	}
	e.waitStatus(id, "succeeded", 10*time.Second)
}

func TestFuncionaComRedisForaDoAr(t *testing.T) {
	e := newEnv(t)
	// Porta sem serviço: toda operação no Redis falha.
	down := redis.NewClient(&redis.Options{
		Addr: "127.0.0.1:1", DialTimeout: 200 * time.Millisecond, MaxRetries: -1,
	})
	t.Cleanup(func() { _ = down.Close() })
	q := NewQueue(e.app, down, quietLogger())
	queue := e.queueName()

	r := NewRunner(q, fastOptions(queue))
	r.Handle("tipo.ok", func(ctx context.Context, job Job) error { return nil })
	stop := startRunner(t, r)

	start := time.Now()
	id, err := q.Enqueue(context.Background(), db.UnrestrictedScope(nil), queue, "tipo.ok", nil, nil, "")
	if err != nil {
		t.Fatalf("enfileiramento com Redis fora do ar falhou: %v", err)
	}
	if d := time.Since(start); d > 2*notifyTimeout {
		t.Errorf("enfileiramento ficou preso no Redis por %v", d)
	}
	e.waitStatus(id, "succeeded", 10*time.Second)
	if elapsed := stop(); elapsed > 5*time.Second {
		t.Errorf("desligamento com Redis fora do ar levou %v", elapsed)
	}
}

func TestNotificacaoPeloRedisAcordaOWorker(t *testing.T) {
	e := newEnv(t)
	rdb := redisClient(t)
	q := NewQueue(e.app, rdb, quietLogger())
	queue := e.queueName()

	// Polling longo: só a notificação explica uma execução rápida.
	opts := fastOptions(queue)
	opts.PollInterval = 60 * time.Second
	r := NewRunner(q, opts)
	done := make(chan struct{}, 1)
	r.Handle("tipo.ok", func(ctx context.Context, job Job) error {
		done <- struct{}{}
		return nil
	})
	startRunner(t, r)

	// Espera o runner estar inscrito no canal da fila.
	deadline := time.Now().Add(10 * time.Second)
	for {
		subs, err := rdb.PubSubNumSub(context.Background(), wakeChannel(queue)).Result()
		if err != nil {
			t.Fatalf("consulta de inscritos falhou: %v", err)
		}
		if subs[wakeChannel(queue)] >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("runner não se inscreveu no canal de notificação")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Garante que os workers já fizeram a primeira consulta e estão dormindo.
	time.Sleep(300 * time.Millisecond)

	start := time.Now()
	// Caminho do contrato: EnqueueTx na transação do chamador e Notify depois do commit.
	var id uuid.UUID
	err := e.app.InScope(context.Background(), db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = q.EnqueueTx(ctx, tx, queue, "tipo.ok", nil, nil, "")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("tarefa executou antes da notificação: o teste não isola o despertar")
	default:
	}
	q.Notify(context.Background(), queue)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("worker não acordou com a notificação (%v)", time.Since(start))
	}
	e.waitStatus(id, "succeeded", 5*time.Second)
}

// ---------- reprocessamento de fila ----------

func TestReprocessamentoDeDeadLetter(t *testing.T) {
	e := newEnv(t)
	q := NewQueue(e.app, nil, quietLogger())
	queue := e.queueName()
	fx := dbtest.NewFixture(t, e.admin)
	other := dbtest.NewFixture(t, e.admin)

	var healthy atomic.Bool
	var calls atomic.Int64
	r := NewRunner(q, fastOptions(queue))
	r.Handle("tipo.reprocessa", func(ctx context.Context, job Job) error {
		calls.Add(1)
		if !healthy.Load() {
			return errors.New("dependência fora do ar")
		}
		return nil
	})
	startRunner(t, r)

	manual := e.enqueue(q, Params{Queue: queue, Type: "tipo.reprocessa", MaxAttempts: 2, ClientID: &fx.ClientID})
	viaAPI := e.enqueue(q, Params{Queue: queue, Type: "tipo.reprocessa", MaxAttempts: 2, ClientID: &fx.ClientID})
	e.waitStatus(manual, "dead_letter", 15*time.Second)
	e.waitStatus(viaAPI, "dead_letter", 15*time.Second)
	if n := calls.Load(); n != 4 {
		t.Fatalf("esperado 4 execuções antes do reprocessamento, houve %d", n)
	}
	time.Sleep(300 * time.Millisecond)
	if n := calls.Load(); n != 4 {
		t.Fatalf("tarefa em dead_letter voltou a rodar sozinha: %d execuções", n)
	}

	healthy.Store(true)

	// Reprocessamento manual, direto na tabela: basta voltar o status para queued.
	e.adminExec(`UPDATE tasks SET status = 'queued', scheduled_for = now() WHERE id = $1`, manual)
	row := e.waitStatus(manual, "succeeded", 10*time.Second)
	if row.Attempts != 3 || row.LastError != nil {
		t.Errorf("reprocessamento manual: tentativas=%d erro=%v", row.Attempts, deref(row.LastError))
	}

	// Reprocessamento pela fila: fora do escopo a tarefa não existe; no escopo, volta zerada.
	if err := q.Requeue(context.Background(), other.Scope(), viaAPI); !errors.Is(err, ErrNotRequeueable) {
		t.Fatalf("Requeue fora do escopo: esperado ErrNotRequeueable, veio %v", err)
	}
	if row := e.task(viaAPI); row.Status != "dead_letter" {
		t.Fatalf("tarefa alterada por escopo alheio: %+v", row)
	}
	if err := q.Requeue(context.Background(), fx.Scope(), viaAPI); err != nil {
		t.Fatalf("Requeue falhou: %v", err)
	}
	row = e.waitStatus(viaAPI, "succeeded", 10*time.Second)
	if row.Attempts != 1 {
		t.Errorf("Requeue deveria zerar as tentativas: %d", row.Attempts)
	}
	// Tarefa concluída não é reenfileirável.
	if err := q.Requeue(context.Background(), fx.Scope(), viaAPI); !errors.Is(err, ErrNotRequeueable) {
		t.Errorf("Requeue de tarefa concluída: esperado ErrNotRequeueable, veio %v", err)
	}
	if n := calls.Load(); n != 6 {
		t.Errorf("esperado 6 execuções no total, houve %d", n)
	}
}

// ---------- log ----------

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

func TestLogEstruturadoSemPayload(t *testing.T) {
	e := newEnv(t)
	out := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	q := NewQueue(e.app, nil, logger)
	queue := e.queueName()

	r := NewRunner(q, fastOptions(queue))
	r.Handle("tipo.ok", func(ctx context.Context, job Job) error { return nil })
	r.Handle("tipo.falha", func(ctx context.Context, job Job) error { return Permanent(errors.New("linha 3 inválida")) })
	stop := startRunner(t, r)

	const marker = "CONTEUDO-SIGILOSO-DO-PAYLOAD"
	okID := e.enqueue(q, Params{Queue: queue, Type: "tipo.ok", Payload: map[string]string{"conta": marker}})
	failID := e.enqueue(q, Params{Queue: queue, Type: "tipo.falha", Payload: map[string]string{"conta": marker}})
	e.waitStatus(okID, "succeeded", 10*time.Second)
	e.waitStatus(failID, "dead_letter", 10*time.Second)
	stop()

	logs := out.String()
	if strings.Contains(logs, marker) {
		t.Fatal("o payload da tarefa apareceu no log")
	}
	found := map[uuid.UUID]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("linha de log não é JSON: %q", line)
		}
		if entry["msg"] != "tarefa executada" {
			continue
		}
		id, err := uuid.Parse(fmt.Sprint(entry["tarefa_id"]))
		if err != nil {
			t.Fatalf("tarefa_id ausente no log: %v", entry)
		}
		found[id] = entry
	}
	okEntry, failEntry := found[okID], found[failID]
	if okEntry == nil || failEntry == nil {
		t.Fatalf("execuções não registradas em log: %s", logs)
	}
	for _, key := range []string{"fila", "tipo", "tarefa_id", "tentativa", "max_tentativas", "duracao_ms", "resultado"} {
		if _, ok := okEntry[key]; !ok {
			t.Errorf("campo %q ausente no log de execução: %v", key, okEntry)
		}
	}
	if okEntry["fila"] != queue || okEntry["tipo"] != "tipo.ok" || okEntry["resultado"] != "sucesso" || okEntry["tentativa"] != float64(1) {
		t.Errorf("log de sucesso inesperado: %v", okEntry)
	}
	if failEntry["resultado"] != "dead_letter" || failEntry["erro"] != "linha 3 inválida" || failEntry["level"] != "ERROR" {
		t.Errorf("log de falha inesperado: %v", failEntry)
	}
}
