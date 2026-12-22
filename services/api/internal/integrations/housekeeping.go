package integrations

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const (
	// stuckAfter: tempo sem progresso depois do qual uma execução sem tarefa viva é dada como morta.
	stuckAfter = 15 * time.Minute
	// scheduleBatch limita quantas conexões uma passada do agendador enfileira.
	scheduleBatch = 50
)

const interruptedMessage = "A execução foi interrompida e a tarefa que a processava não existe mais. " +
	"O que foi lido até o cursor está gravado; teste a conexão e sincronize de novo para continuar."

// ReconcileStuck encerra, com motivo legível, o que ficou em estado transitório sem ninguém trabalhando:
// execução cuja tarefa morreu, teste de conexão que não terminou e evento de webhook cuja tarefa morreu.
// Nada é apagado nem refeito aqui; o estado só passa a dizer a verdade.
func (s *Service) ReconcileStuck(ctx context.Context) (int, error) {
	changed := 0
	err := s.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		cutoff := s.now().Add(-stuckAfter)
		rows, err := tx.Query(ctx,
			`UPDATE integration_syncs r SET status = 'failed', finished_at = now(), error_code = 'interrupted', error_message = $2
			  WHERE r.status IN ('queued', 'running', 'partial') AND r.updated_at < $1
			    AND NOT EXISTS (SELECT 1 FROM tasks t
			                     WHERE t.queue = $3 AND t.idempotency_key = $4 || r.id::text
			                       AND t.status IN ('queued', 'running'))
			RETURNING r.integration_id`, cutoff, interruptedMessage, QueueName, TaskSync+":")
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		changed += len(ids)
		for _, id := range ids {
			tag, err := tx.Exec(ctx,
				`UPDATE integrations SET status = 'connection_error', status_reason = $2, last_error = $2, last_error_at = now(),
				        error_count = error_count + 1, next_sync_at = NULL
				  WHERE id = $1 AND status = 'syncing'`, id, interruptedMessage)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			var clientID uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT client_id FROM integrations WHERE id = $1`, id).Scan(&clientID); err != nil {
				return err
			}
			if err := ops.LogTx(ctx, tx, ops.Entry{
				ClientID: &clientID, ActorType: "system", Action: "integrations.sync_failed", EntityType: "integration",
				EntityID: id.String(), After: map[string]any{"status": StatusConnectionError, "error_code": "interrupted"},
			}); err != nil {
				return err
			}
		}
		// Conexão marcada como sincronizando sem nenhuma execução viva.
		tag, err := tx.Exec(ctx,
			`UPDATE integrations i SET status = 'connection_error', status_reason = $2, last_error = $2, last_error_at = now(),
			        next_sync_at = NULL
			  WHERE i.status = 'syncing' AND i.updated_at < $1
			    AND NOT EXISTS (SELECT 1 FROM integration_syncs r
			                     WHERE r.integration_id = i.id AND r.status IN ('queued', 'running', 'partial'))`,
			cutoff, interruptedMessage)
		if err != nil {
			return err
		}
		changed += int(tag.RowsAffected())
		// Teste de conexão que não gravou resultado (a API caiu no meio da chamada).
		tag, err = tx.Exec(ctx,
			`UPDATE integrations SET status = 'connection_error', status_reason = $2, last_error = $2, last_error_at = now()
			  WHERE status = 'connecting' AND updated_at < $1`,
			cutoff, "O teste de conexão foi interrompido antes de terminar. Teste novamente.")
		if err != nil {
			return err
		}
		changed += int(tag.RowsAffected())
		tag, err = tx.Exec(ctx,
			`UPDATE webhook_events e SET status = 'failed', processed_at = now(), reason = $2
			  WHERE e.status = 'received' AND e.received_at < $1
			    AND NOT EXISTS (SELECT 1 FROM tasks t
			                     WHERE t.queue = $3 AND t.idempotency_key = $4 || e.id::text
			                       AND t.status IN ('queued', 'running'))`,
			cutoff, "A tarefa que processaria o evento não existe mais. O evento permanece guardado.", QueueName, TaskWebhook+":")
		if err != nil {
			return err
		}
		changed += int(tag.RowsAffected())
		return nil
	})
	return changed, err
}

// ScheduleDue enfileira a sincronização incremental das conexões conectadas cujo horário chegou.
// Conexão em qualquer outro estado não é agendada: erro e autorização expirada esperam ação humana.
func (s *Service) ScheduleDue(ctx context.Context) (int, error) {
	system := db.UnrestrictedScope(nil)
	var ids []uuid.UUID
	err := s.database.InScope(ctx, system, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id FROM integrations
			  WHERE status = 'connected' AND deleted_at IS NULL AND next_sync_at IS NOT NULL AND next_sync_at <= $1
			  ORDER BY next_sync_at LIMIT $2`, s.now(), scheduleBatch)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return 0, err
	}
	started := 0
	for _, id := range ids {
		_, err := s.StartSync(ctx, system, ops.Entry{ActorType: "system"}, id, SyncInput{Mode: SyncIncremental, Trigger: "scheduled"})
		var state *StateError
		var unavailable *UnavailableError
		switch {
		case err == nil:
			started++
		case errors.As(err, &state), errors.As(err, &unavailable), errors.Is(err, ErrNotFound):
			// O estado mudou entre a consulta e o início, ou não há o que sincronizar: não é falha do agendador.
			if errors.As(err, &unavailable) {
				_ = s.database.InScope(ctx, system, func(ctx context.Context, tx pgx.Tx) error {
					_, err := tx.Exec(ctx, `UPDATE integrations SET next_sync_at = NULL WHERE id = $1 AND status = 'connected'`, id)
					return err
				})
			}
		default:
			s.logger.Error("agendamento de sincronização falhou", slog.String("integracao", id.String()), slog.String("erro", err.Error()))
		}
	}
	return started, nil
}
