package ingestion

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
)

// Motivos gravados quando a ingestão é encerrada porque o trabalho dela não vai mais acontecer.
const (
	reasonExhausted = "O processamento do arquivo falhou repetidas vezes por erro interno e não será repetido sozinho. " +
		"Reprocesse a importação ou acione o suporte."
	reasonTaskGone = "O processamento desta importação foi interrompido: a tarefa correspondente falhou em definitivo " +
		"e não será retomada sozinha. Reprocesse a importação ou acione o suporte."
	reasonTaskCancelled = "A tarefa de processamento desta importação foi cancelada na fila antes de terminar. " +
		"Reprocesse a importação para retomar."
)

// transientStatuses são os estados em que a ingestão depende de uma tarefa da fila para avançar.
var transientStatuses = []string{StatusUploaded, StatusParsing, StatusValidating}

func isTransient(status string) bool {
	for _, candidate := range transientStatuses {
		if candidate == status {
			return true
		}
	}
	return false
}

// settle fecha o resultado de um handler. Quando o erro é definitivo, ou a tentativa é a última, a
// tarefa vai para a fila morta e ninguém mais tocará na ingestão: ela é marcada como failed aqui,
// para não ficar presa em parsing ou validating. Erros de leitura já chegam tratados por readFailure.
func (s *Service) settle(ctx context.Context, job jobs.Job, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		// Desligamento ou estouro de prazo: se a tentativa contar e for a última, a reconciliação encerra.
		return err
	}
	if !jobs.IsPermanent(err) && job.Attempt < job.MaxAttempts {
		return err
	}
	p, scope, decodeErr := decodeJob(job)
	if decodeErr != nil {
		return err
	}
	if _, failErr := s.failTransient(ctx, scope, p.IngestionID, &p.Attempt, reasonExhausted, false); failErr != nil {
		s.logger.Error("ingestão não pôde ser marcada como falha na última tentativa",
			slog.String("ingestao", p.IngestionID.String()), slog.String("erro", failErr.Error()))
	}
	return err
}

// failTransient marca como failed uma ingestão que está em estado transitório. attempt, quando
// informado, restringe à tentativa da tarefa. Com orphanOnly, só age se não houver tarefa viva
// (queued ou running) para a ingestão — conferido com a linha travada, de modo que um
// reprocessamento concorrente não seja atropelado.
func (s *Service) failTransient(ctx context.Context, scope db.Scope, id uuid.UUID, attempt *int, reason string,
	orphanOnly bool) (bool, error) {
	applied := false
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := getRecord(ctx, tx, id, true)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !isTransient(rec.Status) || (attempt != nil && rec.Attempt != *attempt) {
			return nil
		}
		if orphanOnly {
			var alive bool
			var lastError *string
			if err := tx.QueryRow(ctx,
				`SELECT EXISTS (SELECT 1 FROM tasks t WHERE t.queue = $1 AND t.status IN ('queued', 'running')
						AND t.payload->>'ingestion_id' = $2),
					(SELECT t.last_error FROM tasks t WHERE t.queue = $1 AND t.payload->>'ingestion_id' = $2
					 ORDER BY t.created_at DESC, t.id DESC LIMIT 1)`,
				QueueName, id.String()).Scan(&alive, &lastError); err != nil {
				return err
			}
			if alive {
				return nil
			}
			if lastError != nil && strings.HasPrefix(*lastError, "cancelada por") {
				reason = reasonTaskCancelled
			}
		}
		if err := deleteUnpromotedStaging(ctx, tx, rec.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE ingestions SET status = 'failed', failure_reason = $2 WHERE id = $1`, rec.ID, reason); err != nil {
			return err
		}
		applied = true
		return s.record(ctx, tx, rec, "ingestion.failed", rec.Status,
			map[string]any{"status": StatusFailed, "failure_reason": reason, "attempt": rec.Attempt},
			"warning", "Importação não concluída: "+rec.FileName, reason)
	})
	return applied && err == nil, err
}

// ReconcileStuck encerra como failed, com motivo, as ingestões em estado transitório (uploaded,
// parsing, validating) cuja tarefa não existe mais como trabalho pendente: foi para a fila morta,
// falhou, foi cancelada ou sumiu. Devolve quantas foram encerradas. É para ser chamada
// periodicamente pelo worker; é segura sob concorrência com o próprio pipeline.
func (s *Service) ReconcileStuck(ctx context.Context) (int, error) {
	return s.reconcileStuck(ctx, nil)
}

func (s *Service) reconcileStuck(ctx context.Context, clientIDs []uuid.UUID) (int, error) {
	scope := db.UnrestrictedScope(nil)
	type candidate struct {
		id       uuid.UUID
		clientID uuid.UUID
	}
	var candidates []candidate
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT i.id, i.client_id FROM ingestions i
			 WHERE i.status = ANY($1) AND ($2::uuid[] IS NULL OR i.client_id = ANY($2))
			   AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.queue = $3 AND t.status IN ('queued', 'running')
					AND t.payload->>'ingestion_id' = i.id::text)
			 ORDER BY i.updated_at LIMIT 500`, transientStatuses, clientIDs, QueueName)
		if err != nil {
			return err
		}
		candidates, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (candidate, error) {
			var c candidate
			err := row.Scan(&c.id, &c.clientID)
			return c, err
		})
		return err
	})
	if err != nil {
		return 0, err
	}
	closed := 0
	for _, c := range candidates {
		// Cada ingestão é encerrada no escopo do próprio cliente, como faz o handler da tarefa.
		applied, err := s.failTransient(ctx, db.Scope{ClientIDs: []uuid.UUID{c.clientID}}, c.id, nil, reasonTaskGone, true)
		if err != nil {
			return closed, err
		}
		if applied {
			closed++
			s.logger.Warn("ingestão sem tarefa pendente encerrada como falha", slog.String("ingestao", c.id.String()))
		}
	}
	return closed, nil
}
