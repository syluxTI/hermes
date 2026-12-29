package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
)

// JobRegistrar é o runner de tarefas (jobs.Runner).
type JobRegistrar interface {
	Handle(taskType string, h jobs.Handler)
}

// RegisterJobs registra os handlers da fila QueueName. O runner precisa atender essa fila.
func (s *Service) RegisterJobs(runner JobRegistrar) {
	runner.Handle(TaskSync, s.HandleSync)
	runner.Handle(TaskWebhook, s.HandleWebhook)
}

type syncPayload struct {
	SyncID uuid.UUID `json:"sync_id"`
}

// runCursor é o ponto de retomada de uma execução, gravado na mesma transação de cada página.
// Retomar é continuar exatamente daqui: o que veio antes já está gravado, o que vem depois ainda não foi lido.
type runCursor struct {
	Resources []string `json:"resources"`
	// Index é o recurso em leitura; Cursor, a posição dentro dele ("" = primeira página).
	Index  int    `json:"index"`
	Cursor string `json:"cursor"`
	// Since congela, no início da execução, a marca d'água de cada recurso.
	Since map[string]time.Time `json:"since,omitempty"`
	// Watermarks guarda a marca dos recursos já lidos até o fim nesta execução.
	Watermarks map[string]time.Time `json:"watermarks,omitempty"`
	Skipped    map[string]string    `json:"skipped,omitempty"`
}

const runSelect = `SELECT id, integration_id, sync_type, trigger_kind, status, window_from, window_to, attempt,
       pages_fetched, records_fetched, records_promoted, records_duplicate, records_updated, records_conflict,
       records_rejected, error_code, error_message, cursor::text, requested_by, started_at, finished_at, created_at
  FROM integration_syncs`

func scanRun(row pgx.Row) (*SyncRun, *runCursor, error) {
	var r SyncRun
	var cursor string
	err := row.Scan(&r.ID, &r.IntegrationID, &r.SyncType, &r.Trigger, &r.Status, &r.WindowFrom, &r.WindowTo, &r.Attempt,
		&r.PagesFetched, &r.RecordsFetched, &r.RecordsPromoted, &r.RecordsDuplicate, &r.RecordsUpdated,
		&r.RecordsConflict, &r.RecordsRejected, &r.ErrorCode, &r.ErrorMessage, &cursor, &r.RequestedBy,
		&r.StartedAt, &r.FinishedAt, &r.CreatedAt)
	if err != nil {
		return nil, nil, err
	}
	var cur runCursor
	_ = json.Unmarshal([]byte(cursor), &cur)
	r.Skipped = cur.Skipped
	if r.Skipped == nil {
		r.Skipped = map[string]string{}
	}
	return &r, &cur, nil
}

// SyncInput descreve a sincronização pedida.
type SyncInput struct {
	// Mode: incremental (padrão) lê a partir da última marca; full relê toda a janela.
	Mode string
	// From, só com Mode full, encurta ou alonga a janela (limitada ao histórico que o provedor declara).
	From *time.Time
	// Trigger: manual ou scheduled.
	Trigger string
}

// StartSync cria a execução e a tarefa que a processa. Uma conexão tem no máximo uma execução viva.
func (s *Service) StartSync(ctx context.Context, scope db.Scope, audit ops.Entry, id uuid.UUID, in SyncInput) (*SyncRun, error) {
	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = SyncIncremental
	}
	if !oneOf(mode, SyncIncremental, SyncFull) {
		return nil, invalid("mode deve ser incremental ou full", "mode", "invalid_value")
	}
	if in.From != nil && mode != SyncFull {
		return nil, invalid("from só se aplica à sincronização completa (mode full)", "from", "invalid_value")
	}
	trigger := in.Trigger
	if trigger == "" {
		trigger = "manual"
	}
	var out *SyncRun
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.getConnection(ctx, tx, id, true)
		if err != nil {
			return err
		}
		_, d, err := s.adapter(c.ProviderKey)
		if err != nil {
			return err
		}
		if !Allowed(c.Status, ActionSync) {
			if c.Status == StatusSyncing {
				return &StateError{Detail: "Já existe uma sincronização em andamento para esta conexão."}
			}
			return stateError(c.Status, ActionSync)
		}
		if mode == SyncFull && !d.Supports(provider.CapHistoricalBackfill) {
			return &UnavailableError{Detail: d.Name + " não oferece carga histórica: " + capabilityReason(d, provider.CapHistoricalBackfill)}
		}
		cur := runCursor{Since: map[string]time.Time{}, Watermarks: map[string]time.Time{}, Skipped: map[string]string{}}
		for _, state := range c.Resources {
			if !state.Available {
				cur.Skipped[string(state.Resource)] = state.Reason
				continue
			}
			cur.Resources = append(cur.Resources, string(state.Resource))
			if mode == SyncIncremental && state.SyncedUntil != nil {
				cur.Since[string(state.Resource)] = *state.SyncedUntil
			}
		}
		if len(cur.Resources) == 0 {
			return &UnavailableError{Detail: "Nenhum recurso desta conexão pode ser sincronizado agora. " + firstReason(cur.Skipped)}
		}
		now := s.now().UTC()
		days := s.settingInt(ctx, ops.KeyIntegrationsBackfillDays, 365)
		from := now.AddDate(0, 0, -days)
		if in.From != nil {
			from = in.From.UTC()
		}
		if d.MaxHistoryDays > 0 {
			if limit := now.AddDate(0, 0, -d.MaxHistoryDays); from.Before(limit) {
				from = limit
			}
		}
		if !from.Before(now) {
			return invalid("from deve ser anterior ao momento atual", "from", "invalid_value")
		}
		cursorJSON, _ := json.Marshal(cur)
		var syncID uuid.UUID
		err = tx.QueryRow(ctx,
			`INSERT INTO integration_syncs (client_id, integration_id, sync_type, trigger_kind, status, window_from, window_to,
				cursor, requested_by)
			 VALUES ($1, $2, $3, $4, 'queued', $5, $6, $7::jsonb, $8) RETURNING id`,
			c.ClientID, id, mode, trigger, from, now, string(cursorJSON), scope.UserID).Scan(&syncID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE integrations SET status = 'syncing', status_reason = NULL, next_sync_at = NULL WHERE id = $1`, id); err != nil {
			return err
		}
		if _, err := s.queue.EnqueueTx(ctx, tx, QueueName, TaskSync, &c.ClientID, syncPayload{SyncID: syncID},
			TaskSync+":"+syncID.String()); err != nil {
			return err
		}
		if out, _, err = scanRun(tx.QueryRow(ctx, runSelect+` WHERE id = $1`, syncID)); err != nil {
			return err
		}
		after := summary(c)
		after["status"], after["integration_sync_id"], after["mode"], after["trigger"] = StatusSyncing, syncID, mode, trigger
		return ops.LogTx(ctx, tx, s.entry(audit, c, "integrations.sync_requested", summary(c), after))
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
		return nil, &StateError{Detail: "Já existe uma sincronização em andamento para esta conexão."}
	}
	if err != nil {
		return nil, err
	}
	s.queue.Notify(ctx, QueueName)
	return out, nil
}

func capabilityReason(d provider.Descriptor, key string) string {
	for _, capability := range d.Capabilities {
		if capability.Key == key {
			return capability.Reason
		}
	}
	return ""
}

func firstReason(skipped map[string]string) string {
	for _, key := range secretKeys(skipped) {
		return skipped[key]
	}
	return ""
}

// ListSyncs devolve o histórico de execuções da conexão, da mais recente para a mais antiga.
func (s *Service) ListSyncs(ctx context.Context, scope db.Scope, id uuid.UUID, limit int, cursor string) ([]SyncRun, string, error) {
	cur, err := decodeCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	limit = pageLimit(limit)
	out := []SyncRun{}
	next := ""
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		query := runSelect + ` WHERE integration_id = $1`
		args := []any{id}
		if cur != nil {
			query += ` AND (created_at, id) < ($2, $3)`
			args = append(args, cur.At, cur.ID)
		}
		query += fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT %d`, limit+1)
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			run, _, err := scanRun(rows)
			if err != nil {
				return err
			}
			out = append(out, *run)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	if len(out) > limit {
		out = out[:limit]
		next = encodeCursor(out[limit-1].CreatedAt, out[limit-1].ID)
	}
	return out, next, nil
}

// GetSync devolve uma execução da conexão.
func (s *Service) GetSync(ctx context.Context, scope db.Scope, id, syncID uuid.UUID) (*SyncRun, error) {
	var out *SyncRun
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, _, err = scanRun(tx.QueryRow(ctx, runSelect+` WHERE id = $1 AND integration_id = $2`, syncID, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// RecordFilter filtra os registros coletados.
type RecordFilter struct {
	SyncID  *uuid.UUID
	EventID *uuid.UUID
	Status  string
	Limit   int
	Cursor  string
}

// ListRecords devolve os registros coletados do provedor, com o payload como veio e o destino de cada um.
func (s *Service) ListRecords(ctx context.Context, scope db.Scope, id uuid.UUID, f RecordFilter) ([]Record, string, error) {
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, "", err
	}
	limit := pageLimit(f.Limit)
	out := []Record{}
	next := ""
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := s.getConnection(ctx, tx, id, false); err != nil {
			return err
		}
		where := []string{"integration_id = $1"}
		args := []any{id}
		arg := func(value any) string {
			args = append(args, value)
			return fmt.Sprintf("$%d", len(args))
		}
		if f.SyncID != nil {
			where = append(where, "integration_sync_id = "+arg(*f.SyncID))
		}
		if f.EventID != nil {
			where = append(where, "webhook_event_id = "+arg(*f.EventID))
		}
		if f.Status != "" {
			where = append(where, "status = "+arg(f.Status))
		}
		if cur != nil {
			where = append(where, "(fetched_at, id) < ("+arg(cur.At)+", "+arg(cur.ID)+")")
		}
		rows, err := tx.Query(ctx,
			`SELECT id, integration_sync_id, webhook_event_id, resource, record_type, external_id, status, reason,
			        payload::text, payload_hash, raw_record_id, transaction_id, movement_id, fetched_at
			   FROM integration_records WHERE `+strings.Join(where, " AND ")+
				fmt.Sprintf(` ORDER BY fetched_at DESC, id DESC LIMIT %d`, limit+1), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Record
			var payload string
			if err := rows.Scan(&r.ID, &r.SyncID, &r.WebhookEvent, &r.Resource, &r.RecordType, &r.ExternalID, &r.Status,
				&r.Reason, &payload, &r.PayloadHash, &r.RawRecordID, &r.TransactionID, &r.MovementID, &r.FetchedAt); err != nil {
				return err
			}
			r.Payload = json.RawMessage(payload)
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	if len(out) > limit {
		out = out[:limit]
		next = encodeCursor(out[limit-1].FetchedAt, out[limit-1].ID)
	}
	return out, next, nil
}

// bucket é o limitador de taxa de uma conexão (token bucket), dimensionado pelo que o adaptador declara.
type bucket struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
	rate   float64
	burst  float64
}

func newBucket(rate float64, burst int) *bucket {
	if rate <= 0 {
		rate = 1
	}
	if burst < 1 {
		burst = 1
	}
	return &bucket{tokens: float64(burst), rate: rate, burst: float64(burst), last: time.Now()}
}

// take consome uma ficha e devolve quanto esperar antes de usá-la.
func (b *bucket) take(now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tokens += now.Sub(b.last).Seconds() * b.rate
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
	b.last = now
	b.tokens--
	if b.tokens >= 0 {
		return 0
	}
	return time.Duration(-b.tokens / b.rate * float64(time.Second))
}

func (s *Service) throttle(ctx context.Context, id uuid.UUID, adapter provider.Adapter) error {
	policy := adapter.RateLimit()
	value, _ := s.limiters.LoadOrStore(id, newBucket(policy.RequestsPerSecond, policy.Burst))
	return provider.Wait(ctx, value.(*bucket).take(time.Now()))
}

// fetchPage lê uma página respeitando o limite de taxa e tratando, dentro da tarefa, o que é passageiro:
// 429 espera o Retry-After (até maxRateWait), falha transitória tenta de novo com espera crescente, e
// 401 em provedor OAuth renova o token uma vez. O que sobra volta como erro para o chamador classificar.
func (s *Service) fetchPage(ctx context.Context, scope db.Scope, id uuid.UUID, adapter provider.Adapter,
	session *provider.Session, resource provider.Resource, w provider.Window, cursor string) (provider.Page, error) {
	refreshed, transient, limitedTimes := false, 0, 0
	for {
		fresh, err := s.freshSession(ctx, scope, id, adapter, *session, false)
		if err != nil {
			return provider.Page{}, err
		}
		*session = fresh
		if err := s.throttle(ctx, id, adapter); err != nil {
			return provider.Page{}, err
		}
		page, err := adapter.Fetch(ctx, *session, resource, w, cursor)
		if err == nil {
			return page, nil
		}
		var limited *provider.RateLimitedError
		var temporary *provider.TransientError
		_, isOAuth := adapter.(provider.OAuthAdapter)
		switch {
		case errors.Is(err, provider.ErrUnauthorized) && isOAuth && !refreshed:
			refreshed = true
			if fresh, err = s.freshSession(ctx, scope, id, adapter, *session, true); err != nil {
				return provider.Page{}, err
			}
			*session = fresh
		case errors.As(err, &limited):
			wait := limited.RetryAfter
			if wait <= 0 {
				wait = time.Second
			}
			limitedTimes++
			if wait > s.maxRateWait || limitedTimes > 3 {
				return provider.Page{}, err
			}
			if waitErr := provider.Wait(ctx, wait); waitErr != nil {
				return provider.Page{}, waitErr
			}
		case errors.As(err, &temporary):
			if transient >= len(s.retryWaits) {
				return provider.Page{}, err
			}
			if waitErr := provider.Wait(ctx, s.retryWaits[transient]); waitErr != nil {
				return provider.Page{}, waitErr
			}
			transient++
		default:
			return provider.Page{}, err
		}
	}
}

// errStopped: a execução deixou de estar viva (desconexão, suspensão) enquanto o worker trabalhava.
var errStopped = errors.New("execução encerrada por outra ação")

// HandleSync executa (ou retoma) uma sincronização. Cada página é uma transação que grava, juntos, os
// registros brutos, as promoções, os contadores e o cursor: uma interrupção em qualquer ponto deixa a
// execução exatamente no fim da última página gravada, e a nova tentativa continua dali.
func (s *Service) HandleSync(ctx context.Context, job jobs.Job) error {
	var p syncPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil || p.SyncID == uuid.Nil {
		return jobs.Permanent(errors.New("payload da tarefa de sincronização ilegível"))
	}
	if job.ClientID == nil {
		return jobs.Permanent(errors.New("tarefa de sincronização sem cliente"))
	}
	scope := db.Scope{ClientIDs: []uuid.UUID{*job.ClientID}}

	var (
		run     *SyncRun
		cur     *runCursor
		conn    *Connection
		adapter provider.Adapter
		session provider.Session
		skip    bool
	)
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		run, cur, err = scanRun(tx.QueryRow(ctx, runSelect+` WHERE id = $1 FOR UPDATE`, p.SyncID))
		if errors.Is(err, pgx.ErrNoRows) {
			skip = true
			return nil
		}
		if err != nil {
			return err
		}
		if oneOf(run.Status, RunSucceeded, RunFailed) {
			skip = true
			return nil
		}
		if conn, err = s.getConnection(ctx, tx, run.IntegrationID, true); errors.Is(err, ErrNotFound) {
			skip = true
			return s.finishRun(ctx, tx, run.ID, "interrupted", "A conexão foi excluída antes de a sincronização terminar.")
		} else if err != nil {
			return err
		}
		if conn.Status != StatusSyncing {
			skip = true
			return s.finishRun(ctx, tx, run.ID, "interrupted",
				"A conexão deixou de estar apta a sincronizar ("+statusLabels[conn.Status]+") antes de a execução terminar.")
		}
		if adapter, _, err = s.adapter(conn.ProviderKey); err != nil {
			skip = true
			return s.finishRun(ctx, tx, run.ID, "provider_unavailable", "O provedor desta conexão não tem mais adaptador.")
		}
		if session, err = s.loadSession(ctx, tx, conn); err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`UPDATE integration_syncs SET status = 'running', attempt = $2, started_at = COALESCE(started_at, now()),
			        error_code = NULL, error_message = NULL
			  WHERE id = $1`, run.ID, job.Attempt)
		return err
	})
	if err != nil || skip {
		return err
	}

	total, syncErr := s.runPages(ctx, scope, conn, run, cur, adapter, &session)
	if syncErr == nil {
		return s.completeRun(ctx, scope, conn, run, cur, total)
	}
	if errors.Is(syncErr, errStopped) {
		return nil
	}
	return s.failRun(ctx, scope, conn, run, job, syncErr, session.SecretValues())
}

func (s *Service) finishRun(ctx context.Context, tx pgx.Tx, runID uuid.UUID, code, message string) error {
	_, err := tx.Exec(ctx,
		`UPDATE integration_syncs SET status = 'failed', finished_at = now(), error_code = $2, error_message = $3
		  WHERE id = $1 AND status IN ('queued', 'running', 'partial')`, runID, code, message)
	return err
}

func (s *Service) runPages(ctx context.Context, scope db.Scope, conn *Connection, run *SyncRun, cur *runCursor,
	adapter provider.Adapter, session *provider.Session) (counts, error) {
	var total counts
	if cur.Watermarks == nil {
		cur.Watermarks = map[string]time.Time{}
	}
	pages := run.PagesFetched
	for cur.Index < len(cur.Resources) {
		resource := provider.Resource(cur.Resources[cur.Index])
		window := provider.Window{From: *run.WindowFrom, To: *run.WindowTo}
		if since, ok := cur.Since[string(resource)]; ok {
			window.Since = &since
		}
		page, err := s.fetchPage(ctx, scope, conn.ID, adapter, session, resource, window, cur.Cursor)
		if err != nil {
			return total, err
		}
		if page.NextCursor != "" && page.NextCursor == cur.Cursor {
			return total, &provider.ProtocolError{Detail: "o provedor devolveu o mesmo cursor da página anterior; a leitura foi interrompida para não entrar em laço"}
		}
		next := *cur
		next.Cursor = page.NextCursor
		if page.NextCursor == "" {
			next.Index++
			if page.Watermark != nil {
				next.Watermarks = map[string]time.Time{}
				for key, value := range cur.Watermarks {
					next.Watermarks[key] = value
				}
				next.Watermarks[string(resource)] = page.Watermark.UTC()
			}
		}
		var pageCounts counts
		err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			var status string
			if err := tx.QueryRow(ctx, `SELECT status FROM integration_syncs WHERE id = $1 FOR UPDATE`, run.ID).Scan(&status); err != nil {
				return err
			}
			if status != RunRunning {
				return errStopped
			}
			var err error
			if pageCounts, err = s.persistRecords(ctx, tx, conn, run.ID, nil, adapter, page.Records); err != nil {
				return err
			}
			cursorJSON, _ := json.Marshal(next)
			_, err = tx.Exec(ctx,
				`UPDATE integration_syncs SET cursor = $2::jsonb, pages_fetched = pages_fetched + 1,
				        records_fetched = records_fetched + $3, records_promoted = records_promoted + $4,
				        records_duplicate = records_duplicate + $5, records_updated = records_updated + $6,
				        records_conflict = records_conflict + $7, records_rejected = records_rejected + $8
				  WHERE id = $1`, run.ID, string(cursorJSON), pageCounts.fetched, pageCounts.promoted, pageCounts.duplicate,
				pageCounts.updated, pageCounts.conflict, pageCounts.rejected)
			return err
		})
		if err != nil {
			return total, err
		}
		*cur = next
		total.add(pageCounts)
		pages++
		if s.pageHook != nil {
			if err := s.pageHook(pages); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

func (s *Service) completeRun(ctx context.Context, scope db.Scope, conn *Connection, run *SyncRun, cur *runCursor, total counts) error {
	return s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE integration_syncs SET status = 'succeeded', finished_at = now() WHERE id = $1 AND status = 'running'`, run.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		c, err := s.getConnection(ctx, tx, conn.ID, true)
		if err != nil {
			return err
		}
		state := syncState{Watermarks: c.syncState}
		for key, value := range cur.Watermarks {
			state.Watermarks[key] = value
		}
		stateJSON, _ := json.Marshal(state)
		final, _, err := scanRun(tx.QueryRow(ctx, runSelect+` WHERE id = $1`, run.ID))
		if err != nil {
			return err
		}
		if c.Status == StatusSyncing {
			if _, err := tx.Exec(ctx,
				`UPDATE integrations SET status = 'connected', status_reason = NULL, last_sync_at = now(), next_sync_at = $2,
				        sync_state = $3::jsonb, record_count = record_count + $4, last_error = NULL, last_error_at = NULL,
				        error_count = 0
				  WHERE id = $1`, c.ID, s.nextSync(ctx, c), string(stateJSON), final.RecordsPromoted); err != nil {
				return err
			}
		}
		after := map[string]any{
			"integration_sync_id": run.ID, "sync_type": final.SyncType, "pages": final.PagesFetched,
			"fetched": final.RecordsFetched, "promoted": final.RecordsPromoted, "duplicate": final.RecordsDuplicate,
			"updated": final.RecordsUpdated, "conflict": final.RecordsConflict, "rejected": final.RecordsRejected,
		}
		if err := ops.LogTx(ctx, tx, s.entry(ops.Entry{ActorType: "integration"}, c, "integrations.sync_completed", nil, after)); err != nil {
			return err
		}
		if final.RecordsConflict+final.RecordsRejected == 0 {
			return nil
		}
		if err := ops.NotifyTx(ctx, tx, ops.Notification{
			ClientID: &c.ClientID, Kind: "integrations.sync_review", Severity: "warning",
			Title: "Sincronização com registros para revisar: " + c.DisplayName,
			Body: fmt.Sprintf("%d registro(s) em conflito e %d rejeitado(s). Nada foi alterado no financeiro para esses registros.",
				final.RecordsConflict, final.RecordsRejected),
			Link: "/integracoes/" + c.ID.String(), EntityType: "integration", EntityID: c.ID.String(),
		}); err != nil {
			return err
		}
		if s.mailer == nil {
			return nil
		}
		return s.mailer.EnqueueToClientTx(ctx, tx, c.ClientID, "integrations.read", notify.Request{
			Template:   "integration.sync_review",
			EntityType: "integration",
			EntityID:   c.ID.String(),
			Vars:       map[string]string{"provider": c.DisplayName},
			Facts: []notify.Fact{
				{Label: "Em conflito", Value: strconv.Itoa(final.RecordsConflict), Mono: true},
				{Label: "Rejeitados", Value: strconv.Itoa(final.RecordsRejected), Mono: true},
			},
			ActionPath: "/integracoes/" + c.ID.String(),
		})
	})
}

// failRun decide o destino de uma execução que parou com erro. Falha passageira com tentativas
// restantes deixa a execução "partial" (retomável do cursor) e devolve o erro para o runner reagendar
// com backoff; o resto encerra a execução com mensagem legível e muda o estado da conexão.
func (s *Service) failRun(ctx context.Context, scope db.Scope, conn *Connection, run *SyncRun, job jobs.Job, syncErr error,
	secrets []string) error {
	status, code, message := readable(syncErr, secrets)
	interrupted := errors.Is(syncErr, context.Canceled) || errors.Is(syncErr, context.DeadlineExceeded)
	definitive := !provider.Retryable(syncErr)
	// Erro interno (banco, por exemplo) também é tentado de novo: a página não foi gravada e o cursor não andou.
	retry := !definitive && (interrupted || job.Attempt < job.MaxAttempts)
	// O erro original só vai para o log depois de passar pelo redator: a mensagem legível já é segura.
	s.logger.Warn("sincronização interrompida", slog.String("integracao", conn.ID.String()),
		slog.String("execucao", run.ID.String()), slog.String("codigo", code), slog.Bool("nova_tentativa", retry),
		slog.String("mensagem", message), slog.String("erro", provider.Redact(syncErr.Error(), secrets...)))

	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	err := s.database.InScope(saveCtx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if retry {
			_, err := tx.Exec(ctx,
				`UPDATE integration_syncs SET status = 'partial', error_code = $2, error_message = $3
				  WHERE id = $1 AND status = 'running'`, run.ID, code,
				message+" A execução será retomada do ponto em que parou.")
			return err
		}
		tag, err := tx.Exec(ctx,
			`UPDATE integration_syncs SET status = 'failed', finished_at = now(), error_code = $2, error_message = $3
			  WHERE id = $1 AND status = 'running'`, run.ID, code, message)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		c, err := s.getConnection(ctx, tx, conn.ID, true)
		if err != nil {
			return err
		}
		if c.Status == StatusSyncing {
			if _, err := tx.Exec(ctx,
				`UPDATE integrations SET status = $2, status_reason = $3, last_error = $3, last_error_at = now(),
				        error_count = error_count + 1, next_sync_at = NULL
				  WHERE id = $1`, c.ID, status, message); err != nil {
				return err
			}
		}
		after := map[string]any{"integration_sync_id": run.ID, "status": status, "error_code": code, "message": message}
		if err := ops.LogTx(ctx, tx, s.entry(ops.Entry{ActorType: "integration"}, c, "integrations.sync_failed", summary(c), after)); err != nil {
			return err
		}
		title := "Sincronização falhou: " + c.DisplayName
		if status == StatusAuthExpired {
			title = "Integração precisa de nova autorização: " + c.DisplayName
		}
		if err := ops.NotifyTx(ctx, tx, ops.Notification{
			ClientID: &c.ClientID, Kind: "integrations.sync_failed", Severity: "warning", Title: title, Body: message,
			Link: "/integracoes/" + c.ID.String(), EntityType: "integration", EntityID: c.ID.String(),
		}); err != nil {
			return err
		}
		if s.mailer == nil {
			return nil
		}
		return s.mailer.EnqueueToClientTx(ctx, tx, c.ClientID, "integrations.read", notify.Request{
			Template:   "integration.sync_failed",
			EntityType: "integration",
			EntityID:   c.ID.String(),
			Vars:       map[string]string{"provider": c.DisplayName},
			Facts: []notify.Fact{
				{Label: "Situação", Value: status},
				{Label: "Motivo", Value: message},
			},
			ActionPath: "/integracoes/" + c.ID.String(),
		})
	})
	if err != nil {
		return err
	}
	if retry {
		return errors.New(code + ": " + message)
	}
	return nil
}
