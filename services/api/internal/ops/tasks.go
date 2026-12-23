package ops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

// TaskStatuses espelha o CHECK de tasks.status.
var TaskStatuses = []string{"queued", "running", "succeeded", "failed", "dead_letter"}

type TaskAssignee struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
}

// Task é a tarefa devolvida pela API. Payload só é preenchido para quem tem tasks.manage,
// porque pode carregar referências internas (chaves de storage, identificadores de outros recursos).
type Task struct {
	ID           uuid.UUID        `json:"id"`
	ClientID     *uuid.UUID       `json:"client_id"`
	ClientName   *string          `json:"client_name"`
	Queue        string           `json:"queue"`
	TaskType     string           `json:"task_type"`
	Status       string           `json:"status"`
	Attempts     int              `json:"attempts"`
	MaxAttempts  int              `json:"max_attempts"`
	LastError    *string          `json:"last_error"`
	ScheduledFor time.Time        `json:"scheduled_for"`
	StartedAt    *time.Time       `json:"started_at"`
	FinishedAt   *time.Time       `json:"finished_at"`
	AssignedTo   *TaskAssignee    `json:"assigned_to"`
	DueDate      *time.Time       `json:"due_date"`
	Priority     int              `json:"priority"`
	CreatedAt    time.Time        `json:"created_at"`
	UpdatedAt    time.Time        `json:"updated_at"`
	Payload      *json.RawMessage `json:"payload,omitempty"`
}

type TaskFilter struct {
	Queue      string
	Statuses   []string
	TaskType   string
	ClientID   *uuid.UUID
	AssignedTo *uuid.UUID
	From       *time.Time
	To         *time.Time // exclusivo
}

const taskColumns = `t.id, t.client_id, c.legal_name, t.queue, t.task_type, t.status, t.attempts, t.max_attempts,
	t.last_error, t.scheduled_for, t.started_at, t.finished_at, t.assigned_to_user_id, u.full_name,
	t.due_date, t.priority, t.created_at, t.updated_at, t.payload::text`

const taskFrom = ` FROM tasks t
	LEFT JOIN clients c ON c.id = t.client_id
	LEFT JOIN users u ON u.id = t.assigned_to_user_id`

func scanTask(row pgx.Row, t *Task) error {
	var assigneeID *uuid.UUID
	var assigneeName *string
	var payload string
	if err := row.Scan(&t.ID, &t.ClientID, &t.ClientName, &t.Queue, &t.TaskType, &t.Status, &t.Attempts,
		&t.MaxAttempts, &t.LastError, &t.ScheduledFor, &t.StartedAt, &t.FinishedAt, &assigneeID, &assigneeName,
		&t.DueDate, &t.Priority, &t.CreatedAt, &t.UpdatedAt, &payload); err != nil {
		return err
	}
	if assigneeID != nil {
		t.AssignedTo = &TaskAssignee{ID: *assigneeID}
		if assigneeName != nil {
			t.AssignedTo.FullName = *assigneeName
		}
	}
	raw := json.RawMessage(payload)
	t.Payload = &raw
	return nil
}

// ListTasks devolve a página em ordem decrescente de (created_at, id) e o cursor da seguinte.
// O recorte por carteira é da RLS: nenhuma condição de cliente é acrescentada além do filtro pedido.
func (r *Repository) ListTasks(ctx context.Context, scope db.Scope, f TaskFilter, limit int, cur *cursor) ([]Task, string, error) {
	var a args
	var conds []string
	if f.Queue != "" {
		conds = append(conds, "t.queue = "+a.add(f.Queue))
	}
	if len(f.Statuses) > 0 {
		conds = append(conds, "t.status = ANY("+a.add(f.Statuses)+")")
	}
	if f.TaskType != "" {
		conds = append(conds, "t.task_type = "+a.add(f.TaskType))
	}
	if f.ClientID != nil {
		conds = append(conds, "t.client_id = "+a.add(*f.ClientID))
	}
	if f.AssignedTo != nil {
		conds = append(conds, "t.assigned_to_user_id = "+a.add(*f.AssignedTo))
	}
	if f.From != nil {
		conds = append(conds, "t.created_at >= "+a.add(*f.From))
	}
	if f.To != nil {
		conds = append(conds, "t.created_at < "+a.add(*f.To))
	}
	if cur != nil {
		conds = append(conds, "(t.created_at, t.id) < ("+a.add(cur.At)+", "+a.add(cur.ID)+")")
	}
	query := `SELECT ` + taskColumns + taskFrom + where(conds) +
		` ORDER BY t.created_at DESC, t.id DESC LIMIT ` + a.add(limit+1)

	out := make([]Task, 0, limit)
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, a.values...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t Task
			if err := scanTask(rows, &t); err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	return out, next, nil
}

func getTaskTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Task, error) {
	var t Task
	err := scanTask(tx.QueryRow(ctx, `SELECT `+taskColumns+taskFrom+` WHERE t.id = $1`, id), &t)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *Repository) GetTask(ctx context.Context, scope db.Scope, id uuid.UUID) (*Task, error) {
	var out *Task
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		t, err := getTaskTx(ctx, tx, id)
		out = t
		return err
	})
	return out, err
}

// taskSnapshot é o estado anterior gravado na trilha de uma transição manual.
type taskSnapshot struct {
	Status    string  `json:"status"`
	Attempts  int     `json:"attempts"`
	LastError *string `json:"last_error"`
}

// transition aplica uma mudança de estado condicionada ao estado atual, num único comando.
// O worker reivindica tarefas com a mesma condição sobre status; quem chegar depois encontra
// a linha já em outro estado e não altera nada.
func (r *Repository) transition(ctx context.Context, scope db.Scope, id uuid.UUID, from []string, set string,
	setArgs []any, action string, entry Entry, after func(prev taskSnapshot) any) (*Task, error) {
	var out *Task
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		params := append([]any{id, from}, setArgs...)
		var prev taskSnapshot
		err := tx.QueryRow(ctx,
			`WITH prev AS (
			     SELECT id, status, attempts, last_error FROM tasks
			     WHERE id = $1 AND status = ANY($2) FOR UPDATE
			 )
			 UPDATE tasks t SET `+set+`
			 FROM prev WHERE t.id = prev.id
			 RETURNING prev.status, prev.attempts, prev.last_error`, params...).
			Scan(&prev.Status, &prev.Attempts, &prev.LastError)
		if errors.Is(err, pgx.ErrNoRows) {
			// Distingue o que o escopo não enxerga (404) do estado que não admite a ação (409).
			if _, err := getTaskTx(ctx, tx, id); err != nil {
				return err
			}
			return ErrInvalidTransition
		}
		if err != nil {
			return err
		}
		task, err := getTaskTx(ctx, tx, id)
		if err != nil {
			return err
		}
		entry.ClientID = task.ClientID
		entry.Action = action
		entry.EntityType = "task"
		entry.EntityID = id.String()
		entry.Before = prev
		entry.After = after(prev)
		if err := LogTx(ctx, tx, entry); err != nil {
			return err
		}
		out = task
		return nil
	})
	return out, err
}

// RetryTask devolve à fila uma tarefa que falhou ou foi para a fila morta, com as tentativas zeradas.
// O erro anterior sai da linha e fica preservado em activity_logs. Tarefa com responsável humano é
// recusada (ErrHumanTask): o worker nunca a reivindica, e ela ficaria enfileirada para sempre.
func (r *Repository) RetryTask(ctx context.Context, scope db.Scope, id uuid.UUID, entry Entry) (*Task, error) {
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var human bool
		err := tx.QueryRow(ctx,
			`SELECT assigned_to_user_id IS NOT NULL FROM tasks WHERE id = $1 FOR UPDATE`, id).Scan(&human)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if human {
			return ErrHumanTask
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.transition(ctx, scope, id, []string{"failed", "dead_letter"},
		`status = 'queued', attempts = 0, scheduled_for = now(), lock_token = NULL,
		 last_error = NULL, started_at = NULL, finished_at = NULL`,
		nil, "tasks.retried", entry,
		func(taskSnapshot) any {
			return taskSnapshot{Status: "queued"}
		})
}

// CancelTask tira da fila uma tarefa que ainda não começou. Tarefa em execução não é cancelável:
// interromper o worker no meio deixaria o efeito pela metade.
func (r *Repository) CancelTask(ctx context.Context, scope db.Scope, id uuid.UUID, actorName string, entry Entry) (*Task, error) {
	reason := "cancelada por " + strings.TrimSpace(actorName)
	return r.transition(ctx, scope, id, []string{"queued"},
		`status = 'failed', last_error = $3, finished_at = now(), lock_token = NULL`,
		[]any{reason}, "tasks.cancelled", entry,
		func(prev taskSnapshot) any {
			return taskSnapshot{Status: "failed", Attempts: prev.Attempts, LastError: &reason}
		})
}

// QueueStatus resume uma fila com o que existe em tasks e é visível ao escopo.
type QueueStatus struct {
	Queue                  string         `json:"queue"`
	Counts                 map[string]int `json:"counts"`
	Total                  int            `json:"total"`
	DeadLetter             int            `json:"dead_letter"`
	OldestQueuedAt         *time.Time     `json:"oldest_queued_at"`
	OldestQueuedAgeSeconds *int64         `json:"oldest_queued_age_seconds"`
}

// QueuesStatus devolve uma entrada por fila que tenha ao menos uma tarefa visível, e o instante da leitura.
// A idade do enfileirado mais antigo conta a partir de scheduled_for: tarefa agendada para o futuro
// (recuo entre tentativas) tem idade zero, porque ainda não está à espera de worker.
func (r *Repository) QueuesStatus(ctx context.Context, scope db.Scope) ([]QueueStatus, time.Time, error) {
	out := make([]QueueStatus, 0)
	var readAt time.Time
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&readAt); err != nil {
			return err
		}
		rows, err := tx.Query(ctx,
			`SELECT queue, status, count(*), min(scheduled_for) FILTER (WHERE status = 'queued')
			 FROM tasks GROUP BY queue, status ORDER BY queue, status`)
		if err != nil {
			return err
		}
		defer rows.Close()
		index := map[string]int{}
		for rows.Next() {
			var queue, status string
			var count int
			var oldest *time.Time
			if err := rows.Scan(&queue, &status, &count, &oldest); err != nil {
				return err
			}
			i, seen := index[queue]
			if !seen {
				counts := make(map[string]int, len(TaskStatuses))
				for _, s := range TaskStatuses {
					counts[s] = 0
				}
				out = append(out, QueueStatus{Queue: queue, Counts: counts})
				i = len(out) - 1
				index[queue] = i
			}
			out[i].Counts[status] = count
			out[i].Total += count
			if status == "dead_letter" {
				out[i].DeadLetter = count
			}
			if oldest != nil {
				age := int64(readAt.Sub(*oldest).Seconds())
				if age < 0 {
					age = 0
				}
				out[i].OldestQueuedAt = oldest
				out[i].OldestQueuedAgeSeconds = &age
			}
		}
		return rows.Err()
	})
	return out, readAt, err
}

func (h *Handler) RegisterTasks(r gin.IRouter) {
	tasks := r.Group("/tasks")
	tasks.GET("", identity.RequirePermission("tasks.read"), h.listTasks)
	tasks.GET("/queues/status", identity.RequirePermission("tasks.read"), h.queuesStatus)
	tasks.GET("/:id", identity.RequirePermission("tasks.read"), h.getTask)
	tasks.POST("/:id/retry", identity.RequirePermission("tasks.manage"), h.retryTask)
	tasks.POST("/:id/cancel", identity.RequirePermission("tasks.manage"), h.cancelTask)
}

func redactPayload(principal *identity.Principal, tasks ...*Task) {
	if principal.Can("tasks.manage") {
		return
	}
	for _, t := range tasks {
		t.Payload = nil
	}
}

func (h *Handler) listTasks(c *gin.Context) {
	principal, scope, ok := principalOf(c)
	if !ok {
		return
	}
	limit, cur, ok := paging(c)
	if !ok {
		return
	}
	f := TaskFilter{
		Queue:    strings.TrimSpace(c.Query("queue")),
		TaskType: strings.TrimSpace(c.Query("task_type")),
	}
	for _, status := range strings.Split(c.Query("status"), ",") {
		status = strings.TrimSpace(status)
		if status == "" {
			continue
		}
		valid := false
		for _, known := range TaskStatuses {
			valid = valid || known == status
		}
		if !valid {
			httpx.Unprocessable(c, "status aceita queued, running, succeeded, failed e dead_letter, separados por vírgula",
				httpx.FieldError{Field: "status", Code: "invalid_value"})
			return
		}
		f.Statuses = append(f.Statuses, status)
	}
	if f.ClientID, ok = queryUUID(c, "client_id"); !ok {
		return
	}
	switch strings.TrimSpace(c.Query("assigned_to_me")) {
	case "", "false":
	case "true":
		me := principal.UserID
		f.AssignedTo = &me
	default:
		httpx.Unprocessable(c, "assigned_to_me deve ser true ou false",
			httpx.FieldError{Field: "assigned_to_me", Code: "invalid_value"})
		return
	}
	if f.From, f.To, ok = dateRange(c); !ok {
		return
	}
	tasks, next, err := h.repo.ListTasks(c.Request.Context(), scope, f, limit, cur)
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	for i := range tasks {
		redactPayload(principal, &tasks[i])
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: tasks, Page: page(next != "", next)})
}

func (h *Handler) getTask(c *gin.Context) {
	principal, scope, ok := principalOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	task, err := h.repo.GetTask(c.Request.Context(), scope, id)
	if errors.Is(err, ErrNotFound) {
		httpx.NotFound(c, "Tarefa inexistente")
		return
	}
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	redactPayload(principal, task)
	c.JSON(http.StatusOK, task)
}

func (h *Handler) retryTask(c *gin.Context) {
	_, scope, ok := principalOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	task, err := h.repo.RetryTask(c.Request.Context(), scope, id, RequestEntry(c))
	if !h.transitionOK(c, err, "Só é possível reprocessar tarefa em failed ou dead_letter") {
		return
	}
	if h.waker != nil {
		h.waker.Notify(c.Request.Context(), task.Queue)
	}
	c.JSON(http.StatusOK, task)
}

func (h *Handler) cancelTask(c *gin.Context) {
	principal, scope, ok := principalOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	task, err := h.repo.CancelTask(c.Request.Context(), scope, id, principal.FullName, RequestEntry(c))
	if !h.transitionOK(c, err, "Só é possível cancelar tarefa que ainda está em queued") {
		return
	}
	c.JSON(http.StatusOK, task)
}

// transitionOK devolve true quando a transição deu certo; caso contrário já respondeu o erro.
func (h *Handler) transitionOK(c *gin.Context, err error, conflict string) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, "Tarefa inexistente")
	case errors.Is(err, ErrHumanTask):
		httpx.Conflict(c, "Esta tarefa tem responsável humano e não é executada pelo worker: não pode ser reenfileirada")
	case errors.Is(err, ErrInvalidTransition):
		httpx.Conflict(c, conflict)
	default:
		_ = c.Error(err)
		httpx.Internal(c)
	}
	return false
}

type queuesStatusResponse struct {
	Data []QueueStatus `json:"data"`
	Meta struct {
		GeneratedAt time.Time `json:"generated_at"`
	} `json:"meta"`
}

func (h *Handler) queuesStatus(c *gin.Context) {
	_, scope, ok := principalOf(c)
	if !ok {
		return
	}
	queues, readAt, err := h.repo.QueuesStatus(c.Request.Context(), scope)
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	response := queuesStatusResponse{Data: queues}
	response.Meta.GeneratedAt = readAt.UTC()
	c.JSON(http.StatusOK, response)
}
