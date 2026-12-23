package reconciliation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

func addDecimalText(a, b string) (string, error) {
	x, err := decimal.NewFromString(a)
	if err != nil {
		return "", err
	}
	y, err := decimal.NewFromString(b)
	if err != nil {
		return "", err
	}
	return x.Add(y).StringFixed(6), nil
}

// cleanJustification exige a justificativa de toda decisão humana (BR-029).
func cleanJustification(raw string) (string, []httpx.FieldError) {
	text := strings.TrimSpace(raw)
	switch n := utf8.RuneCountInString(text); {
	case n == 0:
		return "", []httpx.FieldError{{Field: "justification", Code: "required"}}
	case n < minJustification:
		return "", []httpx.FieldError{{Field: "justification", Code: "too_short"}}
	case n > maxJustification:
		return "", []httpx.FieldError{{Field: "justification", Code: "too_long"}}
	}
	return text, nil
}

type decision struct {
	s     *Service
	tx    pgx.Tx
	scope db.Scope
	info  RequestInfo
	user  uuid.UUID
}

// decide abre a transação de uma decisão humana sobre um resultado: localiza o resultado no escopo,
// toma a trava do cliente e só então relê o resultado, já com o estado final de quem chegou antes.
func (s *Service) decide(ctx context.Context, scope db.Scope, itemID uuid.UUID, info RequestInfo,
	fn func(ctx context.Context, d *decision, item *Item) (uuid.UUID, error)) (*ItemDetail, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("decisão de conciliação sem usuário identificado")
	}
	var detail *ItemDetail
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var clientID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT client_id FROM reconciliation_items WHERE id = $1`, itemID).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := clientLock(ctx, tx, clientID); err != nil {
			return err
		}
		item, err := getItemTx(ctx, tx, itemID)
		if err != nil {
			return err
		}
		d := &decision{s: s, tx: tx, scope: scope, info: info, user: *scope.UserID}
		resultID, err := fn(ctx, d, item)
		if err != nil {
			return err
		}
		detail, err = itemDetailTx(ctx, tx, resultID)
		return err
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	return detail, nil, nil
}

func memberIDs(item *Item) (txIDs, movIDs []uuid.UUID) {
	for _, r := range item.Transactions {
		txIDs = append(txIDs, r.ID)
	}
	for _, r := range item.Movements {
		movIDs = append(movIDs, r.ID)
	}
	return txIDs, movIDs
}

func twoSided(item *Item) bool {
	return len(item.Transactions) > 0 && len(item.Movements) > 0
}

func (d *decision) event(ctx context.Context, clientID, itemID uuid.UUID, eventType, justification string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = d.tx.Exec(ctx, `
		INSERT INTO reconciliation_events (client_id, item_id, event_type, actor_user_id, justification, details)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb)`, clientID, itemID, eventType, d.user, justification, string(raw))
	if err != nil {
		return fmt.Errorf("gravação do histórico da decisão falhou: %w", err)
	}
	return nil
}

func (d *decision) log(ctx context.Context, clientID, itemID uuid.UUID, action string, before, after any) error {
	return ops.LogTx(ctx, d.tx, ops.Entry{
		ClientID: &clientID, ActorUserID: &d.user, Action: action, EntityType: "reconciliation_item",
		EntityID: itemID.String(), Before: before, After: after,
		IP: d.info.IP, UserAgent: d.info.UserAgent, RequestID: d.info.RequestID,
	})
}

// end encerra um resultado: ele deixa de valer, mas continua no histórico com autor, instante e motivo.
func (d *decision) end(ctx context.Context, itemID uuid.UUID, kind, reason string, replacedBy *uuid.UUID) error {
	if _, err := d.tx.Exec(ctx, `
		UPDATE reconciliation_items
		   SET active = false, ended_at = now(), ended_by = $2, end_kind = $3, end_reason = $4, replaced_by_item_id = $5
		 WHERE id = $1 AND active`, itemID, d.user, kind, reason, replacedBy); err != nil {
		return fmt.Errorf("encerramento do resultado falhou: %w", err)
	}
	if _, err := d.tx.Exec(ctx, `UPDATE reconciliation_item_members SET active = false WHERE item_id = $1 AND active`,
		itemID); err != nil {
		return fmt.Errorf("encerramento do resultado falhou: %w", err)
	}
	return nil
}

func (d *decision) rejectPair(ctx context.Context, clientID, itemID, txID, movID uuid.UUID, reason string) error {
	_, err := d.tx.Exec(ctx, `
		INSERT INTO reconciliation_rejections (client_id, kind, transaction_id, movement_id, item_id, reason, rejected_by)
		VALUES ($1, 'match', $2, $3, $4, $5, $6)
		ON CONFLICT (transaction_id, movement_id) WHERE kind = 'match' AND revoked_at IS NULL DO NOTHING`,
		clientID, txID, movID, itemID, reason, d.user)
	if err != nil {
		return fmt.Errorf("gravação da rejeição falhou: %w", err)
	}
	return nil
}

func itemSnapshot(item *Item) map[string]any {
	txIDs, movIDs := memberIDs(item)
	return map[string]any{
		"status": item.Status, "match_type": item.MatchType, "origin": item.Origin, "review_state": item.ReviewState,
		"active": item.Active, "confidence": item.Confidence, "amount_difference": item.AmountDifference,
		"transaction_ids": txIDs, "movement_ids": movIDs,
	}
}

// Approve registra a aprovação humana de um resultado na fila de revisão.
//
// Resultado que já associa os dois lados (ressalva, divergência, inconsistência crítica), duplicidade
// e inconsistência de identidade: a aprovação confirma o resultado e o tira do alcance das próximas
// execuções. Resultado que aguarda revisão: é obrigatório indicar o candidato; a sugestão vira uma
// associação decidida por uma pessoa, e os resultados anteriores dos dois registros são encerrados.
func (s *Service) Approve(ctx context.Context, scope db.Scope, itemID uuid.UUID, candidateID *uuid.UUID,
	justification string, info RequestInfo) (*ItemDetail, []httpx.FieldError, error) {
	text, fields := cleanJustification(justification)
	if len(fields) > 0 {
		return nil, fields, nil
	}
	return s.decide(ctx, scope, itemID, info, func(ctx context.Context, d *decision, item *Item) (uuid.UUID, error) {
		if !item.Active {
			return uuid.Nil, conflict("reconciliation_item_inactive", "Este resultado já foi encerrado e não aceita decisão.")
		}
		if item.ReviewState != ReviewPending {
			return uuid.Nil, conflict("reconciliation_not_pending", "Este resultado não está pendente de revisão.")
		}
		if item.Status != engine.StatusAwaitingReview {
			if candidateID != nil {
				return uuid.Nil, invalid("candidate_id", "not_applicable")
			}
			if _, err := d.tx.Exec(ctx, `
				UPDATE reconciliation_items
				   SET review_state = 'approved', reviewed_by = $2, reviewed_at = now(), review_notes = $3
				 WHERE id = $1`, item.ID, d.user, text); err != nil {
				return uuid.Nil, fmt.Errorf("gravação da aprovação falhou: %w", err)
			}
			if err := d.event(ctx, item.ClientID, item.ID, "approved", text, map[string]any{"status": item.Status}); err != nil {
				return uuid.Nil, err
			}
			after := itemSnapshot(item)
			after["review_state"] = ReviewApproved
			after["justification"] = text
			return item.ID, d.log(ctx, item.ClientID, item.ID, "reconciliation.item_approved", itemSnapshot(item), after)
		}
		if candidateID == nil {
			return uuid.Nil, invalid("candidate_id", "required")
		}
		return d.approveSuggestion(ctx, item, *candidateID, text)
	})
}

type candidateRow struct {
	id         uuid.UUID
	txID       *uuid.UUID
	movID      *uuid.UUID
	matchType  string
	confidence string
	criteria   string
	matched    []string
	agrees     bool
	basis      *string
	difference *string
	dateDiff   *int32
	decision   string
}

func (d *decision) candidate(ctx context.Context, itemID, candidateID uuid.UUID) (*candidateRow, error) {
	var c candidateRow
	err := d.tx.QueryRow(ctx, `
		SELECT id, transaction_id, movement_id, match_type, confidence::text, criteria::text, matched_criteria,
		       value_agrees, amount_basis, amount_difference::text, date_difference_days, decision
		  FROM reconciliation_candidates WHERE id = $1 AND item_id = $2 FOR UPDATE`, candidateID, itemID).Scan(
		&c.id, &c.txID, &c.movID, &c.matchType, &c.confidence, &c.criteria, &c.matched, &c.agrees, &c.basis,
		&c.difference, &c.dateDiff, &c.decision)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, invalid("candidate_id", "not_found")
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// pairOf devolve o par transação × movimentação formado pelo registro do resultado e o candidato.
func pairOf(item *Item, c *candidateRow) (txID, movID uuid.UUID, ok bool) {
	switch {
	case len(item.Transactions) == 1 && len(item.Movements) == 0 && c.movID != nil:
		return item.Transactions[0].ID, *c.movID, true
	case len(item.Movements) == 1 && len(item.Transactions) == 0 && c.txID != nil:
		return *c.txID, item.Movements[0].ID, true
	}
	return uuid.Nil, uuid.Nil, false
}

func (d *decision) approveSuggestion(ctx context.Context, item *Item, candidateID uuid.UUID, text string) (uuid.UUID, error) {
	c, err := d.candidate(ctx, item.ID, candidateID)
	if err != nil {
		return uuid.Nil, err
	}
	if c.decision != "pending" {
		return uuid.Nil, conflict("reconciliation_candidate_decided", "Este candidato já foi decidido.")
	}
	txID, movID, ok := pairOf(item, c)
	if !ok {
		return uuid.Nil, conflict("reconciliation_candidate_invalid", "O candidato não forma um par com o registro do resultado.")
	}
	rejected, err := rejectedPairs(ctx, d.tx, []uuid.UUID{txID}, []uuid.UUID{movID})
	if err != nil {
		return uuid.Nil, err
	}
	if rejected[engine.Pair{TransactionID: txID, MovementID: movID}] {
		return uuid.Nil, conflict("reconciliation_pair_rejected",
			"Este par já foi rejeitado por uma pessoa. Para associá-lo mesmo assim, use a associação manual.")
	}
	current, err := activeItems(ctx, d.tx, []uuid.UUID{txID}, []uuid.UUID{movID})
	if err != nil {
		return uuid.Nil, err
	}
	counterpart := movID
	if len(item.Movements) == 1 {
		counterpart = txID
	}
	other := current[counterpart]
	if !available(other) {
		return uuid.Nil, conflict("reconciliation_counterpart_unavailable",
			"A contraparte já está em outro resultado vigente. Desfaça ou resolva esse resultado antes de aprovar esta sugestão.")
	}
	records, err := loadRecords(ctx, d.tx, KindTransaction, []uuid.UUID{txID})
	if err != nil {
		return uuid.Nil, err
	}
	movements, err := loadRecords(ctx, d.tx, KindMovement, []uuid.UUID{movID})
	if err != nil {
		return uuid.Nil, err
	}
	t, okT := records[txID]
	m, okM := movements[movID]
	if !okT || !okM {
		return uuid.Nil, ErrNotFound
	}
	// BR-002: moedas diferentes nunca se correspondem, nem por decisão humana.
	if t.Currency != m.Currency {
		return uuid.Nil, invalid("candidate_id", "currency_mismatch")
	}
	expected := t.Amount
	if c.basis != nil && *c.basis == engine.BasisNet && t.NetAmount != nil {
		expected = *t.NetAmount
	}
	status := engine.StatusReconciledWithRemarks
	remark := "Sugestão do motor aprovada por revisão humana."
	if !c.agrees {
		status = engine.StatusDivergent
		remark = "Sugestão do motor aprovada por revisão humana com valor divergente."
	}
	newID := uuid.New()
	if _, err := d.tx.Exec(ctx, `
		INSERT INTO reconciliation_items (id, client_id, seq, origin, status, match_type, cardinality, reason_code,
		        confidence, criteria, matched_criteria, currency, transaction_amount, movement_amount, amount_basis,
		        amount_difference, date_difference_days, justification, remarks, review_state, reviewed_by, reviewed_at,
		        review_notes, previous_item_id, created_by)
		VALUES ($1, $2, 0, 'manual', $3, $4, '1:1', $5, $6::numeric, $7::jsonb, $8, $9, $10::numeric, $11::numeric, $12,
		        $13::numeric, $14, $15, $16, 'approved', $17, now(), $18, $19, $17)`,
		newID, item.ClientID, status, c.matchType, ReasonSuggestionApproved, c.confidence, c.criteria, c.matched,
		t.Currency, expected, m.Amount, c.basis, c.difference, c.dateDiff,
		"Associação aprovada por revisão humana a partir de uma sugestão do motor (BR-029). Justificativa: "+text,
		remark, d.user, text, item.ID); err != nil {
		return uuid.Nil, fmt.Errorf("gravação da associação aprovada falhou: %w", err)
	}
	// Os resultados anteriores dos dois registros saem de cena antes de os registros entrarem no novo.
	reason := "Substituído pela associação aprovada em revisão humana."
	if err := d.end(ctx, item.ID, EndReplaced, reason, &newID); err != nil {
		return uuid.Nil, err
	}
	if other != nil && other.ID != item.ID {
		if err := d.end(ctx, other.ID, EndReplaced, reason, &newID); err != nil {
			return uuid.Nil, err
		}
		if err := d.event(ctx, item.ClientID, other.ID, "replaced", text, map[string]any{"replaced_by_item_id": newID}); err != nil {
			return uuid.Nil, err
		}
	}
	if err := d.insertMembers(ctx, item.ClientID, newID, []uuid.UUID{txID}, []string{expected}, []uuid.UUID{movID}, []string{m.Amount}); err != nil {
		return uuid.Nil, err
	}
	if _, err := d.tx.Exec(ctx, `
		UPDATE reconciliation_candidates SET decision = 'accepted', decided_by = $2, decided_at = now(), decision_notes = $3
		 WHERE id = $1`, c.id, d.user, text); err != nil {
		return uuid.Nil, fmt.Errorf("gravação da decisão do candidato falhou: %w", err)
	}
	if err := d.event(ctx, item.ClientID, item.ID, "replaced", text, map[string]any{"replaced_by_item_id": newID, "candidate_id": c.id}); err != nil {
		return uuid.Nil, err
	}
	if err := d.event(ctx, item.ClientID, newID, "suggestion_approved", text, map[string]any{
		"previous_item_id": item.ID, "candidate_id": c.id, "transaction_id": txID, "movement_id": movID,
		"confidence": c.confidence,
	}); err != nil {
		return uuid.Nil, err
	}
	if err := syncRecords(ctx, d.tx, item.ClientID, []uuid.UUID{txID}, []uuid.UUID{movID}); err != nil {
		return uuid.Nil, err
	}
	return newID, d.log(ctx, item.ClientID, newID, "reconciliation.suggestion_approved", itemSnapshot(item), map[string]any{
		"status": status, "transaction_ids": []uuid.UUID{txID}, "movement_ids": []uuid.UUID{movID},
		"confidence": c.confidence, "amount_difference": c.difference, "justification": text,
		"previous_item_id": item.ID,
	})
}

func (d *decision) insertMembers(ctx context.Context, clientID, itemID uuid.UUID, txIDs []uuid.UUID, txAmounts []string,
	movIDs []uuid.UUID, movAmounts []string) error {
	for i, id := range txIDs {
		if _, err := d.tx.Exec(ctx, `
			INSERT INTO reconciliation_item_members (client_id, item_id, side, transaction_id, position, amount)
			VALUES ($1, $2, 'transaction', $3, $4, $5::numeric)`, clientID, itemID, id, i, txAmounts[i]); err != nil {
			return fmt.Errorf("gravação dos registros da associação falhou: %w", err)
		}
	}
	for i, id := range movIDs {
		if _, err := d.tx.Exec(ctx, `
			INSERT INTO reconciliation_item_members (client_id, item_id, side, movement_id, position, amount)
			VALUES ($1, $2, 'movement', $3, $4, $5::numeric)`, clientID, itemID, id, i, movAmounts[i]); err != nil {
			return fmt.Errorf("gravação dos registros da associação falhou: %w", err)
		}
	}
	return nil
}

// Reject registra a rejeição humana de um resultado na fila de revisão.
//
// Associação (dois lados): é desfeita, e os pares ficam marcados para o motor não os refazer.
// Duplicidade: o registro deixa de ser tratado como duplicado. Aguardando revisão: rejeita o candidato
// indicado, ou todos os pendentes; sem candidato pendente, o resultado vira "sem correspondência".
func (s *Service) Reject(ctx context.Context, scope db.Scope, itemID uuid.UUID, candidateID *uuid.UUID,
	justification string, info RequestInfo) (*ItemDetail, []httpx.FieldError, error) {
	text, fields := cleanJustification(justification)
	if len(fields) > 0 {
		return nil, fields, nil
	}
	return s.decide(ctx, scope, itemID, info, func(ctx context.Context, d *decision, item *Item) (uuid.UUID, error) {
		if !item.Active {
			return uuid.Nil, conflict("reconciliation_item_inactive", "Este resultado já foi encerrado e não aceita decisão.")
		}
		if item.ReviewState != ReviewPending {
			return uuid.Nil, conflict("reconciliation_not_pending",
				"Este resultado não está pendente de revisão. Para desfazer uma associação, use a desassociação.")
		}
		before := itemSnapshot(item)
		txIDs, movIDs := memberIDs(item)
		switch {
		case item.Status == engine.StatusAwaitingReview:
			return item.ID, d.rejectCandidates(ctx, item, candidateID, text)
		case candidateID != nil:
			return uuid.Nil, invalid("candidate_id", "not_applicable")
		case twoSided(item):
			if err := d.end(ctx, item.ID, EndRejected, text, nil); err != nil {
				return uuid.Nil, err
			}
			for _, txID := range txIDs {
				for _, movID := range movIDs {
					if err := d.rejectPair(ctx, item.ClientID, item.ID, txID, movID, text); err != nil {
						return uuid.Nil, err
					}
				}
			}
		case item.Status == engine.StatusDuplicate:
			if err := d.end(ctx, item.ID, EndRejected, text, nil); err != nil {
				return uuid.Nil, err
			}
			var txID, movID *uuid.UUID
			if len(txIDs) == 1 {
				txID = &txIDs[0]
			} else if len(movIDs) == 1 {
				movID = &movIDs[0]
			}
			if _, err := d.tx.Exec(ctx, `
				INSERT INTO reconciliation_rejections (client_id, kind, transaction_id, movement_id, item_id, reason, rejected_by)
				SELECT $1, 'duplicate', $2, $3, $4, $5, $6
				 WHERE NOT EXISTS (SELECT 1 FROM reconciliation_rejections r
				                    WHERE r.kind = 'duplicate' AND r.revoked_at IS NULL
				                      AND r.transaction_id IS NOT DISTINCT FROM $2 AND r.movement_id IS NOT DISTINCT FROM $3)`,
				item.ClientID, txID, movID, item.ID, text, d.user); err != nil {
				return uuid.Nil, fmt.Errorf("gravação da rejeição falhou: %w", err)
			}
		default:
			return uuid.Nil, conflict("reconciliation_not_rejectable",
				"Este resultado descreve um fato apurado no próprio registro e não pode ser rejeitado; corrija o registro de origem.")
		}
		if _, err := d.tx.Exec(ctx, `
			UPDATE reconciliation_items SET review_state = 'rejected', reviewed_by = $2, reviewed_at = now(), review_notes = $3
			 WHERE id = $1`, item.ID, d.user, text); err != nil {
			return uuid.Nil, fmt.Errorf("gravação da rejeição falhou: %w", err)
		}
		if err := d.event(ctx, item.ClientID, item.ID, "rejected", text, map[string]any{
			"status": item.Status, "transaction_ids": txIDs, "movement_ids": movIDs,
		}); err != nil {
			return uuid.Nil, err
		}
		if err := syncRecords(ctx, d.tx, item.ClientID, txIDs, movIDs); err != nil {
			return uuid.Nil, err
		}
		after := itemSnapshot(item)
		after["active"], after["review_state"], after["justification"] = false, ReviewRejected, text
		return item.ID, d.log(ctx, item.ClientID, item.ID, "reconciliation.item_rejected", before, after)
	})
}

func (d *decision) rejectCandidates(ctx context.Context, item *Item, candidateID *uuid.UUID, text string) error {
	var targets []*candidateRow
	if candidateID != nil {
		c, err := d.candidate(ctx, item.ID, *candidateID)
		if err != nil {
			return err
		}
		if c.decision != "pending" {
			return conflict("reconciliation_candidate_decided", "Este candidato já foi decidido.")
		}
		targets = append(targets, c)
	} else {
		rows, err := d.tx.Query(ctx, `SELECT id FROM reconciliation_candidates WHERE item_id = $1 AND decision = 'pending' ORDER BY rank`, item.ID)
		if err != nil {
			return err
		}
		pending, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range pending {
			c, err := d.candidate(ctx, item.ID, id)
			if err != nil {
				return err
			}
			targets = append(targets, c)
		}
	}
	touched := map[uuid.UUID]bool{item.ID: true}
	for _, c := range targets {
		txID, movID, ok := pairOf(item, c)
		if !ok {
			return conflict("reconciliation_candidate_invalid", "O candidato não forma um par com o registro do resultado.")
		}
		if err := d.rejectPair(ctx, item.ClientID, item.ID, txID, movID, text); err != nil {
			return err
		}
		// O mesmo par aparece como candidato no resultado vigente da contraparte: a decisão vale para os dois.
		rows, err := d.tx.Query(ctx, `
			UPDATE reconciliation_candidates k
			   SET decision = 'rejected', decided_by = $3, decided_at = now(), decision_notes = $4
			  FROM reconciliation_items i
			 WHERE i.id = k.item_id AND i.active AND k.decision = 'pending'
			   AND ((k.movement_id = $2 AND EXISTS (SELECT 1 FROM reconciliation_item_members x
			                                          WHERE x.item_id = i.id AND x.transaction_id = $1))
			     OR (k.transaction_id = $1 AND EXISTS (SELECT 1 FROM reconciliation_item_members x
			                                             WHERE x.item_id = i.id AND x.movement_id = $2)))
			RETURNING k.item_id`, txID, movID, d.user, text)
		if err != nil {
			return fmt.Errorf("gravação da decisão do candidato falhou: %w", err)
		}
		affected, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return fmt.Errorf("gravação da decisão do candidato falhou: %w", err)
		}
		for _, id := range affected {
			touched[id] = true
		}
		if err := d.event(ctx, item.ClientID, item.ID, "candidate_rejected", text, map[string]any{
			"candidate_id": c.id, "transaction_id": txID, "movement_id": movID,
		}); err != nil {
			return err
		}
		if err := d.log(ctx, item.ClientID, item.ID, "reconciliation.candidate_rejected", nil, map[string]any{
			"candidate_id": c.id, "transaction_id": txID, "movement_id": movID, "justification": text,
		}); err != nil {
			return err
		}
	}
	// Resultado que ficou sem nenhum candidato pendente deixa de aguardar revisão: não há o que revisar.
	ordered := make([]uuid.UUID, 0, len(touched))
	for id := range touched {
		ordered = append(ordered, id)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].String() < ordered[j].String() })
	rows, err := d.tx.Query(ctx, `
		UPDATE reconciliation_items i
		   SET status = 'unmatched', reason_code = $2, review_state = 'rejected', reviewed_by = $3, reviewed_at = now(),
		       review_notes = $4, remarks = 'Todas as sugestões do motor foram rejeitadas por revisão humana.'
		 WHERE i.id = ANY($1) AND i.active AND i.status = 'awaiting_review'
		   AND NOT EXISTS (SELECT 1 FROM reconciliation_candidates k WHERE k.item_id = i.id AND k.decision = 'pending')
		RETURNING i.id`, ordered, ReasonCandidatesRejected, d.user, text)
	if err != nil {
		return fmt.Errorf("reclassificação do resultado falhou: %w", err)
	}
	closed, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return fmt.Errorf("reclassificação do resultado falhou: %w", err)
	}
	if len(closed) == 0 {
		return nil
	}
	rows, err = d.tx.Query(ctx, `SELECT transaction_id FROM reconciliation_item_members WHERE item_id = ANY($1) AND transaction_id IS NOT NULL`, closed)
	if err != nil {
		return err
	}
	txIDs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	return syncRecords(ctx, d.tx, item.ClientID, txIDs, nil)
}

// Unmatch desfaz uma associação vigente, automática ou manual, com justificativa. O resultado é
// encerrado e fica no histórico; os pares ficam marcados para o motor não refazê-los por conta própria.
func (s *Service) Unmatch(ctx context.Context, scope db.Scope, itemID uuid.UUID, justification string,
	info RequestInfo) (*ItemDetail, []httpx.FieldError, error) {
	text, fields := cleanJustification(justification)
	if len(fields) > 0 {
		return nil, fields, nil
	}
	return s.decide(ctx, scope, itemID, info, func(ctx context.Context, d *decision, item *Item) (uuid.UUID, error) {
		if !item.Active {
			return uuid.Nil, conflict("reconciliation_item_inactive", "Este resultado já foi encerrado e não aceita decisão.")
		}
		if !twoSided(item) {
			return uuid.Nil, conflict("reconciliation_not_a_match", "Este resultado não associa transação e movimentação: não há o que desassociar.")
		}
		before := itemSnapshot(item)
		txIDs, movIDs := memberIDs(item)
		if err := d.end(ctx, item.ID, EndUnmatched, text, nil); err != nil {
			return uuid.Nil, err
		}
		for _, txID := range txIDs {
			for _, movID := range movIDs {
				if err := d.rejectPair(ctx, item.ClientID, item.ID, txID, movID, text); err != nil {
					return uuid.Nil, err
				}
			}
		}
		if err := d.event(ctx, item.ClientID, item.ID, "unmatched", text, map[string]any{
			"status": item.Status, "origin": item.Origin, "transaction_ids": txIDs, "movement_ids": movIDs,
		}); err != nil {
			return uuid.Nil, err
		}
		if err := syncRecords(ctx, d.tx, item.ClientID, txIDs, movIDs); err != nil {
			return uuid.Nil, err
		}
		after := itemSnapshot(item)
		after["active"], after["justification"] = false, text
		return item.ID, d.log(ctx, item.ClientID, item.ID, "reconciliation.unmatched", before, after)
	})
}

// ManualMatchRequest é o pedido de associação manual: um lado tem exatamente um registro.
type ManualMatchRequest struct {
	TransactionIDs []string
	MovementIDs    []string
	Justification  string
}

func parseIDs(field string, raw []string) ([]uuid.UUID, []httpx.FieldError) {
	if len(raw) == 0 {
		return nil, []httpx.FieldError{{Field: field, Code: "required"}}
	}
	if len(raw) > MaxManualMembers {
		return nil, []httpx.FieldError{{Field: field, Code: "too_many"}}
	}
	seen := map[uuid.UUID]bool{}
	out := make([]uuid.UUID, 0, len(raw))
	for _, value := range raw {
		id, err := uuid.Parse(strings.TrimSpace(value))
		if err != nil {
			return nil, []httpx.FieldError{{Field: field, Code: "invalid_uuid"}}
		}
		if seen[id] {
			return nil, []httpx.FieldError{{Field: field, Code: "duplicated"}}
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

// ManualMatch associa manualmente transações e movimentações (1:1, 1:N ou N:1), com justificativa.
// A decisão é de uma pessoa: nenhuma execução posterior a sobrescreve.
func (s *Service) ManualMatch(ctx context.Context, scope db.Scope, req ManualMatchRequest, info RequestInfo) (*ItemDetail, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("associação manual sem usuário identificado")
	}
	text, fields := cleanJustification(req.Justification)
	txIDs, txFields := parseIDs("transaction_ids", req.TransactionIDs)
	movIDs, movFields := parseIDs("movement_ids", req.MovementIDs)
	fields = append(append(fields, txFields...), movFields...)
	if len(fields) == 0 && len(txIDs) > 1 && len(movIDs) > 1 {
		fields = append(fields, httpx.FieldError{Field: "movement_ids", Code: "many_to_many"})
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}
	ruleset, err := s.currentRuleset(ctx)
	if err != nil {
		return nil, nil, err
	}
	scorer, err := engine.NewScorer(ruleset)
	if err != nil {
		return nil, nil, err
	}

	var detail *ItemDetail
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		d := &decision{s: s, tx: tx, scope: scope, info: info, user: *scope.UserID}
		var clientID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT client_id FROM transactions WHERE id = $1 AND deleted_at IS NULL`, txIDs[0]).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("transaction_ids", "not_found")
		}
		if err != nil {
			return err
		}
		if err := clientLock(ctx, tx, clientID); err != nil {
			return err
		}

		txs := make([]*engine.Transaction, 0, len(txIDs))
		rows, err := tx.Query(ctx, `SELECT `+transactionInputColumns+`
			FROM transactions t LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id
			WHERE t.id = ANY($1) AND t.client_id = $2 AND t.deleted_at IS NULL`, txIDs, clientID)
		if err != nil {
			return err
		}
		byTx := map[uuid.UUID]*engine.Transaction{}
		for rows.Next() {
			t, err := scanTransactionInput(rows)
			if err != nil {
				rows.Close()
				return err
			}
			scorer.PrepareTransaction(&t)
			byTx[t.ID] = &t
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range txIDs {
			t, ok := byTx[id]
			if !ok {
				return invalid("transaction_ids", "not_found")
			}
			txs = append(txs, t)
		}
		movs := make([]*engine.Movement, 0, len(movIDs))
		rows, err = tx.Query(ctx, `SELECT `+movementInputColumns+`
			FROM financial_movements m JOIN financial_accounts fa ON fa.id = m.financial_account_id
			WHERE m.id = ANY($1) AND m.client_id = $2`, movIDs, clientID)
		if err != nil {
			return err
		}
		byMov := map[uuid.UUID]*engine.Movement{}
		for rows.Next() {
			m, err := scanMovementInput(rows)
			if err != nil {
				rows.Close()
				return err
			}
			scorer.PrepareMovement(&m)
			byMov[m.ID] = &m
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range movIDs {
			m, ok := byMov[id]
			if !ok {
				return invalid("movement_ids", "not_found")
			}
			movs = append(movs, m)
		}

		// BR-002: moedas diferentes nunca se correspondem. O sentido também tem de ser o mesmo.
		currency, direction := txs[0].Currency, txs[0].Direction
		for _, t := range txs {
			if t.Currency != currency {
				return invalid("transaction_ids", "currency_mismatch")
			}
			if t.Direction != direction {
				return invalid("transaction_ids", "direction_mismatch")
			}
		}
		for _, m := range movs {
			if m.Currency != currency {
				return invalid("movement_ids", "currency_mismatch")
			}
			if m.Direction != direction {
				return invalid("movement_ids", "direction_mismatch")
			}
		}

		// Registro que já está em uma associação precisa ser desassociado antes: nada é trocado em silêncio.
		current, err := activeItems(ctx, tx, txIDs, movIDs)
		if err != nil {
			return err
		}
		replace := map[uuid.UUID]bool{}
		for _, id := range append(append([]uuid.UUID{}, txIDs...), movIDs...) {
			ref := current[id]
			if ref == nil {
				continue
			}
			if ref.TwoSided {
				return conflict("reconciliation_already_matched",
					"Um dos registros já está associado em outro resultado vigente. Desassocie-o antes de criar a nova associação.")
			}
			replace[ref.ID] = true
		}

		var ev engine.Evaluation
		cardinality := engine.CardinalityOneToOne
		switch {
		case len(txs) == 1 && len(movs) == 1:
			ev = scorer.Pair(txs[0], movs[0])
		case len(txs) == 1:
			cardinality = engine.CardinalityOneToMany
			ev = scorer.Group(txs, movs)
		default:
			cardinality = engine.CardinalityManyToOne
			ev = scorer.Group(txs, movs)
		}
		status := engine.StatusReconciledWithRemarks
		remark := "Associação manual: os critérios e a confiança abaixo são informativos; a decisão é da pessoa que associou."
		if !ev.ValueAgrees {
			status = engine.StatusDivergent
			remark = "Associação manual com valor divergente acima da tolerância (BR-027): a diferença fica registrada."
		}
		txAmounts := make([]string, len(txs))
		for i, t := range txs {
			amount := t.Gross
			if ev.Basis == engine.BasisNet && t.Net != nil {
				amount = *t.Net
			}
			txAmounts[i] = amount.StringFixed(6)
		}
		movAmounts := make([]string, len(movs))
		movTotal := decimal.Zero
		for i, m := range movs {
			movAmounts[i] = m.Amount.StringFixed(6)
			movTotal = movTotal.Add(m.Amount)
		}
		var dateDiff *int32
		if cardinality == engine.CardinalityOneToOne {
			v := int32(ev.DateDiff)
			dateDiff = &v
		}

		newID := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO reconciliation_items (id, client_id, seq, origin, status, match_type, cardinality, reason_code,
			        confidence, criteria, matched_criteria, currency, transaction_amount, movement_amount, amount_basis,
			        amount_difference, date_difference_days, justification, remarks, review_state, reviewed_by, reviewed_at,
			        review_notes, created_by)
			VALUES ($1, $2, 0, 'manual', $3, 'manual', $4, $5, $6::numeric, $7::jsonb, $8, $9, $10::numeric, $11::numeric,
			        $12, $13::numeric, $14, $15, $16, 'approved', $17, now(), $18, $17)`,
			newID, clientID, status, cardinality, ReasonManualMatch, ev.Confidence.StringFixed(4), criteriaJSON(ev.Criteria),
			ev.Matched, currency, ev.Expected.StringFixed(6), movTotal.StringFixed(6), nullableText(ev.Basis),
			ev.Difference.StringFixed(6), dateDiff,
			"Associação manual (BR-029). Justificativa: "+text, remark, d.user, text); err != nil {
			return fmt.Errorf("gravação da associação manual falhou: %w", err)
		}
		replaced := make([]uuid.UUID, 0, len(replace))
		for id := range replace {
			replaced = append(replaced, id)
		}
		sort.Slice(replaced, func(i, j int) bool { return replaced[i].String() < replaced[j].String() })
		for _, id := range replaced {
			if err := d.end(ctx, id, EndReplaced, "Substituído por uma associação manual.", &newID); err != nil {
				return err
			}
			if err := d.event(ctx, clientID, id, "replaced", text, map[string]any{"replaced_by_item_id": newID}); err != nil {
				return err
			}
		}
		if err := d.insertMembers(ctx, clientID, newID, txIDs, txAmounts, movIDs, movAmounts); err != nil {
			return err
		}
		// Uma pessoa está afirmando a correspondência: rejeições anteriores desses pares deixam de valer.
		if _, err := tx.Exec(ctx, `
			UPDATE reconciliation_rejections
			   SET revoked_at = now(), revoked_by = $3, revoke_reason = $4
			 WHERE kind = 'match' AND revoked_at IS NULL AND transaction_id = ANY($1) AND movement_id = ANY($2)`,
			txIDs, movIDs, d.user, "Revogada pela associação manual: "+text); err != nil {
			return fmt.Errorf("revogação das rejeições falhou: %w", err)
		}
		if err := d.event(ctx, clientID, newID, "manual_matched", text, map[string]any{
			"transaction_ids": txIDs, "movement_ids": movIDs, "cardinality": cardinality,
			"amount_difference": ev.Difference.StringFixed(6), "replaced_item_ids": replaced,
		}); err != nil {
			return err
		}
		if err := syncRecords(ctx, tx, clientID, txIDs, movIDs); err != nil {
			return err
		}
		if err := d.log(ctx, clientID, newID, "reconciliation.manual_matched", nil, map[string]any{
			"status": status, "cardinality": cardinality, "transaction_ids": txIDs, "movement_ids": movIDs,
			"amount_difference": ev.Difference.StringFixed(6), "currency": currency, "justification": text,
		}); err != nil {
			return err
		}
		detail, err = itemDetailTx(ctx, tx, newID)
		return err
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	return detail, nil, nil
}
