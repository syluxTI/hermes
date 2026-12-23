package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

// ReasonExternalSuggestion marca o resultado que entrou na fila de revisão por sugestão externa ao motor.
const ReasonExternalSuggestion = "external_suggestion"

// MaxSuggestedCandidates limita quantas contrapartes uma sugestão externa pode apontar.
const MaxSuggestedCandidates = 5

// ReviewSuggestion aponta possíveis contrapartes (movimentações) para uma transação.
type ReviewSuggestion struct {
	TransactionID uuid.UUID
	MovementIDs   []uuid.UUID
	// Source descreve de onde veio a sugestão; entra na justificativa do resultado.
	Source string
}

// SuggestForReviewTx põe uma sugestão externa (BR-103) na fila de revisão humana, na transação do
// chamador: cria um resultado awaiting_review para a transação, com as movimentações apontadas como
// candidatas. Nada é associado: a associação só existe se uma pessoa aprovar um candidato, pelo fluxo
// normal da fila. Critérios, confiança e diferença de cada candidato vêm do avaliador determinístico
// do motor (BR-100), nunca de quem sugeriu.
func (s *Service) SuggestForReviewTx(ctx context.Context, tx pgx.Tx, scope db.Scope, req ReviewSuggestion,
	info RequestInfo) (uuid.UUID, error) {
	if scope.UserID == nil {
		return uuid.Nil, errors.New("sugestão de conciliação sem usuário identificado")
	}
	if len(req.MovementIDs) == 0 || len(req.MovementIDs) > MaxSuggestedCandidates {
		return uuid.Nil, invalid("movement_ids", "invalid_value")
	}
	ruleset, err := s.currentRuleset(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	scorer, err := engine.NewScorer(ruleset)
	if err != nil {
		return uuid.Nil, err
	}
	d := &decision{s: s, tx: tx, scope: scope, info: info, user: *scope.UserID}

	t, err := scanTransactionInput(tx.QueryRow(ctx, `SELECT `+transactionInputColumns+`
		FROM transactions t LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id
		WHERE t.id = $1 AND t.deleted_at IS NULL`, req.TransactionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	if err != nil {
		return uuid.Nil, err
	}
	var clientID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT client_id FROM transactions WHERE id = $1`, req.TransactionID).Scan(&clientID); err != nil {
		return uuid.Nil, err
	}
	if err := clientLock(ctx, tx, clientID); err != nil {
		return uuid.Nil, err
	}
	scorer.PrepareTransaction(&t)

	current, err := activeItems(ctx, tx, []uuid.UUID{t.ID}, req.MovementIDs)
	if err != nil {
		return uuid.Nil, err
	}
	if !available(current[t.ID]) {
		return uuid.Nil, conflict("reconciliation_already_matched",
			"A transação já está em uma associação vigente. Desassocie-a antes de sugerir outra contraparte.")
	}
	rejected, err := rejectedPairs(ctx, tx, []uuid.UUID{t.ID}, req.MovementIDs)
	if err != nil {
		return uuid.Nil, err
	}

	type suggested struct {
		id uuid.UUID
		ev engine.Evaluation
	}
	var candidates []suggested
	seen := map[uuid.UUID]bool{}
	for _, movID := range req.MovementIDs {
		if seen[movID] {
			continue
		}
		seen[movID] = true
		m, err := scanMovementInput(tx.QueryRow(ctx, `SELECT `+movementInputColumns+`
			FROM financial_movements m JOIN financial_accounts fa ON fa.id = m.financial_account_id
			WHERE m.id = $1 AND m.client_id = $2`, movID, clientID))
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return uuid.Nil, err
		}
		// BR-002: moedas diferentes nunca se correspondem; o sentido também tem de ser o mesmo.
		if m.Currency != t.Currency || m.Direction != t.Direction {
			continue
		}
		if !available(current[movID]) || rejected[engine.Pair{TransactionID: t.ID, MovementID: movID}] {
			continue
		}
		scorer.PrepareMovement(&m)
		candidates = append(candidates, suggested{id: movID, ev: scorer.Pair(&t, &m)})
	}
	if len(candidates) == 0 {
		return uuid.Nil, conflict("reconciliation_suggestion_unavailable",
			"Nenhuma das movimentações sugeridas pode ser candidata: já estão associadas, foram rejeitadas por uma pessoa, ou têm moeda ou sentido diferentes da transação.")
	}

	// A ordem dos candidatos é a do avaliador (maior confiança primeiro), não a de quem sugeriu.
	sort.SliceStable(candidates, func(i, j int) bool {
		if cmp := candidates[i].ev.Confidence.Cmp(candidates[j].ev.Confidence); cmp != 0 {
			return cmp > 0
		}
		return candidates[i].id.String() < candidates[j].id.String()
	})

	source := req.Source
	if source == "" {
		source = "origem externa ao motor"
	}
	newID := uuid.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO reconciliation_items (id, client_id, seq, origin, status, match_type, cardinality, reason_code,
		        criteria, currency, transaction_amount, justification, remarks, review_state, created_by)
		VALUES ($1, $2, 0, 'manual', $3, 'none', 'none', $4, '[]'::jsonb, $5, $6::numeric, $7, $8, 'pending', $9)`,
		newID, clientID, engine.StatusAwaitingReview, ReasonExternalSuggestion, t.Currency, t.Gross.StringFixed(6),
		"Sugestão de contraparte encaminhada para revisão humana ("+source+"). Nenhuma associação foi feita.",
		"Os critérios e a confiança de cada candidato foram calculados pelo avaliador do motor, não por quem sugeriu.",
		d.user); err != nil {
		return uuid.Nil, fmt.Errorf("gravação da sugestão para revisão falhou: %w", err)
	}
	// O resultado anterior da transação (sem correspondência ou aguardando revisão) sai de cena.
	if prev := current[t.ID]; prev != nil {
		if err := d.end(ctx, prev.ID, EndReplaced, "Substituído por uma sugestão encaminhada para revisão.", &newID); err != nil {
			return uuid.Nil, err
		}
	}
	if err := d.insertMembers(ctx, clientID, newID, []uuid.UUID{t.ID}, []string{t.Gross.StringFixed(6)}, nil, nil); err != nil {
		return uuid.Nil, err
	}
	movIDs := make([]uuid.UUID, 0, len(candidates))
	for i, c := range candidates {
		matchType := engine.MatchApproximate
		if c.ev.Exact {
			matchType = engine.MatchExact
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO reconciliation_candidates (client_id, item_id, rank, movement_id, match_type, confidence,
			        criteria, matched_criteria, value_agrees, amount_basis, amount_difference, date_difference_days)
			VALUES ($1, $2, $3, $4, $5, $6::numeric, $7::jsonb, $8, $9, $10, $11::numeric, $12)`,
			clientID, newID, i+1, c.id, matchType, c.ev.Confidence.StringFixed(4), criteriaJSON(c.ev.Criteria),
			c.ev.Matched, c.ev.ValueAgrees, nullableText(c.ev.Basis), c.ev.Difference.StringFixed(6),
			int32(c.ev.DateDiff)); err != nil {
			return uuid.Nil, fmt.Errorf("gravação do candidato sugerido falhou: %w", err)
		}
		movIDs = append(movIDs, c.id)
	}
	if err := syncRecords(ctx, tx, clientID, []uuid.UUID{t.ID}, nil); err != nil {
		return uuid.Nil, err
	}
	return newID, ops.LogTx(ctx, tx, ops.Entry{
		ClientID: &clientID, ActorUserID: &d.user, Action: "reconciliation.suggestion_queued",
		EntityType: "reconciliation_item", EntityID: newID.String(),
		After: map[string]any{"status": engine.StatusAwaitingReview, "transaction_id": t.ID,
			"candidate_movement_ids": movIDs, "source": source},
		IP: info.IP, UserAgent: info.UserAgent, RequestID: info.RequestID,
	})
}
