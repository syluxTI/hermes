package contracts

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const usageSelect = `
	SELECT u.id, u.client_id, u.clause_id, x.contract_id, x.label, x.clause_type, x.version,
	       u.entity_type, u.entity_id, u.used_for_date::text, u.note, u.registered_at,
	       u.stale, u.stale_at, u.stale_reason, u.stale_cause_clause_id, u.resolved_at, u.resolution_note
	  FROM contract_clause_usages u
	  JOIN contract_clauses x ON x.id = u.clause_id`

func collectUsages(rows pgx.Rows) ([]ClauseUsage, error) {
	defer rows.Close()
	out := []ClauseUsage{}
	for rows.Next() {
		var u ClauseUsage
		if err := rows.Scan(&u.ID, &u.ClientID, &u.ClauseID, &u.ContractID, &u.ClauseLabel, &u.ClauseType, &u.ClauseVersion,
			&u.EntityType, &u.EntityID, &u.UsedForDate, &u.Note, &u.RegisteredAt,
			&u.Stale, &u.StaleAt, &u.StaleReason, &u.StaleCauseClauseID, &u.ResolvedAt, &u.ResolutionNote); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// RegisterClauseUseTx registra, na transação do chamador, que uma entidade (um achado de auditoria, uma
// taxa esperada...) usou uma versão de cláusula como fundamento. É tudo o que a Fase 7 precisa fazer para
// ser avisada quando a cláusula mudar: a partir daí, correção, sucessão, rejeição da cláusula ou
// encerramento do contrato marcam o uso como desatualizado (stale) e notificam.
//
// É idempotente por (cláusula, entity_type, entity_id): repetir atualiza a data e a nota, sem duplicar e
// sem apagar uma sinalização já feita. Se a versão informada já não está em vigor (substituída ou
// rejeitada), o uso nasce desatualizado, com o motivo. Devolve ErrClauseNotFound se a cláusula não
// existe no escopo da transação.
func RegisterClauseUseTx(ctx context.Context, tx pgx.Tx, use ClauseUse) error {
	entityType := strings.TrimSpace(use.EntityType)
	entityID := strings.TrimSpace(use.EntityID)
	if entityType == "" || entityID == "" {
		return errors.New("uso de cláusula: entity_type e entity_id são obrigatórios")
	}
	var clientID uuid.UUID
	var replaced bool
	var status string
	err := tx.QueryRow(ctx,
		`SELECT client_id, replaced_at IS NOT NULL, validation_status FROM contract_clauses WHERE id = $1`, use.ClauseID).
		Scan(&clientID, &replaced, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrClauseNotFound
	}
	if err != nil {
		return err
	}
	var usedFor *string
	if use.UsedForDate != nil {
		text := use.UsedForDate.Format(time.DateOnly)
		usedFor = &text
	}
	var staleReason *string
	switch {
	case replaced:
		text := "A versão de cláusula usada já havia sido substituída por uma correção"
		staleReason = &text
	case status == "rejected":
		text := "A versão de cláusula usada foi rejeitada na validação"
		staleReason = &text
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO contract_clause_usages
		   (client_id, clause_id, entity_type, entity_id, used_for_date, note, registered_by, stale, stale_at, stale_reason)
		 VALUES ($1, $2, $3, $4, $5::date, $6, $7, $8::text IS NOT NULL,
		         CASE WHEN $8::text IS NOT NULL THEN now() END, $8)
		 ON CONFLICT (clause_id, entity_type, entity_id)
		 DO UPDATE SET used_for_date = EXCLUDED.used_for_date, note = EXCLUDED.note`,
		clientID, use.ClauseID, entityType, entityID, usedFor, trimmedPtr(&use.Note), use.RegisteredBy, staleReason)
	if err != nil {
		return fmt.Errorf("registro de uso de cláusula falhou: %w", err)
	}
	return nil
}

// StaleUsesTx devolve os usos desatualizados e ainda não resolvidos de uma entidade: é como a Fase 7
// pergunta "este achado precisa ser reavaliado?".
func StaleUsesTx(ctx context.Context, tx pgx.Tx, entityType, entityID string) ([]ClauseUsage, error) {
	rows, err := tx.Query(ctx, usageSelect+
		` WHERE u.entity_type = $1 AND u.entity_id = $2 AND u.stale AND u.resolved_at IS NULL
		  ORDER BY u.stale_at, u.id`, entityType, entityID)
	if err != nil {
		return nil, err
	}
	return collectUsages(rows)
}

// ResolveStaleUseTx registra que o dependente foi reavaliado. O uso continua no histórico, com quem
// resolveu, quando e a nota. Devolve ErrUsageNotFound se o uso não existe no escopo, não está
// desatualizado ou já foi resolvido.
func ResolveStaleUseTx(ctx context.Context, tx pgx.Tx, usageID uuid.UUID, by *uuid.UUID, note string) error {
	tag, err := tx.Exec(ctx,
		`UPDATE contract_clause_usages SET resolved_at = now(), resolved_by = $2, resolution_note = $3
		  WHERE id = $1 AND stale AND resolved_at IS NULL`, usageID, by, trimmedPtr(&note))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrUsageNotFound
	}
	return nil
}

// flagUsagesTx marca como desatualizados os usos que casam com where (aliases: u = uso, x = cláusula)
// e, se houver algum, grava a trilha e notifica — na mesma transação da mudança que os afetou.
func flagUsagesTx(ctx context.Context, tx pgx.Tx, mailer notify.Dispatcher, contract *Contract, actor Actor,
	cause *uuid.UUID, reason, where string, args ...any) error {
	n := len(args)
	query := fmt.Sprintf(
		`UPDATE contract_clause_usages t
		    SET stale = true, stale_at = now(), stale_reason = $%d, stale_cause_clause_id = $%d,
		        resolved_at = NULL, resolved_by = NULL, resolution_note = NULL
		   FROM contract_clause_usages u JOIN contract_clauses x ON x.id = u.clause_id
		  WHERE t.id = u.id AND (%s)
		 RETURNING t.entity_type, t.entity_id`, n+1, n+2, where)
	rows, err := tx.Query(ctx, query, append(append([]any{}, args...), reason, cause)...)
	if err != nil {
		return err
	}
	type entity struct {
		Type string `json:"entity_type"`
		ID   string `json:"entity_id"`
	}
	flagged, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (entity, error) {
		var e entity
		err := row.Scan(&e.Type, &e.ID)
		return e, err
	})
	if err != nil {
		return err
	}
	if len(flagged) == 0 {
		return nil
	}
	sample := flagged
	if len(sample) > 50 {
		sample = sample[:50]
	}
	if err := logTx(ctx, tx, contract.ClientID, actor, "contracts.clause_dependents_flagged", "contract", contract.ID, nil,
		map[string]any{"count": len(flagged), "reason": reason, "cause_clause_id": cause, "dependents": sample}); err != nil {
		return err
	}
	clientID := contract.ClientID
	if err := ops.NotifyTx(ctx, tx, ops.Notification{
		ClientID: &clientID,
		Kind:     "contracts.clause_changed",
		Severity: "warning",
		Title:    "Cláusula alterada: há análises a reavaliar",
		Body: fmt.Sprintf("%d registro(s) que usaram cláusula do contrato \"%s\" foram sinalizados para reavaliação. %s",
			len(flagged), contract.Title, reason),
		Link:       "/contratos/" + contract.ID.String(),
		EntityType: "contract",
		EntityID:   contract.ID.String(),
	}); err != nil {
		return err
	}
	if mailer == nil {
		return nil
	}
	return mailer.EnqueueToClientTx(ctx, tx, clientID, "contracts.read", notify.Request{
		Template:   "contract.clause_changed",
		EntityType: "contract",
		EntityID:   contract.ID.String(),
		Vars:       map[string]string{"contract": contract.Title},
		Facts: []notify.Fact{
			{Label: "Registros a reavaliar", Value: strconv.Itoa(len(flagged)), Mono: true},
			{Label: "Motivo", Value: reason},
		},
		ActionPath: "/contratos/" + contract.ID.String(),
	})
}

// ListDependents lista os usos de cláusulas do contrato. stale nulo devolve todos.
func (s *Service) ListDependents(ctx context.Context, scope db.Scope, contractID uuid.UUID, stale *bool) ([]ClauseUsage, error) {
	var out []ClauseUsage
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := getContractTx(ctx, tx, contractID, false); err != nil {
			return err
		}
		query := usageSelect + ` WHERE x.contract_id = $1`
		args := []any{contractID}
		if stale != nil {
			if *stale {
				query += ` AND u.stale AND u.resolved_at IS NULL`
			} else {
				query += ` AND (NOT u.stale OR u.resolved_at IS NOT NULL)`
			}
		}
		rows, err := tx.Query(ctx, query+` ORDER BY u.stale DESC, u.registered_at DESC, u.id LIMIT 500`, args...)
		if err != nil {
			return err
		}
		out, err = collectUsages(rows)
		return err
	})
	return out, err
}
