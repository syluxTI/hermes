package reconciliation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

const (
	// maxLiveCounterparts limita as contrapartes avaliadas na busca de candidatos de um registro.
	maxLiveCounterparts = 2000
	// maxLiveCandidates limita os candidatos devolvidos por essa busca.
	maxLiveCandidates = 20
	// maxHistoryItems limita o histórico de um registro.
	maxHistoryItems = 200
)

const itemColumns = `i.id, i.client_id, c.legal_name, i.run_id, i.seq, i.origin, i.status, i.match_type, i.cardinality,
	i.reason_code, i.confidence::text, i.criteria::text, i.matched_criteria, i.currency::text,
	i.transaction_amount::text, i.movement_amount::text, i.amount_basis, i.amount_difference::text,
	i.date_difference_days, i.justification, i.remarks, i.duplicate_of_transaction_id, i.duplicate_of_movement_id,
	i.review_state, i.reviewed_by, ru.full_name, i.reviewed_at, i.review_notes, i.active, i.ended_at, i.ended_by,
	eu.full_name, i.end_kind, i.end_reason, i.superseded_by_run_id, i.replaced_by_item_id, i.previous_item_id,
	i.created_by, cu.full_name, i.created_at,
	(SELECT count(*) FROM reconciliation_candidates k WHERE k.item_id = i.id)`

const itemFrom = `reconciliation_items i
	JOIN clients c ON c.id = i.client_id
	LEFT JOIN users ru ON ru.id = i.reviewed_by
	LEFT JOIN users eu ON eu.id = i.ended_by
	LEFT JOIN users cu ON cu.id = i.created_by`

func userRef(id *uuid.UUID, name *string) *UserRef {
	if id == nil {
		return nil
	}
	ref := UserRef{ID: *id}
	if name != nil {
		ref.FullName = *name
	}
	return &ref
}

func scanItem(row pgx.Row) (*Item, error) {
	var (
		item                          Item
		criteria                      string
		dateDiff                      *int32
		reviewedBy, endedBy, creator  *uuid.UUID
		reviewer, ender, creatorName  *string
		candidateCount                int64
		transactionAmount, moveAmount *string
	)
	err := row.Scan(&item.ID, &item.ClientID, &item.ClientName, &item.RunID, &item.Seq, &item.Origin, &item.Status,
		&item.MatchType, &item.Cardinality, &item.ReasonCode, &item.Confidence, &criteria, &item.MatchedCriteria,
		&item.Currency, &transactionAmount, &moveAmount, &item.AmountBasis, &item.AmountDifference, &dateDiff,
		&item.Justification, &item.Remarks, &item.DuplicateOfTransactionID, &item.DuplicateOfMovementID,
		&item.ReviewState, &reviewedBy, &reviewer, &item.ReviewedAt, &item.ReviewNotes, &item.Active, &item.EndedAt,
		&endedBy, &ender, &item.EndKind, &item.EndReason, &item.SupersededByRunID, &item.ReplacedByItemID,
		&item.PreviousItemID, &creator, &creatorName, &item.CreatedAt, &candidateCount)
	if err != nil {
		return nil, err
	}
	item.Criteria = json.RawMessage(criteria)
	item.TransactionAmount, item.MovementAmount = transactionAmount, moveAmount
	if item.MatchedCriteria == nil {
		item.MatchedCriteria = []string{}
	}
	if dateDiff != nil {
		v := int(*dateDiff)
		item.DateDifferenceDays = &v
	}
	item.ReviewedBy, item.EndedBy, item.CreatedBy = userRef(reviewedBy, reviewer), userRef(endedBy, ender), userRef(creator, creatorName)
	item.CandidateCount = int(candidateCount)
	item.Transactions, item.Movements = []RecordRef{}, []RecordRef{}
	return &item, nil
}

const transactionRefColumns = `t.id, t.company_id, co.legal_name, t.financial_account_id, fa.display_name,
	fa.institution_name, t.direction, t.currency::text, t.gross_amount::text, t.net_amount::text, t.fee_amount::text,
	t.occurred_at, t.settled_at, t.description, t.counterparty_name, t.counterparty_tax_id, t.source_system,
	t.source_record_id, t.external_reference, NULL::text, t.installment_number, t.installment_total, t.kind, t.status,
	t.reconciliation_status, t.raw_record_id, t.ingestion_id`

const transactionRefFrom = `transactions t JOIN companies co ON co.id = t.company_id
	LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id`

const movementRefColumns = `m.id, m.company_id, co.legal_name, m.financial_account_id, fa.display_name,
	fa.institution_name, m.direction, m.currency::text, m.amount::text, NULL::text, NULL::text,
	m.occurred_at, NULL::timestamptz, m.description, m.counterparty_name, m.counterparty_tax_id, m.source_system,
	m.source_record_id, NULL::text, m.document_number, NULL::int, NULL::int, NULL::text, NULL::text,
	NULL::text, m.raw_record_id, m.ingestion_id`

const movementRefFrom = `financial_movements m JOIN companies co ON co.id = m.company_id
	LEFT JOIN financial_accounts fa ON fa.id = m.financial_account_id`

// refDest devolve os destinos de leitura das colunas de RecordRef, na ordem das constantes acima.
func refDest(ref *RecordRef, number, total **int32) []any {
	return []any{&ref.ID, &ref.CompanyID, &ref.CompanyName, &ref.FinancialAccountID, &ref.AccountName,
		&ref.InstitutionName, &ref.Direction, &ref.Currency, &ref.Amount, &ref.NetAmount, &ref.FeeAmount,
		&ref.OccurredAt, &ref.SettledAt, &ref.Description, &ref.CounterpartyName, &ref.CounterpartyTaxID,
		&ref.SourceSystem, &ref.SourceRecordID, &ref.ExternalReference, &ref.DocumentNumber, number, total,
		&ref.TransactionKind, &ref.Status, &ref.ReconciliationStatus, &ref.RawRecordID, &ref.IngestionID}
}

func finishRef(ref *RecordRef, kind string, number, total *int32) {
	ref.Kind = kind
	if number != nil {
		v := int(*number)
		ref.InstallmentNumber = &v
	}
	if total != nil {
		v := int(*total)
		ref.InstallmentTotal = &v
	}
}

// loadRecords devolve os registros pedidos, por id. O que a RLS não mostra simplesmente não vem.
func loadRecords(ctx context.Context, tx pgx.Tx, kind string, ids []uuid.UUID) (map[uuid.UUID]RecordRef, error) {
	out := make(map[uuid.UUID]RecordRef, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	query := `SELECT ` + transactionRefColumns + ` FROM ` + transactionRefFrom + ` WHERE t.id = ANY($1)`
	if kind == KindMovement {
		query = `SELECT ` + movementRefColumns + ` FROM ` + movementRefFrom + ` WHERE m.id = ANY($1)`
	}
	rows, err := tx.Query(ctx, query, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			ref           RecordRef
			number, total *int32
		)
		if err := rows.Scan(refDest(&ref, &number, &total)...); err != nil {
			return nil, err
		}
		finishRef(&ref, kind, number, total)
		out[ref.ID] = ref
	}
	return out, rows.Err()
}

// attachMembers preenche transactions e movements dos resultados, na ordem em que foram gravados.
func attachMembers(ctx context.Context, tx pgx.Tx, items []*Item) error {
	if len(items) == 0 {
		return nil
	}
	index := make(map[uuid.UUID]*Item, len(items))
	ids := make([]uuid.UUID, len(items))
	for i, item := range items {
		index[item.ID] = item
		ids[i] = item.ID
	}
	for _, side := range []struct{ kind, query string }{
		{KindTransaction, `SELECT x.item_id, x.amount::text, ` + transactionRefColumns + `
			FROM reconciliation_item_members x JOIN ` + transactionRefFrom + ` ON t.id = x.transaction_id
			WHERE x.item_id = ANY($1) ORDER BY x.item_id, x.position, x.id`},
		{KindMovement, `SELECT x.item_id, x.amount::text, ` + movementRefColumns + `
			FROM reconciliation_item_members x JOIN ` + movementRefFrom + ` ON m.id = x.movement_id
			WHERE x.item_id = ANY($1) ORDER BY x.item_id, x.position, x.id`},
	} {
		rows, err := tx.Query(ctx, side.query, ids)
		if err != nil {
			return err
		}
		for rows.Next() {
			var (
				itemID        uuid.UUID
				amount        string
				ref           RecordRef
				number, total *int32
			)
			if err := rows.Scan(append([]any{&itemID, &amount}, refDest(&ref, &number, &total)...)...); err != nil {
				rows.Close()
				return err
			}
			finishRef(&ref, side.kind, number, total)
			ref.MemberAmount = &amount
			if side.kind == KindTransaction {
				index[itemID].Transactions = append(index[itemID].Transactions, ref)
			} else {
				index[itemID].Movements = append(index[itemID].Movements, ref)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// ListItems lista resultados com filtros e cursor. A ordem é estável: mais recentes primeiro e,
// dentro da mesma execução, a ordem determinística do motor.
func (s *Service) ListItems(ctx context.Context, scope db.Scope, f ItemFilter) ([]Item, *httpx.Page, error) {
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, nil, err
	}
	limit := clampLimit(f.Limit)
	var a args
	var conds []string
	if f.ClientID != nil {
		conds = append(conds, "i.client_id = "+a.add(*f.ClientID))
	}
	if f.RunID != nil {
		conds = append(conds, "i.run_id = "+a.add(*f.RunID))
	}
	if len(f.Statuses) > 0 {
		conds = append(conds, "i.status = ANY("+a.add(f.Statuses)+")")
	}
	if f.ReviewState != "" {
		conds = append(conds, "i.review_state = "+a.add(f.ReviewState))
	}
	if f.MatchType != "" {
		conds = append(conds, "i.match_type = "+a.add(f.MatchType))
	}
	if f.Origin != "" {
		conds = append(conds, "i.origin = "+a.add(f.Origin))
	}
	if f.ReasonCode != "" {
		conds = append(conds, "i.reason_code = "+a.add(f.ReasonCode))
	}
	if f.Currency != "" {
		conds = append(conds, "i.currency = "+a.add(f.Currency))
	}
	if f.Active != nil {
		conds = append(conds, "i.active = "+a.add(*f.Active))
	}
	if f.TransactionID != nil {
		conds = append(conds, `EXISTS (SELECT 1 FROM reconciliation_item_members x
			WHERE x.item_id = i.id AND x.transaction_id = `+a.add(*f.TransactionID)+`)`)
	}
	if f.MovementID != nil {
		conds = append(conds, `EXISTS (SELECT 1 FROM reconciliation_item_members x
			WHERE x.item_id = i.id AND x.movement_id = `+a.add(*f.MovementID)+`)`)
	}
	if f.CompanyID != nil {
		p := a.add(*f.CompanyID)
		conds = append(conds, `EXISTS (SELECT 1 FROM reconciliation_item_members x
			LEFT JOIN transactions t ON t.id = x.transaction_id
			LEFT JOIN financial_movements m ON m.id = x.movement_id
			WHERE x.item_id = i.id AND (t.company_id = `+p+` OR m.company_id = `+p+`))`)
	}
	if f.FinancialAccountID != nil {
		p := a.add(*f.FinancialAccountID)
		conds = append(conds, `EXISTS (SELECT 1 FROM reconciliation_item_members x
			LEFT JOIN transactions t ON t.id = x.transaction_id
			LEFT JOIN financial_movements m ON m.id = x.movement_id
			WHERE x.item_id = i.id AND (t.financial_account_id = `+p+` OR m.financial_account_id = `+p+`))`)
	}
	if cur != nil {
		at := a.add(cur.At)
		conds = append(conds, "(i.created_at < "+at+" OR (i.created_at = "+at+" AND (i.seq, i.id) > ("+
			a.add(cur.Seq)+", "+a.add(cur.ID)+")))")
	}
	query := `SELECT ` + itemColumns + ` FROM ` + itemFrom + where(conds) +
		` ORDER BY i.created_at DESC, i.seq, i.id LIMIT ` + a.add(limit+1)

	var found []*Item
	hasMore := false
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, a.values...)
		if err != nil {
			return err
		}
		for rows.Next() {
			item, err := scanItem(rows)
			if err != nil {
				rows.Close()
				return err
			}
			found = append(found, item)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(found) > limit {
			found, hasMore = found[:limit], true
		}
		return attachMembers(ctx, tx, found)
	})
	if err != nil {
		return nil, nil, err
	}
	items := make([]Item, len(found))
	for i, item := range found {
		items[i] = *item
	}
	page := &httpx.Page{}
	if hasMore {
		last := items[len(items)-1]
		page = &httpx.Page{HasMore: true, NextCursor: encodeCursor(timeCursor{At: last.CreatedAt, Seq: last.Seq, ID: last.ID})}
	}
	return items, page, nil
}

func getItemTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Item, error) {
	item, err := scanItem(tx.QueryRow(ctx, `SELECT `+itemColumns+` FROM `+itemFrom+` WHERE i.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return item, attachMembers(ctx, tx, []*Item{item})
}

// activeItems devolve o resultado vigente de cada registro informado.
func activeItems(ctx context.Context, tx pgx.Tx, txIDs, movIDs []uuid.UUID) (map[uuid.UUID]*ActiveItemRef, error) {
	out := map[uuid.UUID]*ActiveItemRef{}
	if len(txIDs) == 0 && len(movIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `
		SELECT COALESCE(x.transaction_id, x.movement_id), i.id, i.status, i.origin, i.review_state,
		       EXISTS (SELECT 1 FROM reconciliation_item_members a WHERE a.item_id = i.id AND a.transaction_id IS NOT NULL)
		       AND EXISTS (SELECT 1 FROM reconciliation_item_members a WHERE a.item_id = i.id AND a.movement_id IS NOT NULL)
		  FROM reconciliation_item_members x JOIN reconciliation_items i ON i.id = x.item_id
		 WHERE x.active AND (x.transaction_id = ANY($1) OR x.movement_id = ANY($2))`, txIDs, movIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			record uuid.UUID
			ref    ActiveItemRef
		)
		if err := rows.Scan(&record, &ref.ID, &ref.Status, &ref.Origin, &ref.ReviewState, &ref.TwoSided); err != nil {
			return nil, err
		}
		out[record] = &ref
	}
	return out, rows.Err()
}

// available: a contraparte está livre, ou só tem um resultado de um lado só que ainda não é decisão
// final (aguardando revisão ou sem correspondência) e pode ser substituído por uma associação.
func available(ref *ActiveItemRef) bool {
	if ref == nil {
		return true
	}
	return !ref.TwoSided && (ref.Status == engine.StatusAwaitingReview || ref.Status == engine.StatusUnmatched)
}

func loadCandidates(ctx context.Context, tx pgx.Tx, item *Item) ([]Candidate, error) {
	rows, err := tx.Query(ctx, `
		SELECT k.id, k.rank, k.transaction_id, k.movement_id, k.match_type, k.confidence::text, k.criteria::text,
		       k.matched_criteria, k.value_agrees, k.amount_basis, k.amount_difference::text, k.date_difference_days,
		       k.decision, k.decided_by, du.full_name, k.decided_at, k.decision_notes
		  FROM reconciliation_candidates k LEFT JOIN users du ON du.id = k.decided_by
		 WHERE k.item_id = $1 ORDER BY k.rank`, item.ID)
	if err != nil {
		return nil, err
	}
	type row struct {
		candidate Candidate
		txID      *uuid.UUID
		movID     *uuid.UUID
	}
	var list []row
	var txIDs, movIDs []uuid.UUID
	for rows.Next() {
		var (
			r         row
			id        uuid.UUID
			criteria  string
			dateDiff  *int32
			decidedBy *uuid.UUID
			decider   *string
		)
		c := &r.candidate
		if err := rows.Scan(&id, &c.Rank, &r.txID, &r.movID, &c.MatchType, &c.Confidence, &criteria,
			&c.MatchedCriteria, &c.ValueAgrees, &c.AmountBasis, &c.AmountDifference, &dateDiff, &c.Decision,
			&decidedBy, &decider, &c.DecidedAt, &c.DecisionNotes); err != nil {
			rows.Close()
			return nil, err
		}
		c.ID = &id
		c.Criteria = json.RawMessage(criteria)
		if c.MatchedCriteria == nil {
			c.MatchedCriteria = []string{}
		}
		if dateDiff != nil {
			v := int(*dateDiff)
			c.DateDifferenceDays = &v
		}
		c.DecidedBy = userRef(decidedBy, decider)
		if r.txID != nil {
			txIDs = append(txIDs, *r.txID)
		} else if r.movID != nil {
			movIDs = append(movIDs, *r.movID)
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(list))
	if len(list) == 0 {
		return out, nil
	}
	txRefs, err := loadRecords(ctx, tx, KindTransaction, txIDs)
	if err != nil {
		return nil, err
	}
	movRefs, err := loadRecords(ctx, tx, KindMovement, movIDs)
	if err != nil {
		return nil, err
	}
	current, err := activeItems(ctx, tx, txIDs, movIDs)
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		c := r.candidate
		var record uuid.UUID
		if r.txID != nil {
			record, c.Record = *r.txID, txRefs[*r.txID]
		} else {
			record, c.Record = *r.movID, movRefs[*r.movID]
		}
		c.ActiveItem = current[record]
		c.Available = c.Decision == "pending" && available(c.ActiveItem)
		c.Rejected = c.Decision == "rejected"
		out = append(out, c)
	}
	return out, nil
}

func loadEvents(ctx context.Context, tx pgx.Tx, itemIDs []uuid.UUID) (map[uuid.UUID][]Event, error) {
	out := map[uuid.UUID][]Event{}
	if len(itemIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `
		SELECT e.id, e.item_id, e.event_type, e.actor_user_id, u.full_name, e.justification, e.details::text, e.created_at
		  FROM reconciliation_events e JOIN users u ON u.id = e.actor_user_id
		 WHERE e.item_id = ANY($1) ORDER BY e.created_at, e.seq`, itemIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			e       Event
			details string
		)
		if err := rows.Scan(&e.ID, &e.ItemID, &e.EventType, &e.Actor.ID, &e.Actor.FullName, &e.Justification,
			&details, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Details = json.RawMessage(details)
		out[e.ItemID] = append(out[e.ItemID], e)
	}
	return out, rows.Err()
}

func itemDetailTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*ItemDetail, error) {
	item, err := getItemTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	detail := &ItemDetail{Item: *item, Events: []Event{}}
	if detail.Candidates, err = loadCandidates(ctx, tx, item); err != nil {
		return nil, err
	}
	events, err := loadEvents(ctx, tx, []uuid.UUID{id})
	if err != nil {
		return nil, err
	}
	if list := events[id]; list != nil {
		detail.Events = list
	}
	return detail, nil
}

// GetItem devolve o resultado com os registros dos dois lados, os candidatos e o histórico.
func (s *Service) GetItem(ctx context.Context, scope db.Scope, id uuid.UUID) (*ItemDetail, error) {
	var detail *ItemDetail
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		detail, err = itemDetailTx(ctx, tx, id)
		return err
	})
	return detail, err
}

func loadRecord(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID) (*RecordRef, error) {
	refs, err := loadRecords(ctx, tx, kind, []uuid.UUID{id})
	if err != nil {
		return nil, err
	}
	ref, ok := refs[id]
	if !ok {
		return nil, ErrNotFound
	}
	return &ref, nil
}

// History devolve todos os resultados em que o registro já esteve, vigentes ou encerrados, com as
// decisões humanas de cada um.
func (s *Service) History(ctx context.Context, scope db.Scope, kind string, id uuid.UUID) (*RecordHistory, error) {
	var history *RecordHistory
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		ref, err := loadRecord(ctx, tx, kind, id)
		if err != nil {
			return err
		}
		column := "transaction_id"
		if kind == KindMovement {
			column = "movement_id"
		}
		rows, err := tx.Query(ctx, `SELECT `+itemColumns+` FROM `+itemFrom+`
			WHERE EXISTS (SELECT 1 FROM reconciliation_item_members x WHERE x.item_id = i.id AND x.`+column+` = $1)
			ORDER BY i.created_at DESC, i.seq, i.id LIMIT $2`, id, maxHistoryItems)
		if err != nil {
			return err
		}
		var found []*Item
		for rows.Next() {
			item, err := scanItem(rows)
			if err != nil {
				rows.Close()
				return err
			}
			found = append(found, item)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if err := attachMembers(ctx, tx, found); err != nil {
			return err
		}
		ids := make([]uuid.UUID, len(found))
		for i, item := range found {
			ids[i] = item.ID
		}
		events, err := loadEvents(ctx, tx, ids)
		if err != nil {
			return err
		}
		history = &RecordHistory{Record: *ref, Items: make([]ItemDetail, 0, len(found))}
		for _, item := range found {
			detail := ItemDetail{Item: *item, Candidates: []Candidate{}, Events: []Event{}}
			if list := events[item.ID]; list != nil {
				detail.Events = list
			}
			history.Items = append(history.Items, detail)
		}
		return nil
	})
	return history, err
}

func candidateOf(ev engine.Evaluation, record RecordRef) Candidate {
	matchType := engine.MatchApproximate
	if ev.Exact {
		matchType = engine.MatchExact
	}
	criteria, _ := json.Marshal(ev.Criteria)
	difference := ev.Difference.StringFixed(6)
	dateDiff := ev.DateDiff
	return Candidate{
		Record: record, MatchType: matchType, Confidence: ev.Confidence.StringFixed(4), Criteria: criteria,
		MatchedCriteria: ev.Matched, ValueAgrees: ev.ValueAgrees, AmountBasis: nullableText(ev.Basis),
		AmountDifference: &difference, DateDifferenceDays: &dateDiff, Decision: "pending",
	}
}

// Candidates avalia agora, com as configurações vigentes, as contrapartes possíveis de um registro:
// mesma moeda, mesmo sentido, dentro da janela de datas. Serve à associação manual; não grava nada.
func (s *Service) Candidates(ctx context.Context, scope db.Scope, kind string, id uuid.UUID) (*RecordCandidates, error) {
	ruleset, err := s.currentRuleset(ctx)
	if err != nil {
		return nil, err
	}
	scorer, err := engine.NewScorer(ruleset)
	if err != nil {
		return nil, err
	}
	rulesetJSON, _ := json.Marshal(ruleset)
	out := &RecordCandidates{EngineVersion: engine.Version, RulesetVersion: ruleset.Version, Ruleset: rulesetJSON,
		Candidates: []Candidate{}}
	wide := max(ruleset.DateWindowDays, ruleset.SettlementWindowDays)

	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		ref, err := loadRecord(ctx, tx, kind, id)
		if err != nil {
			return err
		}
		out.Record = *ref
		type scored struct {
			ev engine.Evaluation
			id uuid.UUID
		}
		var list []scored
		var clientID uuid.UUID
		if kind == KindTransaction {
			var deleted bool
			t, err := scanTransactionInput(tx.QueryRow(ctx, `SELECT `+transactionInputColumns+`
				FROM transactions t LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id WHERE t.id = $1`, id))
			if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT client_id, deleted_at IS NOT NULL FROM transactions WHERE id = $1`, id).
				Scan(&clientID, &deleted); err != nil {
				return err
			}
			if deleted {
				return ErrNotFound
			}
			scorer.PrepareTransaction(&t)
			day := scorer.Day(t.OccurredAt)
			lo, hi := day-ruleset.DateWindowDays, day+wide
			if t.SettledAt != nil {
				settled := scorer.Day(*t.SettledAt)
				lo, hi = min(lo, settled-ruleset.SettlementWindowDays), max(hi, settled+ruleset.SettlementWindowDays)
			}
			rows, err := tx.Query(ctx, `SELECT `+movementInputColumns+`
				FROM financial_movements m JOIN financial_accounts fa ON fa.id = m.financial_account_id
				WHERE m.client_id = $1 AND m.currency = $2 AND m.direction = $3
				  AND m.occurred_at >= $4 AND m.occurred_at < $5
				ORDER BY m.occurred_at, m.id LIMIT $6`,
				clientID, t.Currency, t.Direction, scorer.Midnight(lo), scorer.Midnight(hi+1), maxLiveCounterparts+1)
			if err != nil {
				return err
			}
			defer rows.Close()
			count := 0
			for rows.Next() {
				if count++; count > maxLiveCounterparts {
					out.Truncated = true
					break
				}
				m, err := scanMovementInput(rows)
				if err != nil {
					return err
				}
				scorer.PrepareMovement(&m)
				if ev := scorer.Pair(&t, &m); ev.IdentifierMet || ev.Confidence.GreaterThanOrEqual(ruleset.CandidateFloor) {
					list = append(list, scored{ev: ev, id: m.ID})
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		} else {
			m, err := scanMovementInput(tx.QueryRow(ctx, `SELECT `+movementInputColumns+`
				FROM financial_movements m JOIN financial_accounts fa ON fa.id = m.financial_account_id WHERE m.id = $1`, id))
			if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT client_id FROM financial_movements WHERE id = $1`, id).Scan(&clientID); err != nil {
				return err
			}
			scorer.PrepareMovement(&m)
			day := scorer.Day(m.OccurredAt)
			rows, err := tx.Query(ctx, `SELECT `+transactionInputColumns+`
				FROM transactions t LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id
				WHERE t.client_id = $1 AND t.currency = $2 AND t.direction = $3 AND t.deleted_at IS NULL
				  AND t.status <> 'canceled'
				  AND ((t.occurred_at >= $4 AND t.occurred_at < $5) OR (t.settled_at >= $6 AND t.settled_at < $7))
				ORDER BY t.occurred_at, t.id LIMIT $8`,
				clientID, m.Currency, m.Direction, scorer.Midnight(day-wide), scorer.Midnight(day+ruleset.DateWindowDays+1),
				scorer.Midnight(day-ruleset.SettlementWindowDays), scorer.Midnight(day+ruleset.SettlementWindowDays+1),
				maxLiveCounterparts+1)
			if err != nil {
				return err
			}
			defer rows.Close()
			count := 0
			for rows.Next() {
				if count++; count > maxLiveCounterparts {
					out.Truncated = true
					break
				}
				t, err := scanTransactionInput(rows)
				if err != nil {
					return err
				}
				scorer.PrepareTransaction(&t)
				if ev := scorer.Pair(&t, &m); ev.IdentifierMet || ev.Confidence.GreaterThanOrEqual(ruleset.CandidateFloor) {
					list = append(list, scored{ev: ev, id: t.ID})
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		sort.SliceStable(list, func(i, j int) bool {
			if c := list[i].ev.Confidence.Cmp(list[j].ev.Confidence); c != 0 {
				return c > 0
			}
			di, dj := list[i].ev.DateDiff, list[j].ev.DateDiff
			if di < 0 {
				di = -di
			}
			if dj < 0 {
				dj = -dj
			}
			if di != dj {
				return di < dj
			}
			return list[i].id.String() < list[j].id.String()
		})
		if len(list) > maxLiveCandidates {
			list = list[:maxLiveCandidates]
		}
		counterKind := KindMovement
		if kind == KindMovement {
			counterKind = KindTransaction
		}
		counterIDs := make([]uuid.UUID, len(list))
		for i, c := range list {
			counterIDs[i] = c.id
		}
		refs, err := loadRecords(ctx, tx, counterKind, counterIDs)
		if err != nil {
			return err
		}
		txIDs, movIDs := []uuid.UUID{id}, counterIDs
		if kind == KindMovement {
			txIDs, movIDs = counterIDs, []uuid.UUID{id}
		}
		current, err := activeItems(ctx, tx, txIDs, movIDs)
		if err != nil {
			return err
		}
		out.ActiveItem = current[id]
		rejected, err := rejectedPairs(ctx, tx, txIDs, movIDs)
		if err != nil {
			return err
		}
		for i, c := range list {
			candidate := candidateOf(c.ev, refs[c.id])
			candidate.Rank = i + 1
			candidate.ActiveItem = current[c.id]
			pair := engine.Pair{TransactionID: id, MovementID: c.id}
			if kind == KindMovement {
				pair = engine.Pair{TransactionID: c.id, MovementID: id}
			}
			candidate.Rejected = rejected[pair]
			candidate.Available = available(candidate.ActiveItem)
			out.Candidates = append(out.Candidates, candidate)
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func rejectedPairs(ctx context.Context, tx pgx.Tx, txIDs, movIDs []uuid.UUID) (map[engine.Pair]bool, error) {
	out := map[engine.Pair]bool{}
	rows, err := tx.Query(ctx, `
		SELECT transaction_id, movement_id FROM reconciliation_rejections
		 WHERE kind = 'match' AND revoked_at IS NULL AND transaction_id = ANY($1) AND movement_id = ANY($2)`,
		txIDs, movIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p engine.Pair
		if err := rows.Scan(&p.TransactionID, &p.MovementID); err != nil {
			return nil, err
		}
		out[p] = true
	}
	return out, rows.Err()
}

// Summary devolve as contagens por estado. Cada linha é de uma única moeda; nada é somado entre moedas.
func (s *Service) Summary(ctx context.Context, scope db.Scope, f SummaryFilter) (*Summary, error) {
	out := &Summary{Transactions: []StatusTotal{}, Movements: []StatusTotal{}, Accounts: []AccountTotal{}}
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		build := func(alias string, withDeleted bool) (string, []any) {
			var a args
			var conds []string
			if withDeleted {
				conds = append(conds, alias+".deleted_at IS NULL")
			}
			if f.ClientID != nil {
				conds = append(conds, alias+".client_id = "+a.add(*f.ClientID))
			}
			if f.CompanyID != nil {
				conds = append(conds, alias+".company_id = "+a.add(*f.CompanyID))
			}
			if f.FinancialAccountID != nil {
				conds = append(conds, alias+".financial_account_id = "+a.add(*f.FinancialAccountID))
			}
			if f.From != nil {
				conds = append(conds, alias+".occurred_at >= "+a.add(*f.From))
			}
			if f.To != nil {
				conds = append(conds, alias+".occurred_at < "+a.add(*f.To))
			}
			return where(conds), a.values
		}

		cond, values := build("t", true)
		rows, err := tx.Query(ctx, `
			SELECT t.reconciliation_status, t.currency::text, count(*), sum(t.gross_amount)::text
			  FROM transactions t`+cond+` GROUP BY 1, 2 ORDER BY 1, 2`, values...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var total StatusTotal
			if err := rows.Scan(&total.Status, &total.Currency, &total.Count, &total.Amount); err != nil {
				rows.Close()
				return err
			}
			out.Transactions = append(out.Transactions, total)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		cond, values = build("m", false)
		rows, err = tx.Query(ctx, `
			SELECT m.financial_account_id, fa.display_name, fa.institution_name, COALESCE(i.status, 'unreconciled'),
			       m.currency::text, count(*), sum(m.amount)::text
			  FROM financial_movements m
			  JOIN financial_accounts fa ON fa.id = m.financial_account_id
			  LEFT JOIN reconciliation_item_members x ON x.movement_id = m.id AND x.active
			  LEFT JOIN reconciliation_items i ON i.id = x.item_id`+cond+`
			 GROUP BY 1, 2, 3, 4, 5 ORDER BY 2, 1, 4, 5`, values...)
		if err != nil {
			return err
		}
		byStatus := map[[2]string]int{}
		for rows.Next() {
			var total AccountTotal
			if err := rows.Scan(&total.FinancialAccountID, &total.AccountName, &total.InstitutionName, &total.Status,
				&total.Currency, &total.Count, &total.Amount); err != nil {
				rows.Close()
				return err
			}
			out.Accounts = append(out.Accounts, total)
			key := [2]string{total.Status, total.Currency}
			index, seen := byStatus[key]
			if !seen {
				byStatus[key] = len(out.Movements)
				out.Movements = append(out.Movements, StatusTotal{Status: total.Status, Currency: total.Currency,
					Count: total.Count, Amount: total.Amount})
				continue
			}
			sum, err := addDecimalText(out.Movements[index].Amount, total.Amount)
			if err != nil {
				rows.Close()
				return err
			}
			out.Movements[index].Count += total.Count
			out.Movements[index].Amount = sum
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		sort.SliceStable(out.Movements, func(i, j int) bool {
			if out.Movements[i].Status != out.Movements[j].Status {
				return out.Movements[i].Status < out.Movements[j].Status
			}
			return out.Movements[i].Currency < out.Movements[j].Currency
		})

		var a args
		conds := []string{"i.active", "i.review_state = 'pending'"}
		if f.ClientID != nil {
			conds = append(conds, "i.client_id = "+a.add(*f.ClientID))
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM reconciliation_items i`+where(conds), a.values...).
			Scan(&out.ReviewPending)
	})
	if err != nil {
		return nil, fmt.Errorf("resumo da conciliação falhou: %w", err)
	}
	return out, nil
}
