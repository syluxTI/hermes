// Package jobs implementa a fila durável de tarefas sobre a tabela tasks.
//
// O PostgreSQL é a fonte da verdade: enfileirar é inserir uma linha, de preferência na mesma transação
// que produziu o trabalho. O Redis serve só para acordar os workers mais cedo, por pub/sub no canal
// hermes:jobs:wake:<fila>. Pub/sub foi escolhido em vez de lista porque a notificação não carrega estado:
// se ela se perder (Redis fora do ar, worker ainda não inscrito), a tarefa é encontrada no próximo
// ciclo de polling. Nada que importa existe apenas no Redis.
//
// Enquanto uma tarefa está em execução (status running), a coluna scheduled_for guarda o vencimento da
// trava do worker: ele a renova periodicamente e, se morrer, a tarefa volta a ser elegível quando o
// prazo passa. Assim scheduled_for significa sempre "a partir de quando a tarefa pode ser despachada".
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const (
	wakeChannelPrefix = "hermes:jobs:wake:"
	notifyTimeout     = 2 * time.Second
	uniqueViolation   = "23505"
	idempotencyIndex  = "tasks_idempotency_unique"
)

var (
	// ErrIdempotencyConflict indica que a chave de idempotência já pertence a uma tarefa que o escopo
	// atual não enxerga: de outra carteira, ou sem client_id quando o escopo é restrito. Nenhuma tarefa
	// nova é criada e a transação do chamador não é abortada.
	ErrIdempotencyConflict = errors.New("chave de idempotência já usada por tarefa não visível no escopo")
	// ErrNotRequeueable indica que a tarefa não existe no escopo ou não está em dead_letter/failed.
	ErrNotRequeueable = errors.New("tarefa inexistente ou fora de dead_letter/failed")
)

// Queue enfileira tarefas e notifica os workers.
type Queue struct {
	database *db.DB
	redis    *redis.Client
	logger   *slog.Logger
}

// NewQueue cria a fila. redis pode ser nil: o enfileiramento funciona igual e os workers operam só por polling.
func NewQueue(database *db.DB, redis *redis.Client, logger *slog.Logger) *Queue {
	if logger == nil {
		logger = slog.Default()
	}
	return &Queue{database: database, redis: redis, logger: logger}
}

// Params descreve uma tarefa com opções além das cobertas por EnqueueTx.
// Campos com valor zero usam o padrão da tabela (prioridade 100, 5 tentativas, execução imediata).
type Params struct {
	Queue          string
	Type           string
	ClientID       *uuid.UUID
	Payload        any
	IdempotencyKey string
	// Priority: número menor é atendido primeiro. Zero usa o padrão (100).
	Priority int
	// MaxAttempts: zero usa o padrão (5).
	MaxAttempts int
	// ScheduledFor: zero significa agora.
	ScheduledFor time.Time
}

// EnqueueTx insere a tarefa na transação recebida. Com idempotencyKey não vazio, a repetição devolve o
// ID da tarefa já existente sem criar outra e sem abortar a transação; se a tarefa existente não for
// visível no escopo da transação, devolve ErrIdempotencyConflict. Chame Notify depois do commit.
func (q *Queue) EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID,
	payload any, idempotencyKey string) (taskID uuid.UUID, err error) {
	return q.EnqueueTxWith(ctx, tx, Params{
		Queue: queue, Type: taskType, ClientID: clientID, Payload: payload, IdempotencyKey: idempotencyKey,
	})
}

// EnqueueTxWith é EnqueueTx com prioridade, limite de tentativas e agendamento explícitos.
func (q *Queue) EnqueueTxWith(ctx context.Context, tx pgx.Tx, p Params) (uuid.UUID, error) {
	if strings.TrimSpace(p.Queue) == "" {
		return uuid.Nil, errors.New("fila da tarefa não informada")
	}
	if strings.TrimSpace(p.Type) == "" {
		return uuid.Nil, errors.New("tipo da tarefa não informado")
	}
	if p.Priority < 0 || p.MaxAttempts < 0 {
		return uuid.Nil, errors.New("prioridade e limite de tentativas não podem ser negativos")
	}
	body, err := encodePayload(p.Payload)
	if err != nil {
		return uuid.Nil, err
	}
	var key *string
	if p.IdempotencyKey != "" {
		key = &p.IdempotencyKey
	}
	var scheduled *time.Time
	if !p.ScheduledFor.IsZero() {
		scheduled = &p.ScheduledFor
	}

	// O ID nasce aqui e o INSERT não usa RETURNING nem ON CONFLICT: ambos fariam o PostgreSQL exigir que a
	// linha nova passasse também na política de leitura, e um escopo restrito não lê tarefa sem client_id.
	id := uuid.New()
	const insert = `
		INSERT INTO tasks (id, client_id, queue, task_type, payload, idempotency_key, priority, max_attempts, scheduled_for)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6,
		        COALESCE(NULLIF($7::int, 0), 100), COALESCE(NULLIF($8::int, 0), 5), COALESCE($9::timestamptz, now()))`
	args := []any{id, p.ClientID, p.Queue, p.Type, string(body), key, p.Priority, p.MaxAttempts, scheduled}

	if key == nil {
		if _, err := tx.Exec(ctx, insert, args...); err != nil {
			return uuid.Nil, fmt.Errorf("enfileiramento da tarefa falhou: %w", err)
		}
		return id, nil
	}

	// Com chave de idempotência a inserção roda num savepoint: a violação do índice único é desfeita
	// ali mesmo e a transação do chamador segue válida.
	sp, err := tx.Begin(ctx)
	if err != nil {
		return uuid.Nil, fmt.Errorf("enfileiramento da tarefa falhou: %w", err)
	}
	if _, err := sp.Exec(ctx, insert, args...); err != nil {
		if rbErr := sp.Rollback(ctx); rbErr != nil {
			return uuid.Nil, fmt.Errorf("enfileiramento da tarefa falhou: %w", errors.Join(err, rbErr))
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != uniqueViolation || pgErr.ConstraintName != idempotencyIndex {
			return uuid.Nil, fmt.Errorf("enfileiramento da tarefa falhou: %w", err)
		}
	} else {
		if err := sp.Commit(ctx); err != nil {
			return uuid.Nil, fmt.Errorf("enfileiramento da tarefa falhou: %w", err)
		}
		return id, nil
	}

	var existing uuid.UUID
	err = tx.QueryRow(ctx,
		`SELECT id FROM tasks WHERE queue = $1 AND idempotency_key = $2`, p.Queue, p.IdempotencyKey).Scan(&existing)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrIdempotencyConflict
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("consulta da tarefa existente falhou: %w", err)
	}
	return existing, nil
}

// Enqueue abre a própria transação no escopo informado, enfileira e notifica os workers após o commit.
func (q *Queue) Enqueue(ctx context.Context, scope db.Scope, queue, taskType string, clientID *uuid.UUID,
	payload any, idempotencyKey string) (uuid.UUID, error) {
	return q.EnqueueWith(ctx, scope, Params{
		Queue: queue, Type: taskType, ClientID: clientID, Payload: payload, IdempotencyKey: idempotencyKey,
	})
}

// EnqueueWith é Enqueue com as opções de Params.
func (q *Queue) EnqueueWith(ctx context.Context, scope db.Scope, p Params) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = q.EnqueueTxWith(ctx, tx, p)
		return err
	})
	if err != nil {
		return uuid.Nil, err
	}
	q.Notify(ctx, p.Queue)
	return id, nil
}

// Requeue recoloca na fila uma tarefa em dead_letter (ou failed), zerando as tentativas, e notifica os workers.
// É o reprocessamento manual de fila; a visibilidade da tarefa segue o escopo informado.
func (q *Queue) Requeue(ctx context.Context, scope db.Scope, taskID uuid.UUID) error {
	var queue string
	err := q.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			UPDATE tasks
			   SET status = 'queued', attempts = 0, scheduled_for = now(),
			       started_at = NULL, finished_at = NULL, lock_token = NULL
			 WHERE id = $1 AND status IN ('dead_letter', 'failed') AND assigned_to_user_id IS NULL
			RETURNING queue`, taskID).Scan(&queue)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotRequeueable
	}
	if err != nil {
		return fmt.Errorf("reenfileiramento da tarefa falhou: %w", err)
	}
	q.Notify(ctx, queue)
	return nil
}

// Notify acorda os workers da fila. É melhor esforço: sem Redis ou com Redis fora do ar nada quebra,
// e a tarefa é encontrada no próximo ciclo de polling. Chame depois do commit.
func (q *Queue) Notify(ctx context.Context, queue string) {
	if q.redis == nil || queue == "" {
		return
	}
	// A notificação costuma sair no fim de uma requisição; o cancelamento dela não deve impedir o aviso.
	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notifyTimeout)
	defer cancel()
	if err := q.redis.Publish(nctx, wakeChannel(queue), "1").Err(); err != nil {
		q.logger.Warn("notificação de fila não enviada; os workers seguem por polling",
			slog.String("fila", queue), slog.String("erro", sanitizeError(err.Error())))
	}
}

func wakeChannel(queue string) string {
	return wakeChannelPrefix + queue
}

func encodePayload(payload any) ([]byte, error) {
	if payload == nil {
		return []byte(`{}`), nil
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("payload da tarefa não é serializável em JSON: %w", err)
	}
	return body, nil
}
