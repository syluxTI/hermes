package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// Job é a tarefa entregue ao handler. Attempt começa em 1.
type Job struct {
	ID          uuid.UUID
	Queue, Type string
	ClientID    *uuid.UUID
	Payload     json.RawMessage
	Attempt     int
	MaxAttempts int
}

// Handler executa uma tarefa. A entrega é "ao menos uma vez": o handler precisa ser idempotente.
// Devolver erro agenda nova tentativa; jobs.Permanent(err) manda direto para dead_letter.
// O contexto é cancelado se a trava da tarefa for perdida, se JobTimeout estourar ou no fim do
// prazo de desligamento.
type Handler func(ctx context.Context, job Job) error

// RunnerOptions configura o Runner. Valores zero ou negativos usam o padrão indicado.
type RunnerOptions struct {
	// Queues são as filas atendidas. Obrigatório.
	Queues []string
	// Concurrency é o número de tarefas simultâneas. Padrão: 4.
	Concurrency int
	// PollInterval é o intervalo de consulta ao banco quando não há notificação. Padrão: 5s.
	PollInterval time.Duration
	// VisibilityTimeout é a validade da trava de uma tarefa em execução; o runner a renova a cada
	// terço desse prazo. Se o worker morrer, a tarefa volta à fila quando a trava vence. Padrão: 2min.
	VisibilityTimeout time.Duration
	// ShutdownGrace é quanto Run espera os handlers em curso depois que o contexto encerra. Padrão: 30s.
	ShutdownGrace time.Duration
	// BackoffBase é a espera antes da segunda tentativa; dobra a cada falha. Padrão: 5s.
	BackoffBase time.Duration
	// BackoffMax é o teto do backoff. Padrão: 15min.
	BackoffMax time.Duration
	// JobTimeout limita a duração de cada execução (o contexto do handler expira). Padrão: sem limite.
	JobTimeout time.Duration
	// Observer, se definido, é chamado ao fim de cada execução com fila, tipo, resultado
	// ("sucesso", "nova_tentativa", "dead_letter", "devolvida", "trava_perdida") e duração.
	// Serve às métricas; não pode bloquear nem influencia o resultado da tarefa.
	Observer func(queue, taskType, outcome string, duration time.Duration)
}

func (o RunnerOptions) withDefaults() RunnerOptions {
	if o.Concurrency <= 0 {
		o.Concurrency = 4
	}
	if o.PollInterval <= 0 {
		o.PollInterval = 5 * time.Second
	}
	if o.VisibilityTimeout <= 0 {
		o.VisibilityTimeout = 2 * time.Minute
	}
	if o.ShutdownGrace <= 0 {
		o.ShutdownGrace = 30 * time.Second
	}
	if o.BackoffBase <= 0 {
		o.BackoffBase = 5 * time.Second
	}
	if o.BackoffMax <= 0 {
		o.BackoffMax = 15 * time.Minute
	}
	if o.BackoffMax < o.BackoffBase {
		o.BackoffMax = o.BackoffBase
	}
	return o
}

const (
	dbOpTimeout       = 15 * time.Second
	finalizeAttempts  = 3
	forcedStopWait    = 2 * time.Second
	expiredLockReason = "trava expirada sem conclusão depois de esgotar as tentativas (worker interrompido)"
)

// Runner reivindica e executa tarefas das filas configuradas.
type Runner struct {
	q    *Queue
	opts RunnerOptions

	mu       sync.RWMutex
	handlers map[string]Handler

	running atomic.Bool
	forced  atomic.Bool

	inFlightMu sync.Mutex
	inFlight   map[uuid.UUID]claimed
}

type claimed struct {
	job   Job
	token string
}

// NewRunner cria o runner. Registre os handlers com Handle antes de chamar Run.
func NewRunner(q *Queue, opts RunnerOptions) *Runner {
	return &Runner{
		q:        q,
		opts:     opts.withDefaults(),
		handlers: make(map[string]Handler),
		inFlight: make(map[uuid.UUID]claimed),
	}
}

// Handle registra o handler de um tipo de tarefa. Registrar de novo substitui o anterior.
func (r *Runner) Handle(taskType string, h Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[taskType] = h
}

// Run bloqueia até o contexto encerrar. No desligamento para de reivindicar, espera os handlers em
// curso até ShutdownGrace e devolve à fila o que não terminou, sem consumir a tentativa.
func (r *Runner) Run(ctx context.Context) error {
	if len(r.opts.Queues) == 0 {
		return errors.New("runner sem filas configuradas")
	}
	if !r.running.CompareAndSwap(false, true) {
		return errors.New("runner já está em execução")
	}
	defer r.running.Store(false)
	r.forced.Store(false)

	log := r.q.logger
	log.Info("runner de tarefas iniciado",
		slog.Any("filas", r.opts.Queues), slog.Int("concorrencia", r.opts.Concurrency),
		slog.Bool("redis", r.q.redis != nil))

	// Os handlers não herdam o cancelamento de ctx: no desligamento eles ganham o prazo de carência.
	handlersCtx, cancelHandlers := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelHandlers()

	wakes := make([]chan struct{}, r.opts.Concurrency)
	for i := range wakes {
		wakes[i] = make(chan struct{}, 1)
	}
	listenerDone := make(chan struct{})
	go func() {
		defer close(listenerDone)
		r.listen(ctx, wakes)
	}()

	var wg sync.WaitGroup
	for i := 0; i < r.opts.Concurrency; i++ {
		wg.Add(1)
		go func(wake <-chan struct{}) {
			defer wg.Done()
			r.worker(ctx, handlersCtx, wake)
		}(wakes[i])
	}
	workersDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(workersDone)
	}()

	<-ctx.Done()
	<-listenerDone

	grace := time.NewTimer(r.opts.ShutdownGrace)
	defer grace.Stop()
	select {
	case <-workersDone:
		log.Info("runner de tarefas encerrado")
		return nil
	case <-grace.C:
	}

	// Prazo esgotado: cancela os handlers e devolve à fila o que ainda estiver em curso.
	r.forced.Store(true)
	cancelHandlers()
	stop := time.NewTimer(forcedStopWait)
	defer stop.Stop()
	select {
	case <-workersDone:
	case <-stop.C:
	}
	pending := r.snapshotInFlight()
	for _, c := range pending {
		r.release(c, "desligamento")
	}
	log.Warn("runner de tarefas encerrado com tarefas devolvidas à fila", slog.Int("devolvidas", len(pending)))
	return nil
}

// listen repassa as notificações do Redis aos workers. Sem Redis, ou com ele fora do ar, não faz nada:
// o polling cobre. A reconexão é feita pelo próprio cliente Redis.
func (r *Runner) listen(ctx context.Context, wakes []chan struct{}) {
	if r.q.redis == nil {
		return
	}
	channels := make([]string, 0, len(r.opts.Queues))
	for _, queue := range r.opts.Queues {
		channels = append(channels, wakeChannel(queue))
	}
	sub := r.q.redis.Subscribe(ctx, channels...)
	defer sub.Close()
	messages := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-messages:
			if !ok {
				return
			}
			for _, wake := range wakes {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		}
	}
}

func (r *Runner) worker(ctx, handlersCtx context.Context, wake <-chan struct{}) {
	for ctx.Err() == nil {
		c, ok, err := r.claim(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.q.logger.Error("reivindicação de tarefa falhou", slog.String("erro", sanitizeError(err.Error())))
			r.sleep(ctx, wake, false)
			continue
		}
		if !ok {
			r.sleep(ctx, wake, true)
			continue
		}
		if ctx.Err() != nil {
			// O desligamento chegou entre a reivindicação e a execução: devolve sem executar.
			r.release(c, "desligamento")
			return
		}
		r.execute(handlersCtx, c)
	}
}

// sleep espera a notificação, o intervalo de polling (com variação, para os workers não consultarem
// o banco todos no mesmo instante) ou o encerramento.
func (r *Runner) sleep(ctx context.Context, wake <-chan struct{}, wakeable bool) {
	interval := r.opts.PollInterval
	interval += time.Duration(rand.Int64N(int64(interval)/5 + 1))
	timer := time.NewTimer(interval)
	defer timer.Stop()
	if !wakeable {
		wake = nil
	}
	select {
	case <-ctx.Done():
	case <-wake:
	case <-timer.C:
	}
}

// claim reivindica uma tarefa elegível: enfileirada e vencida, ou em execução com a trava expirada.
// Tarefas humanas (assigned_to_user_id) e de outras filas nunca entram.
func (r *Runner) claim(ctx context.Context) (claimed, bool, error) {
	if err := ctx.Err(); err != nil {
		return claimed{}, false, err
	}
	// A reivindicação não é interrompida pelo desligamento: um commit de resultado incerto deixaria
	// a tarefa travada até a trava vencer, consumindo uma tentativa à toa.
	opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dbOpTimeout)
	defer cancel()

	var c claimed
	found := false
	type expired struct {
		id          uuid.UUID
		queue       string
		taskType    string
		attempts    int
		maxAttempts int
	}
	var dead []expired

	err := r.q.database.InScope(opCtx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		// Trava expirada com tentativas esgotadas: não há mais o que repetir.
		rows, err := tx.Query(ctx, `
			UPDATE tasks
			   SET status = 'dead_letter', finished_at = now(), lock_token = NULL, last_error = $2
			 WHERE queue = ANY($1) AND status = 'running' AND scheduled_for <= now()
			   AND attempts >= max_attempts AND assigned_to_user_id IS NULL
			RETURNING id, queue, task_type, attempts, max_attempts`, r.opts.Queues, expiredLockReason)
		if err != nil {
			return err
		}
		dead, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (expired, error) {
			var e expired
			err := row.Scan(&e.id, &e.queue, &e.taskType, &e.attempts, &e.maxAttempts)
			return e, err
		})
		if err != nil {
			return err
		}

		var payload []byte
		err = tx.QueryRow(ctx, `
			WITH candidata AS (
				SELECT id FROM tasks
				 WHERE queue = ANY($1)
				   AND assigned_to_user_id IS NULL
				   AND scheduled_for <= now()
				   AND (status = 'queued' OR (status = 'running' AND attempts < max_attempts))
				 ORDER BY priority, scheduled_for, created_at
				 LIMIT 1
				   FOR UPDATE SKIP LOCKED
			)
			UPDATE tasks t
			   SET status = 'running', started_at = now(), finished_at = NULL,
			       attempts = t.attempts + 1, lock_token = gen_random_uuid()::text,
			       scheduled_for = now() + $2 * interval '1 second'
			  FROM candidata
			 WHERE t.id = candidata.id
			RETURNING t.id, t.queue, t.task_type, t.client_id, t.payload, t.attempts, t.max_attempts, t.lock_token`,
			r.opts.Queues, r.opts.VisibilityTimeout.Seconds()).
			Scan(&c.job.ID, &c.job.Queue, &c.job.Type, &c.job.ClientID, &payload,
				&c.job.Attempt, &c.job.MaxAttempts, &c.token)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		c.job.Payload = payload
		found = true
		return nil
	})
	if err != nil {
		return claimed{}, false, err
	}
	for _, e := range dead {
		r.q.logger.Error("tarefa movida para dead_letter por trava expirada",
			slog.String("fila", e.queue), slog.String("tipo", e.taskType), slog.String("tarefa_id", e.id.String()),
			slog.Int("tentativa", e.attempts), slog.Int("max_tentativas", e.maxAttempts),
			slog.String("resultado", "dead_letter"))
	}
	if found {
		r.track(c)
	}
	return c, found, nil
}

func (r *Runner) execute(handlersCtx context.Context, c claimed) {
	defer r.untrack(c.job.ID)

	jobCtx, cancelJob := context.WithCancel(handlersCtx)
	if r.opts.JobTimeout > 0 {
		jobCtx, cancelJob = context.WithTimeout(handlersCtx, r.opts.JobTimeout)
	}
	defer cancelJob()

	var lockLost atomic.Bool
	stopHeartbeat := make(chan struct{})
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		r.heartbeat(c, stopHeartbeat, &lockLost, cancelJob)
	}()

	start := time.Now()
	err := r.invoke(jobCtx, c.job)
	duration := time.Since(start)
	close(stopHeartbeat)
	<-heartbeatDone

	attrs := []any{
		slog.String("fila", c.job.Queue), slog.String("tipo", c.job.Type),
		slog.String("tarefa_id", c.job.ID.String()),
		slog.Int("tentativa", c.job.Attempt), slog.Int("max_tentativas", c.job.MaxAttempts),
		slog.Int64("duracao_ms", duration.Milliseconds()),
	}
	if c.job.ClientID != nil {
		attrs = append(attrs, slog.String("cliente_id", c.job.ClientID.String()))
	}
	log := r.q.logger
	observe := func(outcome string) {
		if r.opts.Observer != nil {
			r.opts.Observer(c.job.Queue, c.job.Type, outcome, duration)
		}
	}

	if lockLost.Load() {
		// Outro worker já assumiu a tarefa (ou ela foi alterada por fora): o resultado daqui não vale.
		log.Warn("tarefa executada", append(attrs, slog.String("resultado", "trava_perdida"))...)
		observe("trava_perdida")
		return
	}
	if err == nil {
		ok, dbErr := r.finalize(`
			UPDATE tasks
			   SET status = 'succeeded', finished_at = now(), lock_token = NULL, last_error = NULL
			 WHERE id = $1 AND lock_token = $2 AND status = 'running'`, c.job.ID, c.token)
		r.logOutcome(log, slog.LevelInfo, "sucesso", attrs, ok, dbErr)
		observe("sucesso")
		return
	}

	message := sanitizeError(err.Error())
	attrs = append(attrs, slog.String("erro", message))

	if r.forced.Load() && !IsPermanent(err) {
		// O handler foi interrompido pelo fim do prazo de desligamento: a tentativa não conta.
		ok, dbErr := r.releaseTask(c)
		r.logOutcome(log, slog.LevelWarn, "devolvida", attrs, ok, dbErr)
		observe("devolvida")
		return
	}

	if IsPermanent(err) || c.job.Attempt >= c.job.MaxAttempts {
		ok, dbErr := r.finalize(`
			UPDATE tasks
			   SET status = 'dead_letter', finished_at = now(), lock_token = NULL, last_error = $3
			 WHERE id = $1 AND lock_token = $2 AND status = 'running'`, c.job.ID, c.token, message)
		r.logOutcome(log, slog.LevelError, "dead_letter", attrs, ok, dbErr)
		observe("dead_letter")
		return
	}

	delay := r.backoff(c.job.Attempt)
	attrs = append(attrs, slog.Int64("nova_tentativa_em_ms", delay.Milliseconds()))
	ok, dbErr := r.finalize(`
		UPDATE tasks
		   SET status = 'queued', scheduled_for = now() + $4 * interval '1 second',
		       lock_token = NULL, last_error = $3
		 WHERE id = $1 AND lock_token = $2 AND status = 'running'`, c.job.ID, c.token, message, delay.Seconds())
	r.logOutcome(log, slog.LevelWarn, "nova_tentativa", attrs, ok, dbErr)
	observe("nova_tentativa")
}

func (r *Runner) logOutcome(log *slog.Logger, level slog.Level, outcome string, attrs []any, applied bool, dbErr error) {
	switch {
	case dbErr != nil:
		// O resultado não foi gravado: a tarefa será reentregue quando a trava vencer.
		attrs = append(attrs, slog.String("resultado", "nao_registrado"), slog.String("resultado_pretendido", outcome),
			slog.String("erro_registro", sanitizeError(dbErr.Error())))
		log.Error("tarefa executada", attrs...)
	case !applied:
		attrs = append(attrs, slog.String("resultado", "trava_perdida"), slog.String("resultado_pretendido", outcome))
		log.Warn("tarefa executada", attrs...)
	default:
		attrs = append(attrs, slog.String("resultado", outcome))
		log.Log(context.Background(), level, "tarefa executada", attrs...)
	}
}

func (r *Runner) invoke(ctx context.Context, job Job) (err error) {
	r.mu.RLock()
	h := r.handlers[job.Type]
	r.mu.RUnlock()
	if h == nil {
		return Permanent(fmt.Errorf("nenhum handler registrado para o tipo de tarefa %q na fila %q", job.Type, job.Queue))
	}
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("pânico no handler: %v", rec)
			r.q.logger.Error("pânico em handler de tarefa",
				slog.String("fila", job.Queue), slog.String("tipo", job.Type), slog.String("tarefa_id", job.ID.String()),
				slog.String("pilha", string(debug.Stack())))
		}
	}()
	return h(ctx, job)
}

// heartbeat renova a trava enquanto o handler roda. Se a renovação não encontrar a tarefa com o
// token deste worker, a trava foi perdida e o handler é cancelado.
func (r *Runner) heartbeat(c claimed, stop <-chan struct{}, lockLost *atomic.Bool, cancelJob context.CancelFunc) {
	interval := r.opts.VisibilityTimeout / 3
	if interval <= 0 {
		interval = time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), max(interval, time.Second))
		applied, err := r.exec(ctx, `
			UPDATE tasks SET scheduled_for = now() + $3 * interval '1 second'
			 WHERE id = $1 AND lock_token = $2 AND status = 'running'`,
			c.job.ID, c.token, r.opts.VisibilityTimeout.Seconds())
		cancel()
		if err != nil {
			r.q.logger.Warn("renovação de trava falhou",
				slog.String("tarefa_id", c.job.ID.String()), slog.String("erro", sanitizeError(err.Error())))
			continue
		}
		if !applied {
			lockLost.Store(true)
			cancelJob()
			return
		}
	}
}

// backoff devolve a espera antes da próxima tentativa: exponencial com teto, metade fixa e metade aleatória.
func (r *Runner) backoff(attempt int) time.Duration {
	delay := r.opts.BackoffBase
	for i := 1; i < attempt && delay < r.opts.BackoffMax; i++ {
		delay *= 2
	}
	if delay > r.opts.BackoffMax || delay <= 0 {
		delay = r.opts.BackoffMax
	}
	half := delay / 2
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

// release devolve a tarefa à fila sem consumir a tentativa e registra o fato.
func (r *Runner) release(c claimed, reason string) {
	ok, err := r.releaseTask(c)
	attrs := []any{
		slog.String("fila", c.job.Queue), slog.String("tipo", c.job.Type),
		slog.String("tarefa_id", c.job.ID.String()), slog.Int("tentativa", c.job.Attempt),
		slog.String("motivo", reason),
	}
	switch {
	case err != nil:
		r.q.logger.Error("devolução de tarefa à fila falhou; ela volta quando a trava vencer",
			append(attrs, slog.String("erro", sanitizeError(err.Error())))...)
	case ok:
		r.q.logger.Warn("tarefa devolvida à fila", attrs...)
	}
	r.untrack(c.job.ID)
}

func (r *Runner) releaseTask(c claimed) (bool, error) {
	return r.finalize(`
		UPDATE tasks
		   SET status = 'queued', attempts = GREATEST(attempts - 1, 0), lock_token = NULL,
		       started_at = NULL, scheduled_for = now()
		 WHERE id = $1 AND lock_token = $2 AND status = 'running'`, c.job.ID, c.token)
}

// finalize grava o desfecho de uma tarefa. Não depende do contexto do runner (precisa funcionar durante
// o desligamento) e insiste algumas vezes em caso de falha transitória do banco. O filtro por lock_token
// garante que só o worker que ainda detém a trava altera a tarefa.
func (r *Runner) finalize(sql string, args ...any) (bool, error) {
	var lastErr error
	for attempt := 0; attempt < finalizeAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 200 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), dbOpTimeout)
		applied, err := r.exec(ctx, sql, args...)
		cancel()
		if err == nil {
			return applied, nil
		}
		lastErr = err
	}
	return false, lastErr
}

func (r *Runner) exec(ctx context.Context, sql string, args ...any) (bool, error) {
	applied := false
	err := r.q.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, sql, args...)
		if err != nil {
			return err
		}
		applied = tag.RowsAffected() > 0
		return nil
	})
	return applied, err
}

func (r *Runner) track(c claimed) {
	r.inFlightMu.Lock()
	r.inFlight[c.job.ID] = c
	r.inFlightMu.Unlock()
}

func (r *Runner) untrack(id uuid.UUID) {
	r.inFlightMu.Lock()
	delete(r.inFlight, id)
	r.inFlightMu.Unlock()
}

func (r *Runner) snapshotInFlight() []claimed {
	r.inFlightMu.Lock()
	defer r.inFlightMu.Unlock()
	out := make([]claimed, 0, len(r.inFlight))
	for _, c := range r.inFlight {
		out = append(out, c)
	}
	return out
}
