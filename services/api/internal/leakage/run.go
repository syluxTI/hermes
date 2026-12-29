package leakage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// clientLock serializa execuções e decisões sobre os achados de vazamento do mesmo cliente.
func clientLock(ctx context.Context, tx pgx.Tx, clientID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('hermes.leakage:' || $1::text, 0))`, clientID.String())
	return err
}

type runRow struct {
	id        uuid.UUID
	clientID  uuid.UUID
	companyID *uuid.UUID
	start     string
	end       string
	status    string
	rs        Ruleset
}

type existingFinding struct {
	id        uuid.UUID
	companyID uuid.UUID
	detector  string
	factKey   string
	stage     string
	amount    *decimal.Decimal
	currency  string
	estimate  bool
	rationale string
	recurring bool
	touched   bool
	cleared   bool
	day       string
	records   string
}

func recordKeys(txIDs, movIDs []uuid.UUID) []string {
	keys := make([]string, 0, len(txIDs)+len(movIDs))
	for _, id := range txIDs {
		keys = append(keys, "tx:"+id.String())
	}
	for _, id := range movIDs {
		keys = append(keys, "mov:"+id.String())
	}
	sort.Strings(keys)
	return keys
}

func amountString(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

func sameAmount(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func event(ctx context.Context, tx pgx.Tx, clientID, findingID uuid.UUID, eventType string, from, to *string,
	justification string, details any, actor *uuid.UUID, actorType string) error {
	raw := []byte("{}")
	if details != nil {
		var err error
		if raw, err = json.Marshal(details); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO leakage_events (client_id, finding_id, event_type, from_stage, to_stage, justification, details, actor_user_id, actor_type)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7::jsonb, $8, $9)`,
		clientID, findingID, eventType, from, to, justification, string(raw), actor, actorType)
	if err != nil {
		return fmt.Errorf("gravação do histórico do achado de vazamento falhou: %w", err)
	}
	return nil
}

func initialStage(c candidate) string {
	if c.estimate {
		return StageEstimated
	}
	return StageIdentified
}

func upsertSignal(ctx context.Context, tx pgx.Tx, clientID, findingID uuid.UUID, c candidate, version string, primary bool) (bool, error) {
	details := []byte("{}")
	if c.details != nil {
		var err error
		if details, err = json.Marshal(c.details); err != nil {
			return false, err
		}
	}
	var inserted bool
	err := tx.QueryRow(ctx, `
		INSERT INTO leakage_signals (client_id, finding_id, detector_key, detector_version, fact_key, is_primary, amount,
		        currency, rationale, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7::numeric, $8, $9, $10::jsonb)
		ON CONFLICT (finding_id, detector_key, fact_key) DO UPDATE
		   SET detector_version = EXCLUDED.detector_version, amount = EXCLUDED.amount, currency = EXCLUDED.currency,
		       rationale = EXCLUDED.rationale, details = EXCLUDED.details, active = true, updated_at = now()
		RETURNING (xmax = 0)`,
		clientID, findingID, c.detector, version, c.factKey, primary, amountString(c.amount), c.currency, c.rationale,
		string(details)).Scan(&inserted)
	return inserted, err
}

// persist grava o resultado dos detectores. Um registro financeiro pertence a no máximo um achado
// vigente: o detector de maior prioridade vira o achado; os demais entram como sinais dele (BR-065).
func persist(ctx context.Context, tx pgx.Tx, run runRow, detectorRuns []DetectorRun, all []candidate) error {
	stats := map[string]*DetectorRun{}
	available := []string{}
	for i := range detectorRuns {
		stats[detectorRuns[i].Key] = &detectorRuns[i]
		if detectorRuns[i].Available {
			available = append(available, detectorRuns[i].Key)
		}
	}
	candidateKeys := map[string]bool{}
	for _, c := range all {
		candidateKeys[c.factKey] = true
	}

	rows, err := tx.Query(ctx, `
		SELECT f.id, f.company_id, f.detector_key, f.fact_key, f.stage, f.amount::text, f.currency, f.amount_is_estimate,
		       f.rationale, f.is_recurring, f.touched_by_human, f.condition_cleared, f.occurred_on::text,
		       coalesce((SELECT string_agg(CASE WHEN r.transaction_id IS NOT NULL THEN 'tx:' || r.transaction_id
		                                        ELSE 'mov:' || r.movement_id END, ',' ORDER BY 1)
		                   FROM leakage_finding_records r WHERE r.finding_id = f.id AND r.active), '')
		  FROM leakage_findings f
		 WHERE f.client_id = $1 AND f.active
		 ORDER BY f.id`, run.clientID)
	if err != nil {
		return err
	}
	existing := map[string]*existingFinding{}
	var ordered []*existingFinding
	for rows.Next() {
		var e existingFinding
		var amount *string
		if err := rows.Scan(&e.id, &e.companyID, &e.detector, &e.factKey, &e.stage, &amount, &e.currency, &e.estimate,
			&e.rationale, &e.recurring, &e.touched, &e.cleared, &e.day, &e.records); err != nil {
			rows.Close()
			return err
		}
		if amount != nil {
			v := dec(*amount)
			e.amount = &v
		}
		existing[e.factKey] = &e
		ordered = append(ordered, &e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// 1) O que deixou de existir sai antes, para liberar os registros que ocupava.
	inScope := func(e *existingFinding) bool {
		st := stats[e.detector]
		if st == nil || !st.Available || e.day < run.start || e.day > run.end {
			return false
		}
		if run.companyID != nil && e.companyID != *run.companyID {
			return false
		}
		if e.detector == "recurring_tariff" && !strings.HasSuffix(e.factKey, ":"+run.start+":"+run.end) {
			return false
		}
		return true
	}
	claims := map[string]uuid.UUID{}
	for _, e := range ordered {
		if candidateKeys[e.factKey] || !inScope(e) {
			for _, key := range strings.Split(e.records, ",") {
				if key != "" {
					claims[key] = e.id
				}
			}
			continue
		}
		open := e.stage == StageIdentified || e.stage == StageEstimated
		switch {
		case open && !e.touched:
			// Sem decisão humana: o achado é descartado com o motivo, e o registro fica livre.
			from, to := e.stage, StageDismissed
			if _, err := tx.Exec(ctx, `UPDATE leakage_findings SET stage = 'dismissed', dismiss_kind = 'condition_cleared',
				active = false, condition_cleared = true, stage_changed_at = now(), stage_changed_by = NULL, run_id = $2
				WHERE id = $1`, e.id, run.id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE leakage_finding_records SET active = false WHERE finding_id = $1 AND active`, e.id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE leakage_signals SET active = false, updated_at = now() WHERE finding_id = $1 AND active`, e.id); err != nil {
				return err
			}
			if err := event(ctx, tx, run.clientID, e.id, "condition_cleared", &from, &to,
				"A condição que gerou o achado não existe mais nos dados.", map[string]any{"run_id": run.id}, nil, "worker"); err != nil {
				return err
			}
			stats[e.detector].Cleared++
		default:
			// Com decisão humana, ou já encerrado: nada muda sozinho. Só fica sinalizado.
			for _, key := range strings.Split(e.records, ",") {
				if key != "" {
					claims[key] = e.id
				}
			}
			if e.cleared || e.stage == StageDismissed || e.stage == StageRecovered {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE leakage_findings SET condition_cleared = true WHERE id = $1`, e.id); err != nil {
				return err
			}
			if err := event(ctx, tx, run.clientID, e.id, "condition_cleared", nil, nil,
				"A condição que gerou o achado não existe mais nos dados. O achado tem decisão humana e foi mantido: reavalie.",
				map[string]any{"run_id": run.id}, nil, "worker"); err != nil {
				return err
			}
			stats[e.detector].Cleared++
		}
	}

	// 2) Candidatos, na ordem de prioridade dos detectores.
	for _, c := range all {
		st := stats[c.detector]
		version := st.Version
		keys := recordKeys(c.txIDs, c.movIDs)
		recordsText := strings.Join(keys, ",")

		if e := existing[c.factKey]; e != nil {
			var prevAmount *string
			var prevCurrency string
			hadSignal := true
			if err := tx.QueryRow(ctx, `SELECT amount::text, currency FROM leakage_signals
				WHERE finding_id = $1 AND detector_key = $2 AND fact_key = $3`, e.id, c.detector, c.factKey).Scan(&prevAmount, &prevCurrency); err != nil {
				if !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				hadSignal = false
			}
			var prev *decimal.Decimal
			if prevAmount != nil {
				v := dec(*prevAmount)
				prev = &v
			}
			signalChanged := hadSignal && (!sameAmount(prev, c.amount) || prevCurrency != c.currency)
			if _, err := upsertSignal(ctx, tx, run.clientID, e.id, c, version, true); err != nil {
				return err
			}
			// Registros novos do mesmo fato passam a pertencer ao achado, se ninguém os ocupa.
			for _, key := range keys {
				if owner, taken := claims[key]; taken && owner != e.id {
					continue
				}
				if _, taken := claims[key]; !taken {
					if err := claimRecord(ctx, tx, run.clientID, e.id, key); err != nil {
						return err
					}
					claims[key] = e.id
				}
			}
			changed := !sameAmount(e.amount, c.amount) || e.currency != c.currency || e.estimate != c.estimate ||
				e.rationale != c.rationale || e.records != recordsText || e.recurring != c.recurring
			if !changed && !e.cleared {
				st.Unchanged++
				continue
			}
			open := e.stage == StageIdentified || e.stage == StageEstimated
			if open && !e.touched {
				from, to := e.stage, initialStage(c)
				if _, err := tx.Exec(ctx, `
					UPDATE leakage_findings
					   SET amount = $2::numeric, currency = $3, amount_is_estimate = $4, estimation_method = $5, rationale = $6,
					       confidence = $7::numeric, is_recurring = $8, transaction_ids = $9, movement_ids = $10, stage = $11,
					       stage_changed_at = CASE WHEN stage = $11 THEN stage_changed_at ELSE now() END,
					       detector_version = $12, run_id = $13, condition_cleared = false
					 WHERE id = $1`, e.id, amountString(c.amount), c.currency, c.estimate, nullable(c.method), c.rationale,
					c.confidence, c.recurring, idsOrEmpty(c.txIDs), idsOrEmpty(c.movIDs), to, version, run.id); err != nil {
					return fmt.Errorf("atualização do achado de vazamento falhou: %w", err)
				}
				if _, err := tx.Exec(ctx, `UPDATE leakage_finding_records SET active = false
					WHERE finding_id = $1 AND active
					  AND NOT (coalesce('tx:' || transaction_id::text, 'mov:' || movement_id::text) = ANY($2::text[]))`, e.id, keys); err != nil {
					return err
				}
				for _, key := range strings.Split(e.records, ",") {
					if key != "" && claims[key] == e.id && !contains(keys, key) {
						delete(claims, key)
					}
				}
				if err := event(ctx, tx, run.clientID, e.id, "updated", &from, &to, "",
					map[string]any{"run_id": run.id, "previous_amount": amountString(e.amount), "amount": amountString(c.amount),
						"previous_currency": e.currency, "currency": c.currency}, nil, "worker"); err != nil {
					return err
				}
				st.Updated++
				continue
			}
			// Achado com decisão humana: o valor decidido não muda; o novo valor detectado fica no sinal e no histórico.
			if _, err := tx.Exec(ctx, `UPDATE leakage_findings SET condition_cleared = false WHERE id = $1 AND condition_cleared`, e.id); err != nil {
				return err
			}
			if signalChanged {
				if err := event(ctx, tx, run.clientID, e.id, "updated", nil, nil, "",
					map[string]any{"run_id": run.id, "kept_amount": amountString(e.amount), "detected_amount": amountString(c.amount),
						"note": "O achado tem decisão humana: o valor não foi alterado. O valor detectado agora está no sinal."},
					nil, "worker"); err != nil {
					return err
				}
			}
			st.Unchanged++
			continue
		}

		var owner *uuid.UUID
		for _, key := range keys {
			if id, taken := claims[key]; taken {
				owner = &id
				break
			}
		}
		if owner != nil {
			inserted, err := upsertSignal(ctx, tx, run.clientID, *owner, c, version, false)
			if err != nil {
				return err
			}
			if inserted {
				if err := event(ctx, tx, run.clientID, *owner, "signal_added", nil, nil, "",
					map[string]any{"run_id": run.id, "detector_key": c.detector, "fact_key": c.factKey,
						"amount": amountString(c.amount), "currency": c.currency}, nil, "worker"); err != nil {
					return err
				}
			}
			st.Merged++
			continue
		}

		id := uuid.New()
		stage := initialStage(c)
		if _, err := tx.Exec(ctx, `
			INSERT INTO leakage_findings (id, client_id, company_id, run_id, detector_key, detector_version, fact_key,
			        transaction_ids, movement_ids, occurred_on, stage, amount, currency, amount_is_estimate,
			        estimation_method, confidence, rationale, is_recurring, audit_finding_id, audit_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::date, $11, $12::numeric, $13, $14, $15, $16::numeric, $17, $18, $19, $20)`,
			id, run.clientID, c.companyID, run.id, c.detector, version, c.factKey, idsOrEmpty(c.txIDs), idsOrEmpty(c.movIDs),
			c.occurredOn, stage, amountString(c.amount), c.currency, c.estimate, nullable(c.method), c.confidence, c.rationale,
			c.recurring, c.findingID, c.auditID); err != nil {
			return fmt.Errorf("gravação do achado de vazamento falhou: %w", err)
		}
		for _, key := range keys {
			if err := claimRecord(ctx, tx, run.clientID, id, key); err != nil {
				return err
			}
			claims[key] = id
		}
		if _, err := upsertSignal(ctx, tx, run.clientID, id, c, version, true); err != nil {
			return err
		}
		if err := event(ctx, tx, run.clientID, id, "detected", nil, &stage, "",
			map[string]any{"run_id": run.id, "detector_key": c.detector, "amount": amountString(c.amount), "currency": c.currency,
				"amount_is_estimate": c.estimate}, nil, "worker"); err != nil {
			return err
		}
		st.Created++
	}

	// 3) Sinais secundários que os detectores disponíveis não apontam mais deixam de valer.
	keys := make([]string, 0, len(candidateKeys))
	for key := range candidateKeys {
		keys = append(keys, key)
	}
	_, err = tx.Exec(ctx, `
		UPDATE leakage_signals s SET active = false, updated_at = now()
		  FROM leakage_findings f
		 WHERE f.id = s.finding_id AND f.client_id = $1 AND f.active AND s.active AND NOT s.is_primary
		   AND s.detector_key = ANY($2::text[]) AND NOT (s.fact_key = ANY($3::text[]))
		   AND f.occurred_on BETWEEN $4::date AND $5::date AND ($6::uuid IS NULL OR f.company_id = $6)`,
		run.clientID, available, keys, run.start, run.end, run.companyID)
	return err
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func nullable(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}

func idsOrEmpty(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

func claimRecord(ctx context.Context, tx pgx.Tx, clientID, findingID uuid.UUID, key string) error {
	kind, raw, _ := strings.Cut(key, ":")
	id, err := uuid.Parse(raw)
	if err != nil {
		return err
	}
	var txID, movID *uuid.UUID
	if kind == "tx" {
		txID = &id
	} else {
		movID = &id
	}
	_, err = tx.Exec(ctx, `INSERT INTO leakage_finding_records (client_id, finding_id, transaction_id, movement_id)
		VALUES ($1, $2, $3, $4)`, clientID, findingID, txID, movID)
	if err != nil {
		return fmt.Errorf("vínculo do registro ao achado de vazamento falhou: %w", err)
	}
	return nil
}

func hashCandidates(detectorRuns []DetectorRun, all []candidate) string {
	lines := make([]string, 0, len(all)+len(detectorRuns))
	for _, d := range detectorRuns {
		lines = append(lines, fmt.Sprintf("d|%s|%s|%t", d.Key, d.Version, d.Available))
	}
	for _, c := range all {
		amount := "null"
		if c.amount != nil {
			amount = c.amount.String()
		}
		lines = append(lines, fmt.Sprintf("c|%s|%s|%s|%s|%t|%s", c.detector, c.factKey, amount, c.currency, c.estimate,
			strings.Join(recordKeys(c.txIDs, c.movIDs), ",")))
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func lockRun(ctx context.Context, tx pgx.Tx, id uuid.UUID) (runRow, error) {
	var r runRow
	var ruleset string
	err := tx.QueryRow(ctx, `SELECT id, client_id, company_id, period_start::text, period_end::text, status, ruleset::text
		FROM leakage_runs WHERE id = $1 FOR UPDATE`, id).Scan(&r.id, &r.clientID, &r.companyID, &r.start, &r.end, &r.status, &ruleset)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(ruleset), &r.rs); err != nil {
		return r, fmt.Errorf("ruleset da execução %s ilegível: %w", id, err)
	}
	if r.rs.Timezone == "" {
		r.rs.Timezone = txfilter.InstanceTimezone
	}
	return r, nil
}

// Execute roda os detectores de uma execução enfileirada, com os parâmetros congelados nela. Tudo é
// gravado em uma única transação; reexecutar com os mesmos dados não cria nem altera achado.
func (s *Service) Execute(ctx context.Context, runID uuid.UUID) error {
	scope := db.UnrestrictedScope(nil)
	var clientID uuid.UUID
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `UPDATE leakage_runs SET status = 'running', started_at = now(), failure_reason = NULL
			WHERE id = $1 AND status IN ('queued', 'running') RETURNING client_id`, runID).Scan(&clientID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reserva da execução de vazamento %s falhou: %w", runID, err)
	}

	return s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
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
		in := detectInput{clientID: run.clientID, companyID: run.companyID, start: run.start, end: run.end, rs: run.rs}
		detectorRuns := make([]DetectorRun, 0, len(Detectors))
		var all []candidate
		for _, d := range Detectors {
			dr := DetectorRun{Key: d.Key, Version: d.Version}
			ok, reason, err := availability(ctx, tx, d.Requires, run.clientID, run.start, run.end)
			if err != nil {
				return fmt.Errorf("verificação de disponibilidade do detector %s falhou: %w", d.Key, err)
			}
			dr.Available = ok
			if !ok {
				dr.Reason = "indisponível: " + reason
				detectorRuns = append(detectorRuns, dr)
				continue
			}
			found, err := d.detect(ctx, tx, in)
			if err != nil {
				return fmt.Errorf("detector %s falhou: %w", d.Key, err)
			}
			sort.SliceStable(found, func(i, j int) bool { return found[i].factKey < found[j].factKey })
			dr.Candidates = len(found)
			detectorRuns = append(detectorRuns, dr)
			all = append(all, found...)
		}
		if err := persist(ctx, tx, run, detectorRuns, all); err != nil {
			return err
		}
		var created, updated, unchanged, merged, cleared int
		for _, d := range detectorRuns {
			created, updated, unchanged = created+d.Created, updated+d.Updated, unchanged+d.Unchanged
			merged, cleared = merged+d.Merged, cleared+d.Cleared
		}
		detectorsJSON, _ := json.Marshal(detectorRuns)
		hash := hashCandidates(detectorRuns, all)
		if _, err := tx.Exec(ctx, `
			UPDATE leakage_runs SET status = 'completed', detectors = $2::jsonb, created_count = $3, updated_count = $4,
			       unchanged_count = $5, merged_count = $6, cleared_count = $7, result_hash = $8, finished_at = now()
			 WHERE id = $1`, runID, string(detectorsJSON), created, updated, unchanged, merged, cleared, hash); err != nil {
			return fmt.Errorf("fechamento da execução de vazamento falhou: %w", err)
		}
		after := map[string]any{"created": created, "updated": updated, "unchanged": unchanged, "merged": merged,
			"cleared": cleared, "result_hash": hash, "period_start": run.start, "period_end": run.end}
		if err := ops.LogTx(ctx, tx, ops.Entry{ClientID: &clientID, ActorType: "worker", Action: "leakage.run_completed",
			EntityType: "leakage_run", EntityID: runID.String(), After: after}); err != nil {
			return err
		}
		if created+updated+cleared == 0 {
			return nil
		}
		if err := ops.NotifyTx(ctx, tx, ops.Notification{
			ClientID: &clientID, Kind: "leakage.run_completed", Severity: "info",
			Title: "Detecção de vazamento concluída",
			Body: fmt.Sprintf("%d achado(s) novo(s), %d atualizado(s), %d com condição que deixou de existir.",
				created, updated, cleared),
			Link: "/vazamento", EntityType: "leakage_run", EntityID: runID.String(),
		}); err != nil {
			return err
		}
		if s.mailer == nil || created == 0 {
			return nil
		}
		return s.mailer.EnqueueToClientTx(ctx, tx, clientID, "leakage.read", notify.Request{
			Template:   "leakage.detected",
			EntityType: "leakage_run",
			EntityID:   runID.String(),
			Facts: []notify.Fact{
				{Label: "Achados novos", Value: strconv.Itoa(created), Mono: true},
				{Label: "Atualizados", Value: strconv.Itoa(updated), Mono: true},
			},
			ActionPath: "/vazamento",
		})
	})
}

const (
	reasonRetrying  = "Falha temporária ao executar a detecção. A execução será repetida automaticamente; nenhum achado parcial foi gravado."
	reasonExhausted = "A execução falhou repetidas vezes por erro interno e não será repetida. Nenhum achado parcial foi gravado. Execute a detecção de novo; se o problema persistir, acione o suporte."
	reasonTaskGone  = "A execução foi interrompida: a tarefa correspondente falhou em definitivo ou foi cancelada na fila. Nenhum achado parcial foi gravado. Execute a detecção de novo."
)

// HandleJob executa a tarefa leakage.detect.
func (s *Service) HandleJob(ctx context.Context, payload json.RawMessage, attempt, maxAttempts int) error {
	var body struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil
	}
	id, err := uuid.Parse(body.RunID)
	if err != nil {
		return nil
	}
	err = s.Execute(ctx, id)
	if err == nil {
		return nil
	}
	definitive := attempt >= maxAttempts
	reason := reasonRetrying
	if definitive {
		reason = reasonExhausted
	}
	if markErr := s.markFailed(context.WithoutCancel(ctx), id, reason, definitive); markErr != nil {
		return errors.Join(err, markErr)
	}
	return err
}

func (s *Service) markFailed(ctx context.Context, id uuid.UUID, reason string, definitive bool) error {
	status := RunQueued
	if definitive {
		status = RunFailed
	}
	return s.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		var clientID uuid.UUID
		err := tx.QueryRow(ctx, `UPDATE leakage_runs SET status = $2, failure_reason = $3,
			finished_at = CASE WHEN $2 = 'failed' THEN now() ELSE NULL END
			WHERE id = $1 AND status IN ('queued', 'running') RETURNING client_id`, id, status, reason).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || !definitive {
			return err
		}
		return ops.LogTx(ctx, tx, ops.Entry{ClientID: &clientID, ActorType: "worker", Action: "leakage.run_failed",
			EntityType: "leakage_run", EntityID: id.String(), After: map[string]any{"failure_reason": reason}})
	})
}

const stuckGrace = 2 * time.Minute

// ReconcileStuck encerra como falha as execuções cuja tarefa não existe mais em estado executável.
func (s *Service) ReconcileStuck(ctx context.Context) (int, error) {
	return s.reconcileStuck(ctx, nil, stuckGrace)
}

func (s *Service) reconcileStuck(ctx context.Context, only []uuid.UUID, grace time.Duration) (int, error) {
	var ids []uuid.UUID
	err := s.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT r.id FROM leakage_runs r
			 WHERE r.status IN ('queued', 'running')
			   AND r.requested_at <= now() - make_interval(secs => $3)
			   AND ($4::uuid[] IS NULL OR r.id = ANY($4))
			   AND NOT EXISTS (
			       SELECT 1 FROM tasks t
			        WHERE t.queue = $1 AND t.idempotency_key = $2 || r.id::text AND t.status IN ('queued', 'running'))`,
			QueueName, TaskType+":", grace.Seconds(), only)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("busca de execuções de vazamento presas falhou: %w", err)
	}
	for _, id := range ids {
		if err := s.markFailed(ctx, id, reasonTaskGone, true); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}
