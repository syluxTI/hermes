package reconciliation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

// marginLimitDays limita o quanto a busca de movimentações se afasta do período por causa de uma
// data de liquidação distante do fato.
const marginLimitDays = 92

// universe é a entrada de uma execução: os registros do período (primários), os de margem e o que
// já está decidido sobre eles.
type universe struct {
	txs          []engine.Transaction
	movs         []engine.Movement
	rejected     map[engine.Pair]bool
	supersede    []uuid.UUID
	preserved    int
	affectedTx   map[uuid.UUID]bool
	affectedMov  map[uuid.UUID]bool
	primaryTx    int
	primaryMov   int
	rejectionLog []string
}

type runRow struct {
	id          uuid.UUID
	clientID    uuid.UUID
	companyID   *uuid.UUID
	accountID   *uuid.UUID
	periodStart string
	periodEnd   string
	status      string
	ruleset     engine.Ruleset
	requestedBy uuid.UUID
	startedAt   *time.Time
}

// Execute roda uma execução enfileirada. É idempotente: execução concluída ou falha não é refeita.
// Tudo o que ela grava — resultados, encerramento dos resultados substituídos, estado das transações,
// vínculo das movimentações, contagens e trilha — acontece em uma única transação.
func (s *Service) Execute(ctx context.Context, runID uuid.UUID) error {
	began := s.now()
	scope := db.UnrestrictedScope(nil)

	var clientID uuid.UUID
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			UPDATE reconciliation_runs
			   SET status = 'running', started_at = COALESCE(started_at, now()), failure_reason = NULL
			 WHERE id = $1 AND status IN ('queued', 'running')
			RETURNING client_id`, runID).Scan(&clientID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reserva da execução %s falhou: %w", runID, err)
	}

	return s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if err := clientLock(ctx, tx, clientID); err != nil {
			return err
		}
		run, err := lockRun(ctx, tx, runID)
		if err != nil {
			return err
		}
		if run.status != RunRunning {
			return nil
		}
		scorer, err := engine.NewScorer(run.ruleset)
		if err != nil {
			return err
		}
		released, err := releaseGone(ctx, tx, run)
		if err != nil {
			return err
		}
		u, err := loadUniverse(ctx, tx, run, scorer)
		if err != nil {
			return err
		}
		result, err := engine.Run(engine.Input{
			Ruleset: run.ruleset, Transactions: u.txs, Movements: u.movs, RejectedPairs: u.rejected,
		})
		if err != nil {
			return err
		}
		counts, err := persist(ctx, tx, run, u, result)
		if err != nil {
			return err
		}
		counts.Superseded += released
		inputHash, resultHash := hashInput(run, u), hashResult(result)
		duration := s.now().Sub(began).Milliseconds()
		if _, err := tx.Exec(ctx, `
			UPDATE reconciliation_runs
			   SET status = 'completed', finished_at = now(), duration_ms = $2, input_hash = $3, result_hash = $4,
			       transaction_count = $5, movement_count = $6, item_count = $7, matched_count = $8,
			       remarks_count = $9, divergent_count = $10, duplicate_count = $11, unmatched_count = $12,
			       awaiting_review_count = $13, critical_count = $14, requires_review_count = $15,
			       preserved_count = $16, superseded_count = $17, failure_reason = NULL
			 WHERE id = $1`,
			run.id, duration, inputHash, resultHash, counts.Transactions, counts.Movements, counts.Items,
			counts.AutoReconciled, counts.ReconciledWithRemarks, counts.Divergent, counts.Duplicate, counts.Unmatched,
			counts.AwaitingReview, counts.CriticalInconsistency, counts.RequiresReview, counts.Preserved,
			counts.Superseded); err != nil {
			return fmt.Errorf("fechamento da execução falhou: %w", err)
		}
		if err := ops.LogTx(ctx, tx, ops.Entry{
			ClientID: &run.clientID, ActorType: "worker", Action: "reconciliation.run_completed",
			EntityType: "reconciliation_run", EntityID: run.id.String(),
			After: map[string]any{
				"engine_version": engine.Version, "ruleset_version": run.ruleset.Version,
				"input_hash": inputHash, "result_hash": resultHash, "counts": counts,
			},
		}); err != nil {
			return err
		}
		if counts.CriticalInconsistency > 0 {
			// BR-030: inconsistência crítica gera notificação imediata, na mesma transação do resultado.
			if err := ops.NotifyTx(ctx, tx, ops.Notification{
				ClientID: &run.clientID, Kind: "reconciliation.critical_inconsistency", Severity: "critical",
				Title: "Inconsistência crítica na conciliação",
				Body: fmt.Sprintf("A execução de %s a %s encontrou %d inconsistência(s) crítica(s) (BR-030). "+
					"Os registros não foram associados automaticamente e aguardam revisão.",
					run.periodStart, run.periodEnd, counts.CriticalInconsistency),
				Link:       "/conciliacao/execucoes/" + run.id.String() + "?status=critical_inconsistency",
				EntityType: "reconciliation_run", EntityID: run.id.String(),
			}); err != nil {
				return err
			}
			if s.mailer != nil {
				if err := s.mailer.EnqueueToClientTx(ctx, tx, run.clientID, "reconciliation.read", notify.Request{
					Template:   "reconciliation.critical",
					EntityType: "reconciliation_run",
					EntityID:   run.id.String(),
					Facts: []notify.Fact{
						{Label: "Inconsistências", Value: strconv.Itoa(counts.CriticalInconsistency), Mono: true},
						{Label: "Período", Value: run.periodStart + " a " + run.periodEnd, Mono: true},
					},
					ActionPath: "/conciliacao/execucoes/" + run.id.String() + "?status=critical_inconsistency",
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// releaseGone encerra os resultados vigentes cuja transação foi excluída ou cancelada depois da
// conciliação. Essas transações não entram mais em nenhuma execução; sem este passo o resultado
// ficaria vigente para sempre e a movimentação do outro lado, presa a um registro que não existe mais.
// Vale também para resultado decidido por uma pessoa: a decisão era sobre um registro que deixou de valer.
func releaseGone(ctx context.Context, tx pgx.Tx, run *runRow) (int, error) {
	rows, err := tx.Query(ctx, `
		UPDATE reconciliation_items i
		   SET active = false, ended_at = now(), end_kind = 'superseded', superseded_by_run_id = $2,
		       end_reason = 'A transação deste resultado foi excluída ou cancelada depois da conciliação.'
		 WHERE i.client_id = $1 AND i.active
		   AND EXISTS (SELECT 1 FROM reconciliation_item_members m JOIN transactions t ON t.id = m.transaction_id
		                WHERE m.item_id = i.id AND (t.deleted_at IS NOT NULL OR t.status = 'canceled'))
		RETURNING i.id`, run.clientID, run.id)
	if err != nil {
		return 0, fmt.Errorf("liberação de resultados de transações excluídas falhou: %w", err)
	}
	ended, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("liberação de resultados de transações excluídas falhou: %w", err)
	}
	if len(ended) == 0 {
		return 0, nil
	}
	rows, err = tx.Query(ctx, `
		UPDATE reconciliation_item_members SET active = false WHERE item_id = ANY($1) AND active
		RETURNING transaction_id, movement_id`, ended)
	if err != nil {
		return 0, fmt.Errorf("liberação de resultados de transações excluídas falhou: %w", err)
	}
	var txIDs, movIDs []uuid.UUID
	for rows.Next() {
		var txID, movID *uuid.UUID
		if err := rows.Scan(&txID, &movID); err != nil {
			rows.Close()
			return 0, err
		}
		if txID != nil {
			txIDs = append(txIDs, *txID)
		}
		if movID != nil {
			movIDs = append(movIDs, *movID)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return len(ended), syncRecords(ctx, tx, run.clientID, txIDs, movIDs)
}

func lockRun(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*runRow, error) {
	var (
		run     runRow
		ruleset string
	)
	err := tx.QueryRow(ctx, `
		SELECT id, client_id, company_id, financial_account_id, period_start::text, period_end::text, status,
		       ruleset::text, requested_by, started_at
		  FROM reconciliation_runs WHERE id = $1 FOR UPDATE`, id).Scan(
		&run.id, &run.clientID, &run.companyID, &run.accountID, &run.periodStart, &run.periodEnd, &run.status,
		&ruleset, &run.requestedBy, &run.startedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(ruleset), &run.ruleset); err != nil {
		return nil, fmt.Errorf("ruleset gravado na execução é ilegível: %w", err)
	}
	return &run, nil
}

func parseDecimal(value *string) (*decimal.Decimal, error) {
	if value == nil {
		return nil, nil
	}
	d, err := decimal.NewFromString(*value)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// externalID devolve o identificador do registro na origem quando ele existe. Linha de arquivo sem
// identificador recebe um hash de conteúdo ("h:..."), que não é identificador de negócio.
func externalID(sourceRecordID string) string {
	if rest, ok := strings.CutPrefix(sourceRecordID, "id:"); ok {
		return rest
	}
	if strings.HasPrefix(sourceRecordID, "h:") {
		return ""
	}
	return sourceRecordID
}

const transactionInputColumns = `t.id, t.company_id, t.financial_account_id, t.source_system, t.source_record_id,
	COALESCE(t.metadata->>'charge_id', ''), COALESCE(t.external_reference, ''), t.direction, t.status,
	t.currency::text, t.gross_amount::text, t.net_amount::text, t.fee_amount::text, t.tax_amount::text,
	t.discount_amount::text, t.occurred_at, t.settled_at, COALESCE(t.counterparty_name, ''),
	COALESCE(t.counterparty_tax_id, ''), t.description, t.installment_number, t.installment_total,
	COALESCE(fa.institution_name, ''), t.source_sequence`

func scanTransactionInput(row pgx.Row) (engine.Transaction, error) {
	var (
		t                             engine.Transaction
		gross                         string
		net, fee, tax, discount       *string
		installmentNumber, instlTotal *int32
	)
	err := row.Scan(&t.ID, &t.CompanyID, &t.AccountID, &t.SourceSystem, &t.SourceRecordID, &t.ChargeID,
		&t.ExternalReference, &t.Direction, &t.Status, &t.Currency, &gross, &net, &fee, &tax, &discount,
		&t.OccurredAt, &t.SettledAt, &t.CounterpartyName, &t.CounterpartyTaxID, &t.Description,
		&installmentNumber, &instlTotal, &t.Institution, &t.SourceSequence)
	if err != nil {
		return t, err
	}
	t.ExternalID = externalID(t.SourceRecordID)
	if t.Gross, err = decimal.NewFromString(gross); err != nil {
		return t, err
	}
	for _, field := range []struct {
		raw *string
		dst **decimal.Decimal
	}{{net, &t.Net}, {fee, &t.Fee}, {tax, &t.Tax}, {discount, &t.Discount}} {
		if *field.dst, err = parseDecimal(field.raw); err != nil {
			return t, err
		}
	}
	if installmentNumber != nil {
		n := int(*installmentNumber)
		t.InstallmentNumber = &n
	}
	if instlTotal != nil {
		n := int(*instlTotal)
		t.InstallmentTotal = &n
	}
	return t, nil
}

const movementInputColumns = `m.id, m.company_id, m.financial_account_id, m.source_system, m.source_record_id,
	COALESCE(m.metadata->>'charge_id', ''), COALESCE(m.metadata->>'external_reference', ''),
	COALESCE(m.document_number, ''), m.direction, m.currency::text, m.amount::text, m.occurred_at,
	COALESCE(m.counterparty_name, ''), COALESCE(m.counterparty_tax_id, ''), m.description,
	COALESCE(fa.institution_name, ''), m.source_sequence`

func scanMovementInput(row pgx.Row) (engine.Movement, error) {
	var (
		m      engine.Movement
		amount string
	)
	err := row.Scan(&m.ID, &m.CompanyID, &m.AccountID, &m.SourceSystem, &m.SourceRecordID, &m.ChargeID,
		&m.ExternalReference, &m.DocumentNumber, &m.Direction, &m.Currency, &amount, &m.OccurredAt,
		&m.CounterpartyName, &m.CounterpartyTaxID, &m.Description, &m.Institution, &m.SourceSequence)
	if err != nil {
		return m, err
	}
	m.ExternalID = externalID(m.SourceRecordID)
	m.Amount, err = decimal.NewFromString(amount)
	return m, err
}

// loadUniverse carrega só a janela da execução: os registros do período e a margem de datas em que
// uma contraparte pode estar. Nunca a base inteira do cliente.
func loadUniverse(ctx context.Context, tx pgx.Tx, run *runRow, scorer *engine.Scorer) (*universe, error) {
	rs := run.ruleset
	start, err := engine.DayOf(run.periodStart)
	if err != nil {
		return nil, err
	}
	end, err := engine.DayOf(run.periodEnd)
	if err != nil {
		return nil, err
	}
	u := &universe{rejected: map[engine.Pair]bool{}, affectedTx: map[uuid.UUID]bool{}, affectedMov: map[uuid.UUID]bool{}}

	wide := max(rs.DateWindowDays, rs.SettlementWindowDays)
	rows, err := tx.Query(ctx, `
		SELECT `+transactionInputColumns+`
		  FROM transactions t LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id
		 WHERE t.client_id = $1 AND t.deleted_at IS NULL AND t.status <> 'canceled'
		   AND ((t.occurred_at >= $2 AND t.occurred_at < $3) OR (t.settled_at >= $4 AND t.settled_at < $5))
		   AND ($6::uuid IS NULL OR t.company_id = $6)
		   AND ($7::uuid IS NULL OR t.financial_account_id = $7 OR t.financial_account_id IS NULL)`,
		run.clientID, scorer.Midnight(start-wide), scorer.Midnight(end+rs.DateWindowDays+1),
		scorer.Midnight(start-rs.SettlementWindowDays), scorer.Midnight(end+rs.SettlementWindowDays+1),
		run.companyID, run.accountID)
	if err != nil {
		return nil, fmt.Errorf("leitura das transações falhou: %w", err)
	}
	movLo, movHi := start-rs.DateWindowDays, end+wide
	for rows.Next() {
		t, err := scanTransactionInput(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("leitura das transações falhou: %w", err)
		}
		day := scorer.Day(t.OccurredAt)
		t.Primary = day >= start && day <= end
		if t.Primary {
			u.primaryTx++
			if t.SettledAt != nil {
				settled := scorer.Day(*t.SettledAt)
				movLo = min(movLo, settled-rs.SettlementWindowDays)
				movHi = max(movHi, settled+rs.SettlementWindowDays)
			}
		}
		u.txs = append(u.txs, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("leitura das transações falhou: %w", err)
	}
	movLo, movHi = max(movLo, start-marginLimitDays), min(movHi, end+marginLimitDays)

	rows, err = tx.Query(ctx, `
		SELECT `+movementInputColumns+`
		  FROM financial_movements m JOIN financial_accounts fa ON fa.id = m.financial_account_id
		 WHERE m.client_id = $1 AND m.occurred_at >= $2 AND m.occurred_at < $3
		   AND ($4::uuid IS NULL OR m.company_id = $4)
		   AND ($5::uuid IS NULL OR m.financial_account_id = $5)`,
		run.clientID, scorer.Midnight(movLo), scorer.Midnight(movHi+1), run.companyID, run.accountID)
	if err != nil {
		return nil, fmt.Errorf("leitura das movimentações falhou: %w", err)
	}
	for rows.Next() {
		m, err := scanMovementInput(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("leitura das movimentações falhou: %w", err)
		}
		day := scorer.Day(m.OccurredAt)
		m.Primary = day >= start && day <= end
		if m.Primary {
			u.primaryMov++
		}
		u.movs = append(u.movs, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("leitura das movimentações falhou: %w", err)
	}

	txIndex := make(map[uuid.UUID]int, len(u.txs))
	txIDs := make([]uuid.UUID, len(u.txs))
	for i := range u.txs {
		txIndex[u.txs[i].ID] = i
		txIDs[i] = u.txs[i].ID
	}
	movIndex := make(map[uuid.UUID]int, len(u.movs))
	movIDs := make([]uuid.UUID, len(u.movs))
	for i := range u.movs {
		movIndex[u.movs[i].ID] = i
		movIDs[i] = u.movs[i].ID
	}

	// Resultados vigentes que tocam o universo, com todos os seus membros (inclusive os de fora dele).
	type member struct {
		tx, mov *uuid.UUID
	}
	type current struct {
		origin, review string
		members        []member
	}
	items := map[uuid.UUID]*current{}
	var order []uuid.UUID
	rows, err = tx.Query(ctx, `
		SELECT x.item_id, x.transaction_id, x.movement_id, i.origin, i.review_state
		  FROM reconciliation_item_members x JOIN reconciliation_items i ON i.id = x.item_id
		 WHERE x.client_id = $1 AND x.active
		   AND x.item_id IN (SELECT y.item_id FROM reconciliation_item_members y
		                      WHERE y.client_id = $1 AND y.active
		                        AND (y.transaction_id = ANY($2) OR y.movement_id = ANY($3)))
		 ORDER BY x.item_id, x.position, x.id`, run.clientID, txIDs, movIDs)
	if err != nil {
		return nil, fmt.Errorf("leitura dos resultados vigentes falhou: %w", err)
	}
	for rows.Next() {
		var (
			itemID         uuid.UUID
			mem            member
			origin, review string
		)
		if err := rows.Scan(&itemID, &mem.tx, &mem.mov, &origin, &review); err != nil {
			rows.Close()
			return nil, err
		}
		item, ok := items[itemID]
		if !ok {
			item = &current{origin: origin, review: review}
			items[itemID] = item
			order = append(order, itemID)
		}
		item.members = append(item.members, mem)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, itemID := range order {
		item := items[itemID]
		// A execução só refaz o que é dela: resultado do motor, sem decisão humana, com todos os
		// registros ao seu alcance e pelo menos um dentro do período. O resto é preservado.
		redo := item.origin == OriginEngine && item.review != ReviewApproved
		anyPrimary := false
		for _, mem := range item.members {
			switch {
			case mem.tx != nil:
				i, inside := txIndex[*mem.tx]
				redo = redo && inside
				anyPrimary = anyPrimary || (inside && u.txs[i].Primary)
			case mem.mov != nil:
				i, inside := movIndex[*mem.mov]
				redo = redo && inside
				anyPrimary = anyPrimary || (inside && u.movs[i].Primary)
			}
		}
		redo = redo && anyPrimary
		if redo {
			u.supersede = append(u.supersede, itemID)
		} else if anyPrimary {
			u.preserved++
		}
		for _, mem := range item.members {
			if mem.tx != nil {
				if i, inside := txIndex[*mem.tx]; inside {
					u.txs[i].Locked = !redo
					if redo {
						u.affectedTx[*mem.tx] = true
					}
				}
			}
			if mem.mov != nil {
				if i, inside := movIndex[*mem.mov]; inside {
					u.movs[i].Locked = !redo
					if redo {
						u.affectedMov[*mem.mov] = true
					}
				}
			}
		}
	}

	rows, err = tx.Query(ctx, `
		SELECT kind, transaction_id, movement_id FROM reconciliation_rejections
		 WHERE client_id = $1 AND revoked_at IS NULL
		   AND (transaction_id = ANY($2) OR movement_id = ANY($3))`, run.clientID, txIDs, movIDs)
	if err != nil {
		return nil, fmt.Errorf("leitura das rejeições falhou: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			kind    string
			txID    *uuid.UUID
			movID   *uuid.UUID
			logLine string
		)
		if err := rows.Scan(&kind, &txID, &movID); err != nil {
			return nil, err
		}
		switch {
		case kind == "match" && txID != nil && movID != nil:
			u.rejected[engine.Pair{TransactionID: *txID, MovementID: *movID}] = true
			logLine = "match|" + txID.String() + "|" + movID.String()
		case kind == "duplicate" && txID != nil:
			if i, ok := txIndex[*txID]; ok {
				u.txs[i].NotDuplicate = true
			}
			logLine = "duplicate|t|" + txID.String()
		case kind == "duplicate" && movID != nil:
			if i, ok := movIndex[*movID]; ok {
				u.movs[i].NotDuplicate = true
			}
			logLine = "duplicate|m|" + movID.String()
		}
		u.rejectionLog = append(u.rejectionLog, logLine)
	}
	return u, rows.Err()
}

func optional(d *decimal.Decimal) string {
	if d == nil {
		return "~"
	}
	return d.StringFixed(6)
}

func optionalTime(t *time.Time) string {
	if t == nil {
		return "~"
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func optionalInt[T int | int64](v *T) string {
	if v == nil {
		return "~"
	}
	return strconv.FormatInt(int64(*v), 10)
}

func line(h hash.Hash, parts ...string) {
	for _, part := range parts {
		// O prefixo de tamanho torna a serialização inequívoca qualquer que seja o conteúdo.
		fmt.Fprintf(h, "%d:%s|", len(part), part)
	}
	h.Write([]byte{'\n'})
}

// hashInput resume tudo o que o motor enxergou: ruleset, escopo, registros e decisões humanas.
// Duas execuções com o mesmo input_hash e a mesma versão têm de ter o mesmo result_hash (BR-015).
func hashInput(run *runRow, u *universe) string {
	h := sha256.New()
	ruleset, _ := json.Marshal(run.ruleset)
	line(h, "hermes.reconciliation.input.v1", engine.Version, string(ruleset), run.clientID.String(),
		fmt.Sprint(run.companyID), fmt.Sprint(run.accountID), run.periodStart, run.periodEnd)
	txs := append([]engine.Transaction(nil), u.txs...)
	sort.Slice(txs, func(i, j int) bool { return txs[i].ID.String() < txs[j].ID.String() })
	for i := range txs {
		t := &txs[i]
		account := "~"
		if t.AccountID != nil {
			account = t.AccountID.String()
		}
		line(h, "t", t.ID.String(), t.CompanyID.String(), account, t.SourceSystem, t.SourceRecordID, t.ChargeID,
			t.ExternalReference, t.Direction, t.Status, t.Currency, t.Gross.StringFixed(6), optional(t.Net),
			optional(t.Fee), optional(t.Tax), optional(t.Discount), t.OccurredAt.UTC().Format(time.RFC3339Nano),
			optionalTime(t.SettledAt), t.CounterpartyName, t.CounterpartyTaxID, t.Description,
			optionalInt(t.InstallmentNumber), optionalInt(t.InstallmentTotal), t.Institution,
			optionalInt(t.SourceSequence), strconv.FormatBool(t.Primary), strconv.FormatBool(t.Locked),
			strconv.FormatBool(t.NotDuplicate))
	}
	movs := append([]engine.Movement(nil), u.movs...)
	sort.Slice(movs, func(i, j int) bool { return movs[i].ID.String() < movs[j].ID.String() })
	for i := range movs {
		m := &movs[i]
		line(h, "m", m.ID.String(), m.CompanyID.String(), m.AccountID.String(), m.SourceSystem, m.SourceRecordID,
			m.ChargeID, m.ExternalReference, m.DocumentNumber, m.Direction, m.Currency, m.Amount.StringFixed(6),
			m.OccurredAt.UTC().Format(time.RFC3339Nano), m.CounterpartyName, m.CounterpartyTaxID, m.Description,
			m.Institution, optionalInt(m.SourceSequence), strconv.FormatBool(m.Primary), strconv.FormatBool(m.Locked),
			strconv.FormatBool(m.NotDuplicate))
	}
	rejections := append([]string(nil), u.rejectionLog...)
	sort.Strings(rejections)
	for _, r := range rejections {
		line(h, "r", r)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func ids(list []uuid.UUID) string {
	out := make([]string, len(list))
	for i, id := range list {
		out[i] = id.String()
	}
	return strings.Join(out, ",")
}

func criteriaJSON(criteria []engine.Criterion) string {
	if criteria == nil {
		criteria = []engine.Criterion{}
	}
	raw, _ := json.Marshal(criteria)
	return string(raw)
}

func evaluationLine(ev *engine.Evaluation) []string {
	return []string{ev.Confidence.StringFixed(4), strconv.FormatBool(ev.ValueAgrees), ev.Basis,
		ev.Difference.StringFixed(6), strconv.Itoa(ev.DateDiff), criteriaJSON(ev.Criteria)}
}

// hashResult resume o conjunto completo de resultados, na ordem determinística do motor.
func hashResult(result engine.Result) string {
	h := sha256.New()
	line(h, "hermes.reconciliation.result.v1", engine.Version)
	for i := range result.Items {
		item := &result.Items[i]
		confidence, difference, dateDiff := "~", "~", "~"
		if item.Confidence != nil {
			confidence = item.Confidence.StringFixed(4)
		}
		if item.AmountDifference != nil {
			difference = item.AmountDifference.StringFixed(6)
		}
		if item.DateDifferenceDays != nil {
			dateDiff = strconv.Itoa(*item.DateDifferenceDays)
		}
		duplicateOf := "~"
		switch {
		case item.DuplicateOfTx != nil:
			duplicateOf = "t:" + item.DuplicateOfTx.String()
		case item.DuplicateOfMov != nil:
			duplicateOf = "m:" + item.DuplicateOfMov.String()
		}
		line(h, "i", item.Status, item.MatchType, item.Cardinality, item.ReasonCode, ids(item.TransactionIDs),
			ids(item.MovementIDs), confidence, item.AmountBasis, difference, dateDiff, duplicateOf,
			criteriaJSON(item.Criteria), item.Justification, item.Remarks)
		for j := range item.Candidates {
			c := &item.Candidates[j]
			target := ""
			if c.TransactionID != nil {
				target = "t:" + c.TransactionID.String()
			} else if c.MovementID != nil {
				target = "m:" + c.MovementID.String()
			}
			line(h, append([]string{"c", target, c.MatchType}, evaluationLine(&c.Evaluation)...)...)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func nullableDecimal(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	v := d.StringFixed(6)
	return &v
}

func nullableText(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func nullableID(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	v := id.String()
	return &v
}

func jsonArray(list []string) string {
	if list == nil {
		list = []string{}
	}
	raw, _ := json.Marshal(list)
	return string(raw)
}

// persist encerra os resultados substituídos, grava os novos e deixa transactions.reconciliation_status
// e financial_movements.transaction_id coerentes com eles — tudo na transação da execução.
func persist(ctx context.Context, tx pgx.Tx, run *runRow, u *universe, result engine.Result) (RunCounts, error) {
	counts := RunCounts{
		Transactions: u.primaryTx, Movements: u.primaryMov, Items: len(result.Items),
		Preserved: u.preserved, Superseded: len(u.supersede),
	}
	if len(u.supersede) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE reconciliation_items
			   SET active = false, ended_at = now(), end_kind = 'superseded', superseded_by_run_id = $2,
			       end_reason = 'Resultado refeito por uma execução posterior da conciliação.'
			 WHERE id = ANY($1) AND active`, u.supersede, run.id); err != nil {
			return counts, fmt.Errorf("encerramento dos resultados substituídos falhou: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE reconciliation_item_members SET active = false WHERE item_id = ANY($1) AND active`,
			u.supersede); err != nil {
			return counts, fmt.Errorf("encerramento dos resultados substituídos falhou: %w", err)
		}
	}

	n := len(result.Items)
	var (
		itemIDs                                      = make([]uuid.UUID, n)
		seqs                                         = make([]int32, n)
		statuses, matchTypes, cardinalities, reasons = make([]string, n), make([]string, n), make([]string, n), make([]string, n)
		confidences                                  = make([]*string, n)
		criteria, matched, currencies                = make([]string, n), make([]string, n), make([]string, n)
		txAmounts, movAmounts, bases, differences    = make([]*string, n), make([]*string, n), make([]*string, n), make([]*string, n)
		dateDiffs                                    = make([]*int32, n)
		justifications                               = make([]string, n)
		remarks, dupTx, dupMov                       = make([]*string, n), make([]*string, n), make([]*string, n)
		reviews                                      = make([]string, n)

		memItem, memTx, memMov []*string
		memSide                []string
		memPos                 []int32
		memAmount              []string

		candItem, candTx, candMov, candBasis []*string
		candRank, candDate                   []int32
		candType, candConf, candCriteria     []string
		candMatched, candDiff                []string
		candAgrees                           []bool
	)
	for i := range result.Items {
		item := &result.Items[i]
		id := uuid.New()
		itemIDs[i], seqs[i] = id, int32(i+1)
		statuses[i], matchTypes[i], cardinalities[i], reasons[i] = item.Status, item.MatchType, item.Cardinality, item.ReasonCode
		if item.Confidence != nil {
			v := item.Confidence.StringFixed(4)
			confidences[i] = &v
		}
		criteria[i], matched[i], currencies[i] = criteriaJSON(item.Criteria), jsonArray(item.Matched), item.Currency
		txAmounts[i], movAmounts[i] = nullableDecimal(item.TransactionAmount), nullableDecimal(item.MovementAmount)
		bases[i], differences[i] = nullableText(item.AmountBasis), nullableDecimal(item.AmountDifference)
		if item.DateDifferenceDays != nil {
			v := int32(*item.DateDifferenceDays)
			dateDiffs[i] = &v
		}
		justifications[i], remarks[i] = item.Justification, nullableText(item.Remarks)
		dupTx[i], dupMov[i] = nullableID(item.DuplicateOfTx), nullableID(item.DuplicateOfMov)
		reviews[i] = ReviewNone
		if item.ReviewPending {
			reviews[i] = ReviewPending
			counts.RequiresReview++
		}
		switch item.Status {
		case engine.StatusAutoReconciled:
			counts.AutoReconciled++
		case engine.StatusReconciledWithRemarks:
			counts.ReconciledWithRemarks++
		case engine.StatusDivergent:
			counts.Divergent++
		case engine.StatusDuplicate:
			counts.Duplicate++
		case engine.StatusUnmatched:
			counts.Unmatched++
		case engine.StatusAwaitingReview:
			counts.AwaitingReview++
		case engine.StatusCriticalInconsistency:
			counts.CriticalInconsistency++
		}
		itemText := id.String()
		for j, txID := range item.TransactionIDs {
			v := txID.String()
			memItem, memSide, memTx, memMov = append(memItem, &itemText), append(memSide, KindTransaction), append(memTx, &v), append(memMov, nil)
			memPos, memAmount = append(memPos, int32(j)), append(memAmount, item.TransactionAmounts[j].StringFixed(6))
			u.affectedTx[txID] = true
		}
		for j, movID := range item.MovementIDs {
			v := movID.String()
			memItem, memSide, memTx, memMov = append(memItem, &itemText), append(memSide, KindMovement), append(memTx, nil), append(memMov, &v)
			memPos, memAmount = append(memPos, int32(j)), append(memAmount, item.MovementAmounts[j].StringFixed(6))
			u.affectedMov[movID] = true
		}
		for j := range item.Candidates {
			c := &item.Candidates[j]
			candItem, candRank = append(candItem, &itemText), append(candRank, int32(j+1))
			candTx, candMov = append(candTx, nullableID(c.TransactionID)), append(candMov, nullableID(c.MovementID))
			candType, candConf = append(candType, c.MatchType), append(candConf, c.Evaluation.Confidence.StringFixed(4))
			candCriteria, candMatched = append(candCriteria, criteriaJSON(c.Evaluation.Criteria)), append(candMatched, jsonArray(c.Evaluation.Matched))
			candAgrees, candBasis = append(candAgrees, c.Evaluation.ValueAgrees), append(candBasis, nullableText(c.Evaluation.Basis))
			candDiff, candDate = append(candDiff, c.Evaluation.Difference.StringFixed(6)), append(candDate, int32(c.Evaluation.DateDiff))
		}
	}

	if n > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO reconciliation_items (id, client_id, run_id, seq, origin, status, match_type, cardinality,
			        reason_code, confidence, criteria, matched_criteria, currency, transaction_amount, movement_amount,
			        amount_basis, amount_difference, date_difference_days, justification, remarks,
			        duplicate_of_transaction_id, duplicate_of_movement_id, review_state)
			SELECT x.id, $1, $2, x.seq, 'engine', x.status, x.match_type, x.cardinality, x.reason_code,
			       x.confidence::numeric, x.criteria::jsonb, ARRAY(SELECT jsonb_array_elements_text(x.matched::jsonb)),
			       x.currency, x.tx_amount::numeric, x.mov_amount::numeric, x.basis, x.difference::numeric, x.date_diff,
			       x.justification, x.remarks, x.dup_tx::uuid, x.dup_mov::uuid, x.review
			  FROM unnest($3::uuid[], $4::int[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
			              $11::text[], $12::text[], $13::text[], $14::text[], $15::text[], $16::text[], $17::int[],
			              $18::text[], $19::text[], $20::text[], $21::text[], $22::text[])
			       AS x(id, seq, status, match_type, cardinality, reason_code, confidence, criteria, matched, currency,
			            tx_amount, mov_amount, basis, difference, date_diff, justification, remarks, dup_tx, dup_mov, review)`,
			run.clientID, run.id, itemIDs, seqs, statuses, matchTypes, cardinalities, reasons, confidences, criteria,
			matched, currencies, txAmounts, movAmounts, bases, differences, dateDiffs, justifications, remarks,
			dupTx, dupMov, reviews); err != nil {
			return counts, fmt.Errorf("gravação dos resultados falhou: %w", err)
		}
	}
	if len(memItem) > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO reconciliation_item_members (client_id, item_id, side, transaction_id, movement_id, position, amount)
			SELECT $1, x.item::uuid, x.side, x.tx::uuid, x.mov::uuid, x.pos, x.amount::numeric
			  FROM unnest($2::text[], $3::text[], $4::text[], $5::text[], $6::int[], $7::text[])
			       AS x(item, side, tx, mov, pos, amount)`,
			run.clientID, memItem, memSide, memTx, memMov, memPos, memAmount); err != nil {
			return counts, fmt.Errorf("gravação dos registros dos resultados falhou: %w", err)
		}
	}
	if len(candItem) > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO reconciliation_candidates (client_id, item_id, rank, transaction_id, movement_id, match_type,
			        confidence, criteria, matched_criteria, value_agrees, amount_basis, amount_difference,
			        date_difference_days)
			SELECT $1, x.item::uuid, x.rank, x.tx::uuid, x.mov::uuid, x.match_type, x.confidence::numeric,
			       x.criteria::jsonb, ARRAY(SELECT jsonb_array_elements_text(x.matched::jsonb)), x.agrees, x.basis,
			       x.difference::numeric, x.date_diff
			  FROM unnest($2::text[], $3::int[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[],
			              $10::bool[], $11::text[], $12::text[], $13::int[])
			       AS x(item, rank, tx, mov, match_type, confidence, criteria, matched, agrees, basis, difference, date_diff)`,
			run.clientID, candItem, candRank, candTx, candMov, candType, candConf, candCriteria, candMatched,
			candAgrees, candBasis, candDiff, candDate); err != nil {
			return counts, fmt.Errorf("gravação dos candidatos falhou: %w", err)
		}
	}

	txIDs := make([]uuid.UUID, 0, len(u.affectedTx))
	for id := range u.affectedTx {
		txIDs = append(txIDs, id)
	}
	movIDs := make([]uuid.UUID, 0, len(u.affectedMov))
	for id := range u.affectedMov {
		movIDs = append(movIDs, id)
	}
	return counts, syncRecords(ctx, tx, run.clientID, txIDs, movIDs)
}

// syncRecords deixa o núcleo financeiro coerente com os resultados vigentes dos registros informados:
// a transação recebe o estado do seu resultado vigente (ou "unreconciled" se não há nenhum) e a
// movimentação aponta para a transação quando o seu resultado vigente tem exatamente uma.
func syncRecords(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, txIDs, movIDs []uuid.UUID) error {
	if len(txIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE transactions t SET reconciliation_status = s.status
			  FROM (SELECT u.id, COALESCE(i.status, 'unreconciled') AS status
			          FROM unnest($2::uuid[]) AS u(id)
			          LEFT JOIN reconciliation_item_members x ON x.transaction_id = u.id AND x.active
			          LEFT JOIN reconciliation_items i ON i.id = x.item_id) s
			 WHERE t.id = s.id AND t.client_id = $1 AND t.reconciliation_status <> s.status`, clientID, txIDs); err != nil {
			return fmt.Errorf("atualização do estado de conciliação das transações falhou: %w", err)
		}
	}
	if len(movIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE financial_movements m SET transaction_id = s.transaction_id
			  FROM (SELECT u.id,
			               (SELECT CASE WHEN count(*) = 1 THEN (array_agg(y.transaction_id))[1] END
			                  FROM reconciliation_item_members x
			                  JOIN reconciliation_item_members y ON y.item_id = x.item_id AND y.transaction_id IS NOT NULL
			                 WHERE x.movement_id = u.id AND x.active) AS transaction_id
			          FROM unnest($2::uuid[]) AS u(id)) s
			 WHERE m.id = s.id AND m.client_id = $1 AND m.transaction_id IS DISTINCT FROM s.transaction_id`,
			clientID, movIDs); err != nil {
			return fmt.Errorf("atualização do vínculo das movimentações falhou: %w", err)
		}
	}
	return nil
}
