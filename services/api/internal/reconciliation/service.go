package reconciliation

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

const (
	defaultLimit = 50
	maxLimit     = 200
)

type Service struct {
	repo     *Repository
	settings Settings
	queue    Queue
	now      func() time.Time
	mailer   notify.Dispatcher
}

func NewService(repo *Repository, settings Settings, queue Queue) *Service {
	return &Service{repo: repo, settings: settings, queue: queue, now: time.Now}
}

// currentRuleset congela pesos e tolerâncias vigentes: os pesos e o piso de candidato são do ruleset
// versionado; tolerâncias, janelas e limiares vêm das configurações da instância (BR-027).
func (s *Service) currentRuleset(ctx context.Context) (engine.Ruleset, error) {
	rs := engine.Ruleset{
		Version:        engine.RulesetVersion,
		Weights:        engine.DefaultWeights(),
		CandidateFloor: engine.CandidateFloorDefault,
		MaxCandidates:  engine.DefaultMaxCandidates,
		Timezone:       txfilter.InstanceTimezone,
	}
	var err error
	if rs.AmountToleranceAbsolute, err = s.settings.Decimal(ctx, settingToleranceAbsolute); err != nil {
		return rs, err
	}
	if rs.AmountToleranceRelative, err = s.settings.Decimal(ctx, settingToleranceRelative); err != nil {
		return rs, err
	}
	if rs.DateWindowDays, err = s.settings.Int(ctx, settingDateWindow); err != nil {
		return rs, err
	}
	if rs.SettlementWindowDays, err = s.settings.Int(ctx, settingSettlementWindow); err != nil {
		return rs, err
	}
	if rs.AutoMatchConfidence, err = s.settings.Decimal(ctx, settingAutoConfidence); err != nil {
		return rs, err
	}
	if rs.ReviewConfidenceFloor, err = s.settings.Decimal(ctx, settingReviewFloor); err != nil {
		return rs, err
	}
	if rs.MaterialDifference, err = s.settings.Decimal(ctx, settingMaterialDifference); err != nil {
		return rs, err
	}
	// O piso de candidato (0,50 de BR-026) nunca fica acima do piso de revisão configurado.
	if rs.CandidateFloor.GreaterThan(rs.ReviewConfidenceFloor) {
		rs.CandidateFloor = rs.ReviewConfidenceFloor
	}
	if _, err := engine.NewScorer(rs); err != nil {
		return rs, fmt.Errorf("configurações de conciliação incoerentes: %w", err)
	}
	return rs, nil
}

// validationError devolve erros de campo de dentro de uma transação, forçando o rollback.
type validationError struct{ fields []httpx.FieldError }

func (e *validationError) Error() string { return "validação falhou" }

func invalid(field, code string) error {
	return &validationError{fields: []httpx.FieldError{{Field: field, Code: code}}}
}

// fieldsOf separa os erros de campo dos demais.
func fieldsOf(err error) ([]httpx.FieldError, error) {
	var v *validationError
	if errors.As(err, &v) {
		return v.fields, nil
	}
	return nil, err
}

func clientLock(ctx context.Context, tx pgx.Tx, clientID uuid.UUID) error {
	// Execução e decisões humanas do mesmo cliente não se intercalam: um registro só pode estar em um
	// resultado vigente, e quem decide tem de ver o estado final de quem chegou antes.
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('hermes.reconciliation:' || $1::text, 0))`,
		clientID.String())
	if err != nil {
		return fmt.Errorf("trava de conciliação do cliente falhou: %w", err)
	}
	return nil
}

// CreateRun valida o pedido, congela o ruleset, grava a execução e a enfileira na mesma transação.
func (s *Service) CreateRun(ctx context.Context, scope db.Scope, req CreateRunRequest, info RequestInfo) (*Run, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("execução de conciliação sem usuário identificado")
	}
	var fields []httpx.FieldError
	parseID := func(field, raw string, required bool) *uuid.UUID {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			if required {
				fields = append(fields, httpx.FieldError{Field: field, Code: "required"})
			}
			return nil
		}
		id, err := uuid.Parse(raw)
		if err != nil {
			fields = append(fields, httpx.FieldError{Field: field, Code: "invalid_uuid"})
			return nil
		}
		return &id
	}
	parseDate := func(field, raw string) *time.Time {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			fields = append(fields, httpx.FieldError{Field: field, Code: "required"})
			return nil
		}
		day, err := time.Parse(time.DateOnly, raw)
		if err != nil {
			fields = append(fields, httpx.FieldError{Field: field, Code: "invalid_date"})
			return nil
		}
		return &day
	}
	clientID := parseID("client_id", req.ClientID, true)
	companyID := parseID("company_id", req.CompanyID, false)
	accountID := parseID("financial_account_id", req.FinancialAccountID, false)
	start := parseDate("period_start", req.PeriodStart)
	end := parseDate("period_end", req.PeriodEnd)
	if start != nil && end != nil {
		switch {
		case end.Before(*start):
			fields = append(fields, httpx.FieldError{Field: "period_end", Code: "before_period_start"})
		case int(end.Sub(*start).Hours()/24)+1 > MaxPeriodDays:
			fields = append(fields, httpx.FieldError{Field: "period_end", Code: "period_too_long"})
		}
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}

	ruleset, err := s.currentRuleset(ctx)
	if err != nil {
		return nil, nil, err
	}
	rulesetJSON, err := json.Marshal(ruleset)
	if err != nil {
		return nil, nil, err
	}
	scopeJSON, _ := json.Marshal(map[string]any{
		"client_id": clientID, "company_id": companyID, "financial_account_id": accountID,
		"period_start": req.PeriodStart, "period_end": req.PeriodEnd,
	})

	var run *Run
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM clients WHERE id = $1 AND deleted_at IS NULL)`,
			*clientID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return invalid("client_id", "not_found")
		}
		if companyID != nil {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM companies WHERE id = $1 AND client_id = $2)`,
				*companyID, *clientID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return invalid("company_id", "not_found")
			}
		}
		if accountID != nil {
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM financial_accounts
				                WHERE id = $1 AND client_id = $2 AND ($3::uuid IS NULL OR company_id = $3))`,
				*accountID, *clientID, companyID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return invalid("financial_account_id", "not_found")
			}
		}
		id := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO reconciliation_runs (id, client_id, company_id, financial_account_id, period_start, period_end,
			        scope, engine_version, ruleset_version, ruleset, requested_by)
			VALUES ($1, $2, $3, $4, $5::date, $6::date, $7::jsonb, $8, $9, $10::jsonb, $11)`,
			id, *clientID, companyID, accountID, req.PeriodStart, req.PeriodEnd, string(scopeJSON),
			engine.Version, ruleset.Version, string(rulesetJSON), *scope.UserID); err != nil {
			return fmt.Errorf("gravação da execução falhou: %w", err)
		}
		if err := ops.LogTx(ctx, tx, ops.Entry{
			ClientID: clientID, ActorUserID: scope.UserID, Action: "reconciliation.run_requested",
			EntityType: "reconciliation_run", EntityID: id.String(),
			After: map[string]any{
				"company_id": companyID, "financial_account_id": accountID,
				"period_start": req.PeriodStart, "period_end": req.PeriodEnd,
				"engine_version": engine.Version, "ruleset_version": ruleset.Version,
			},
			IP: info.IP, UserAgent: info.UserAgent, RequestID: info.RequestID,
		}); err != nil {
			return err
		}
		if _, err := s.queue.EnqueueTx(ctx, tx, QueueName, TaskType, clientID,
			map[string]string{"run_id": id.String()}, TaskType+":"+id.String()); err != nil {
			return fmt.Errorf("enfileiramento da execução falhou: %w", err)
		}
		run, err = getRunTx(ctx, tx, id)
		return err
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	s.queue.Notify(ctx, QueueName)
	return run, nil, nil
}

const runColumns = `r.id, r.client_id, c.legal_name, r.company_id, co.legal_name, r.financial_account_id, fa.display_name,
	r.period_start::text, r.period_end::text, r.engine_version, r.ruleset_version, r.ruleset::text,
	r.input_hash::text, r.result_hash::text, r.status, r.transaction_count, r.movement_count, r.item_count,
	r.matched_count, r.remarks_count, r.divergent_count, r.duplicate_count, r.unmatched_count,
	r.awaiting_review_count, r.critical_count, r.requires_review_count, r.preserved_count, r.superseded_count,
	r.failure_reason, r.requested_by, u.full_name, r.requested_at, r.started_at, r.finished_at, r.duration_ms`

const runFrom = `reconciliation_runs r
	JOIN clients c ON c.id = r.client_id
	JOIN users u ON u.id = r.requested_by
	LEFT JOIN companies co ON co.id = r.company_id
	LEFT JOIN financial_accounts fa ON fa.id = r.financial_account_id`

func scanRun(row pgx.Row) (*Run, error) {
	var (
		run     Run
		ruleset string
		counts  [13]*int
	)
	err := row.Scan(&run.ID, &run.ClientID, &run.ClientName, &run.CompanyID, &run.CompanyName,
		&run.FinancialAccountID, &run.AccountName, &run.PeriodStart, &run.PeriodEnd, &run.EngineVersion,
		&run.RulesetVersion, &ruleset, &run.InputHash, &run.ResultHash, &run.Status,
		&counts[0], &counts[1], &counts[2], &counts[3], &counts[4], &counts[5], &counts[6], &counts[7],
		&counts[8], &counts[9], &counts[10], &counts[11], &counts[12],
		&run.FailureReason, &run.RequestedBy.ID, &run.RequestedBy.FullName, &run.RequestedAt, &run.StartedAt,
		&run.FinishedAt, &run.DurationMs)
	if err != nil {
		return nil, err
	}
	run.Ruleset = json.RawMessage(ruleset)
	if counts[2] != nil {
		value := func(i int) int {
			if counts[i] == nil {
				return 0
			}
			return *counts[i]
		}
		run.Counts = &RunCounts{
			Transactions: value(0), Movements: value(1), Items: value(2), AutoReconciled: value(3),
			ReconciledWithRemarks: value(4), Divergent: value(5), Duplicate: value(6), Unmatched: value(7),
			AwaitingReview: value(8), CriticalInconsistency: value(9), RequiresReview: value(10),
			Preserved: value(11), Superseded: value(12),
		}
	}
	return &run, nil
}

func getRunTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Run, error) {
	run, err := scanRun(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM `+runFrom+` WHERE r.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return run, err
}

func (s *Service) GetRun(ctx context.Context, scope db.Scope, id uuid.UUID) (*Run, error) {
	var run *Run
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		run, err = getRunTx(ctx, tx, id)
		return err
	})
	return run, err
}

type timeCursor struct {
	At  time.Time `json:"t"`
	Seq int       `json:"s"`
	ID  uuid.UUID `json:"id"`
}

func encodeCursor(c timeCursor) string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(value string) (*timeCursor, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return nil, errInvalidCursor
	}
	var cur timeCursor
	if err := json.Unmarshal(raw, &cur); err != nil || cur.At.IsZero() || cur.ID == uuid.Nil {
		return nil, errInvalidCursor
	}
	return &cur, nil
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return defaultLimit
	}
	return min(limit, maxLimit)
}

// args acumula os parâmetros posicionais de uma consulta montada por partes.
type args struct{ values []any }

func (a *args) add(value any) string {
	a.values = append(a.values, value)
	return "$" + strconv.Itoa(len(a.values))
}

func where(conds []string) string {
	if len(conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(conds, " AND ")
}

func (s *Service) ListRuns(ctx context.Context, scope db.Scope, f RunFilter) ([]Run, *httpx.Page, error) {
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, nil, err
	}
	limit := clampLimit(f.Limit)
	var a args
	var conds []string
	if f.ClientID != nil {
		conds = append(conds, "r.client_id = "+a.add(*f.ClientID))
	}
	if f.Status != "" {
		conds = append(conds, "r.status = "+a.add(f.Status))
	}
	if cur != nil {
		conds = append(conds, "(r.requested_at, r.id) < ("+a.add(cur.At)+", "+a.add(cur.ID)+")")
	}
	query := `SELECT ` + runColumns + ` FROM ` + runFrom + where(conds) +
		` ORDER BY r.requested_at DESC, r.id DESC LIMIT ` + a.add(limit+1)

	runs := make([]Run, 0, limit)
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, a.values...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			run, err := scanRun(rows)
			if err != nil {
				return err
			}
			runs = append(runs, *run)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	page := &httpx.Page{}
	if len(runs) > limit {
		runs = runs[:limit]
		last := runs[limit-1]
		page = &httpx.Page{HasMore: true, NextCursor: encodeCursor(timeCursor{At: last.RequestedAt, ID: last.ID})}
	}
	return runs, page, nil
}

const (
	reasonRetrying = "Falha temporária ao executar a conciliação. A execução será repetida automaticamente; " +
		"nenhum resultado parcial foi gravado."
	reasonExhausted = "A execução falhou repetidas vezes por erro interno e não será repetida. Nenhum resultado " +
		"parcial foi gravado. Inicie uma nova execução; se o problema persistir, acione o suporte."
	reasonTaskGone = "A execução foi interrompida: a tarefa correspondente falhou em definitivo ou foi cancelada " +
		"na fila. Nenhum resultado parcial foi gravado. Inicie uma nova execução."
)

// HandleJob executa a tarefa reconciliation.run. Na última tentativa a falha é definitiva para quem
// pediu; o erro continua sendo devolvido para a tarefa ir à fila morta.
func (s *Service) HandleJob(ctx context.Context, payload json.RawMessage, attempt, maxAttempts int) error {
	var body struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil // payload ilegível nunca passará a ser legível: não adianta repetir
	}
	id, err := uuid.Parse(body.RunID)
	if err != nil {
		return nil
	}
	err = s.Execute(ctx, id)
	if err == nil {
		return nil
	}
	reason := reasonRetrying
	if attempt >= maxAttempts {
		reason = reasonExhausted
	}
	if markErr := s.markFailed(context.WithoutCancel(ctx), id, reason, attempt >= maxAttempts); markErr != nil {
		return errors.Join(err, markErr)
	}
	return err
}

// markFailed registra o motivo. Enquanto há nova tentativa a execução volta para a fila; só a falha
// definitiva muda o estado para failed.
func (s *Service) markFailed(ctx context.Context, id uuid.UUID, reason string, definitive bool) error {
	status := RunQueued
	if definitive {
		status = RunFailed
	}
	return s.repo.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		var clientID uuid.UUID
		err := tx.QueryRow(ctx, `
			UPDATE reconciliation_runs
			   SET status = $2, failure_reason = $3, finished_at = CASE WHEN $2 = 'failed' THEN now() END
			 WHERE id = $1 AND status IN ('queued', 'running')
			RETURNING client_id`, id, status, reason).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || !definitive {
			return err
		}
		return ops.LogTx(ctx, tx, ops.Entry{
			ClientID: &clientID, ActorType: "worker", Action: "reconciliation.run_failed",
			EntityType: "reconciliation_run", EntityID: id.String(), After: map[string]any{"failure_reason": reason},
		})
	})
}

// ReconcileStuck encerra como falha as execuções cuja tarefa não existe mais em estado executável
// (fila morta, falha definitiva, cancelamento). Sem isso elas ficariam para sempre em andamento.
func (s *Service) ReconcileStuck(ctx context.Context) (int, error) {
	return s.reconcileStuck(ctx, nil, stuckGrace)
}

// stuckGrace dá tempo de a tarefa recém-enfileirada aparecer para o worker.
const stuckGrace = 2 * time.Minute

// reconcileStuck aceita restringir a busca a algumas execuções (only), para os testes.
func (s *Service) reconcileStuck(ctx context.Context, only []uuid.UUID, grace time.Duration) (int, error) {
	var ids []uuid.UUID
	err := s.repo.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT r.id FROM reconciliation_runs r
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
		return 0, fmt.Errorf("busca de execuções de conciliação presas falhou: %w", err)
	}
	for _, id := range ids {
		if err := s.markFailed(ctx, id, reasonTaskGone, true); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// UseMailer liga o envio de e-mail. Sem ele, o módulo continua notificando só dentro da plataforma.
func (s *Service) UseMailer(m notify.Dispatcher) *Service {
	s.mailer = m
	return s
}
