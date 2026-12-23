package audits

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// Ligação com contestações: o pacote disputes registra, dentro da transação dele, o que aconteceu com
// o achado. O histórico do achado continua tendo um único escritor.

// DisputeEvents são os eventos de histórico que uma contestação pode registrar em um achado.
var DisputeEvents = []string{"dispute_linked", "dispute_unlinked", "recovery_recorded", "recovery_reversed"}

// RecordDisputeEventTx grava no histórico do achado um evento vindo de uma contestação.
func RecordDisputeEventTx(ctx context.Context, tx pgx.Tx, clientID, findingID uuid.UUID, event, rationale string,
	details any, actor *uuid.UUID) error {
	if !oneOf(event, DisputeEvents) {
		return fmt.Errorf("evento de contestação desconhecido: %s", event)
	}
	actorType := "user"
	if actor == nil {
		actorType = "system"
	}
	return history(ctx, tx, clientID, findingID, event, nil, nil, nil, nil, rationale, details, actor, actorType)
}

// AdjustRecoveredTx soma delta (negativo em estorno) ao valor recuperado do achado.
func AdjustRecoveredTx(ctx context.Context, tx pgx.Tx, findingID uuid.UUID, delta decimal.Decimal) error {
	tag, err := tx.Exec(ctx, `UPDATE audit_findings SET recovered_amount = recovered_amount + $2::numeric WHERE id = $1`,
		findingID, delta.String())
	if err != nil {
		return fmt.Errorf("atualização do valor recuperado do achado falhou: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}
