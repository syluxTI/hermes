package leakage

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
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const (
	defaultLimit         = 50
	maxLimit             = 200
	minJustificationSize = 10
)

type Service struct {
	database *db.DB
	settings Settings
	queue    Queue
	now      func() time.Time
	mailer   notify.Dispatcher
}

func NewService(database *db.DB, settings Settings, queue Queue) *Service {
	return &Service{database: database, settings: settings, queue: queue, now: time.Now}
}

func fieldsOf(err error) ([]httpx.FieldError, error) {
	var v *validationError
	if errors.As(err, &v) {
		return v.fields, nil
	}
	return nil, err
}

func oneOf(value string, accepted []string) bool {
	return contains(accepted, value)
}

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

type timeCursor struct {
	At time.Time `json:"t"`
	ID uuid.UUID `json:"id"`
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

func (s *Service) entry(scope db.Scope, info RequestInfo, clientID uuid.UUID, action, entityType string, entityID uuid.UUID, before, after any) ops.Entry {
	return ops.Entry{ClientID: &clientID, ActorUserID: scope.UserID, Action: action, EntityType: entityType,
		EntityID: entityID.String(), Before: before, After: after, IP: info.IP, UserAgent: info.UserAgent, RequestID: info.RequestID}
}

func (s *Service) currentRuleset(ctx context.Context) (Ruleset, error) {
	grace, err := s.settings.Int(ctx, SettingReceiptGraceDays)
	if err != nil {
		return Ruleset{}, fmt.Errorf("configuração %s ilegível: %w", SettingReceiptGraceDays, err)
	}
	months, err := s.settings.Int(ctx, SettingRecurrenceMinMonths)
	if err != nil {
		return Ruleset{}, fmt.Errorf("configuração %s ilegível: %w", SettingRecurrenceMinMonths, err)
	}
	tolerance, err := s.settings.Decimal(ctx, SettingAmountTolerance)
	if err != nil {
		return Ruleset{}, fmt.Errorf("configuração %s ilegível: %w", SettingAmountTolerance, err)
	}
	if grace < 0 || months < 2 || tolerance.IsNegative() {
		return Ruleset{}, errors.New("configuração de vazamento fora dos limites")
	}
	versions := map[string]string{}
	for _, d := range Detectors {
		versions[d.Key] = d.Version
	}
	return Ruleset{ReceiptGraceDays: grace, RecurrenceMinMonths: months, AmountTolerance: tolerance,
		Timezone: txfilter.InstanceTimezone, AsOf: s.now().In(txfilter.Location()).Format(time.DateOnly),
		DetectorVersions: versions}, nil
}

// ---------------------------------------------------------------------------------------------
// Execuções

const runColumns = `r.id, r.client_id, c.legal_name, r.company_id, co.legal_name, r.period_start::text, r.period_end::text,
	r.engine_version, r.ruleset::text, r.status, r.detectors::text, r.created_count, r.updated_count, r.unchanged_count,
	r.merged_count, r.cleared_count, r.result_hash::text, r.failure_reason, r.requested_by, u.full_name, r.requested_at,
	r.started_at, r.finished_at`

const runFrom = `leakage_runs r JOIN clients c ON c.id = r.client_id JOIN users u ON u.id = r.requested_by
	LEFT JOIN companies co ON co.id = r.company_id`

func scanRun(row pgx.Row) (*Run, error) {
	var r Run
	var ruleset string
	var detectors *string
	err := row.Scan(&r.ID, &r.ClientID, &r.ClientName, &r.CompanyID, &r.CompanyName, &r.PeriodStart, &r.PeriodEnd,
		&r.EngineVersion, &ruleset, &r.Status, &detectors, &r.Created, &r.Updated, &r.Unchanged, &r.Merged, &r.Cleared,
		&r.ResultHash, &r.FailureReason, &r.RequestedBy.ID, &r.RequestedBy.FullName, &r.RequestedAt, &r.StartedAt, &r.FinishedAt)
	if err != nil {
		return nil, err
	}
	r.Ruleset = json.RawMessage(ruleset)
	r.Detectors = json.RawMessage("null")
	if detectors != nil {
		r.Detectors = json.RawMessage(*detectors)
	}
	return &r, nil
}

func (s *Service) GetRun(ctx context.Context, scope db.Scope, id uuid.UUID) (*Run, error) {
	var run *Run
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		run, err = scanRun(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM `+runFrom+` WHERE r.id = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return run, err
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
	query := `SELECT ` + runColumns + ` FROM ` + runFrom + where(conds) + ` ORDER BY r.requested_at DESC, r.id DESC LIMIT ` + a.add(limit+1)
	list := []Run{}
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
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
			list = append(list, *run)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	page := &httpx.Page{}
	if len(list) > limit {
		list = list[:limit]
		last := list[limit-1]
		page = &httpx.Page{HasMore: true, NextCursor: encodeCursor(timeCursor{At: last.RequestedAt, ID: last.ID})}
	}
	return list, page, nil
}

// CreateRun valida o pedido, congela os parâmetros e enfileira a detecção.
func (s *Service) CreateRun(ctx context.Context, scope db.Scope, req CreateRunRequest, info RequestInfo) (*Run, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("execução sem usuário identificado")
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
	parseDay := func(field, raw string) *time.Time {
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
	start, end := parseDay("period_start", req.PeriodStart), parseDay("period_end", req.PeriodEnd)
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
	id := uuid.New()
	var run *Run
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM clients WHERE id = $1 AND deleted_at IS NULL)`, *clientID).Scan(&exists); err != nil {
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
		var busy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM leakage_runs WHERE client_id = $1 AND status IN ('queued', 'running'))`,
			*clientID).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return conflict("run_in_progress", "Já existe uma detecção de vazamento em andamento para este cliente. Aguarde a conclusão.")
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO leakage_runs (id, client_id, company_id, period_start, period_end, engine_version, ruleset, requested_by)
			VALUES ($1, $2, $3, $4::date, $5::date, $6, $7::jsonb, $8)`,
			id, *clientID, companyID, req.PeriodStart, req.PeriodEnd, EngineVersion, string(rulesetJSON), *scope.UserID); err != nil {
			return fmt.Errorf("gravação da execução de vazamento falhou: %w", err)
		}
		if _, err := s.queue.EnqueueTx(ctx, tx, QueueName, TaskType, clientID, map[string]string{"run_id": id.String()},
			TaskType+":"+id.String()); err != nil {
			return fmt.Errorf("enfileiramento da detecção de vazamento falhou: %w", err)
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, *clientID, "leakage.run_requested", "leakage_run", id, nil,
			map[string]any{"company_id": companyID, "period_start": req.PeriodStart, "period_end": req.PeriodEnd,
				"engine_version": EngineVersion})); err != nil {
			return err
		}
		run, err = scanRun(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM `+runFrom+` WHERE r.id = $1`, id))
		return err
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	s.queue.Notify(ctx, QueueName)
	return run, nil, nil
}

// ---------------------------------------------------------------------------------------------
// Achados

const findingColumns = `f.id, f.client_id, c.legal_name, f.company_id, co.legal_name, f.detector_key, f.detector_version,
	f.transaction_ids, f.movement_ids, f.occurred_on::text, f.stage, f.amount::text, f.currency, f.amount_is_estimate,
	f.estimation_method, f.confidence::text, f.rationale, f.is_recurring, f.audit_finding_id, f.audit_id,
	f.condition_cleared, f.dismiss_kind, f.recovered_amount::text, f.recovery_transaction_id, f.recovery_movement_id,
	f.recovery_document_id, f.recovery_dispute_id,
	coalesce((SELECT array_agg(DISTINCT s.detector_key ORDER BY s.detector_key) FROM leakage_signals s
	           WHERE s.finding_id = f.id AND s.active AND NOT s.is_primary), '{}'),
	f.stage_changed_at, f.stage_changed_by, su.full_name, f.detected_at, f.updated_at, f.active`

const findingFrom = `leakage_findings f JOIN clients c ON c.id = f.client_id JOIN companies co ON co.id = f.company_id
	LEFT JOIN users su ON su.id = f.stage_changed_by`

func scanFinding(row pgx.Row) (*Finding, bool, error) {
	var f Finding
	var changedBy *uuid.UUID
	var changedName *string
	var active bool
	err := row.Scan(&f.ID, &f.ClientID, &f.ClientName, &f.CompanyID, &f.CompanyName, &f.DetectorKey, &f.DetectorVersion,
		&f.TransactionIDs, &f.MovementIDs, &f.OccurredOn, &f.Stage, &f.Amount, &f.Currency, &f.AmountIsEstimate,
		&f.EstimationMethod, &f.Confidence, &f.Rationale, &f.IsRecurring, &f.AuditFindingID, &f.AuditID,
		&f.ConditionCleared, &f.DismissKind, &f.RecoveredAmount, &f.RecoveryTransactionID, &f.RecoveryMovementID,
		&f.RecoveryDocumentID, &f.RecoveryDisputeID, &f.CorrelatedDetectors, &f.StageChangedAt, &changedBy, &changedName,
		&f.DetectedAt, &f.UpdatedAt, &active)
	if err != nil {
		return nil, false, err
	}
	if changedBy != nil {
		f.StageChangedBy = &UserRef{ID: *changedBy}
		if changedName != nil {
			f.StageChangedBy.FullName = *changedName
		}
	}
	if f.TransactionIDs == nil {
		f.TransactionIDs = []uuid.UUID{}
	}
	if f.MovementIDs == nil {
		f.MovementIDs = []uuid.UUID{}
	}
	if f.CorrelatedDetectors == nil {
		f.CorrelatedDetectors = []string{}
	}
	return &f, active, nil
}

func filterConds(f Filter, a *args) []string {
	conds := []string{"f.active"}
	if f.ClientID != nil {
		conds = append(conds, "f.client_id = "+a.add(*f.ClientID))
	}
	if f.CompanyID != nil {
		conds = append(conds, "f.company_id = "+a.add(*f.CompanyID))
	}
	if len(f.Stages) > 0 {
		conds = append(conds, "f.stage = ANY("+a.add(f.Stages)+"::text[])")
	}
	if len(f.DetectorKeys) > 0 {
		conds = append(conds, "f.detector_key = ANY("+a.add(f.DetectorKeys)+"::text[])")
	}
	if f.Currency != "" {
		conds = append(conds, "f.currency = "+a.add(f.Currency))
	}
	if f.IsRecurring != nil {
		conds = append(conds, "f.is_recurring = "+a.add(*f.IsRecurring))
	}
	if f.Estimated != nil {
		conds = append(conds, "f.amount_is_estimate = "+a.add(*f.Estimated))
	}
	if f.AuditFindingID != nil {
		conds = append(conds, "f.audit_finding_id = "+a.add(*f.AuditFindingID))
	}
	if f.DateFrom != nil {
		conds = append(conds, "f.occurred_on >= "+a.add(*f.DateFrom)+"::date")
	}
	if f.DateTo != nil {
		conds = append(conds, "f.occurred_on <= "+a.add(*f.DateTo)+"::date")
	}
	return conds
}

func (s *Service) ListFindings(ctx context.Context, scope db.Scope, f Filter) ([]Finding, *httpx.Page, error) {
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, nil, err
	}
	limit := clampLimit(f.Limit)
	var a args
	conds := filterConds(f, &a)
	if cur != nil {
		conds = append(conds, "(f.detected_at, f.id) < ("+a.add(cur.At)+", "+a.add(cur.ID)+")")
	}
	query := `SELECT ` + findingColumns + ` FROM ` + findingFrom + where(conds) +
		` ORDER BY f.detected_at DESC, f.id DESC LIMIT ` + a.add(limit+1)
	list := []Finding{}
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, a.values...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			item, _, err := scanFinding(rows)
			if err != nil {
				return err
			}
			list = append(list, *item)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	page := &httpx.Page{}
	if len(list) > limit {
		list = list[:limit]
		last := list[limit-1]
		page = &httpx.Page{HasMore: true, NextCursor: encodeCursor(timeCursor{At: last.DetectedAt, ID: last.ID})}
	}
	return list, page, nil
}

func getFindingTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Finding, bool, error) {
	f, active, err := scanFinding(tx.QueryRow(ctx, `SELECT `+findingColumns+` FROM `+findingFrom+` WHERE f.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, ErrNotFound
	}
	return f, active, err
}

// inLiveDispute diz se o achado de auditoria ligado a este achado integra uma contestação em andamento.
func inLiveDispute(ctx context.Context, tx pgx.Tx, f *Finding) (bool, error) {
	if f.AuditFindingID == nil {
		return false, nil
	}
	var live bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM dispute_findings df JOIN disputes d ON d.id = df.dispute_id
		WHERE df.audit_finding_id = $1 AND df.active AND d.status <> 'closed')`, *f.AuditFindingID).Scan(&live)
	return live, err
}

func detailTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*FindingDetail, error) {
	f, active, err := getFindingTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	d := &FindingDetail{Finding: *f, Signals: []Signal{}, Events: []Event{}, Transitions: []Transition{}}
	rows, err := tx.Query(ctx, `SELECT id, detector_key, detector_version, is_primary, amount::text, currency, rationale,
		details::text, active, detected_at FROM leakage_signals WHERE finding_id = $1 ORDER BY is_primary DESC, detector_key, fact_key`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sig Signal
		var details string
		if err := rows.Scan(&sig.ID, &sig.DetectorKey, &sig.DetectorVersion, &sig.IsPrimary, &sig.Amount, &sig.Currency,
			&sig.Rationale, &details, &sig.Active, &sig.DetectedAt); err != nil {
			rows.Close()
			return nil, err
		}
		sig.Details = json.RawMessage(details)
		d.Signals = append(d.Signals, sig)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `SELECT e.id, e.event_type, e.from_stage, e.to_stage, e.justification, e.details::text,
		e.actor_user_id, u.full_name, e.actor_type, e.created_at
		FROM leakage_events e LEFT JOIN users u ON u.id = e.actor_user_id
		WHERE e.finding_id = $1 ORDER BY e.created_at, e.seq`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var ev Event
		var details string
		var actor *uuid.UUID
		var name *string
		if err := rows.Scan(&ev.ID, &ev.EventType, &ev.FromStage, &ev.ToStage, &ev.Justification, &details, &actor, &name,
			&ev.ActorType, &ev.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		ev.Details = json.RawMessage(details)
		if actor != nil {
			ev.Actor = &UserRef{ID: *actor}
			if name != nil {
				ev.Actor.FullName = *name
			}
		}
		d.Events = append(d.Events, ev)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if active {
		live, err := inLiveDispute(ctx, tx, f)
		if err != nil {
			return nil, err
		}
		d.Transitions = transitionsOf(f, live)
	}
	return d, nil
}

func (s *Service) GetFinding(ctx context.Context, scope db.Scope, id uuid.UUID) (*FindingDetail, error) {
	var d *FindingDetail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		d, err = detailTx(ctx, tx, id)
		return err
	})
	return d, err
}

// ---------------------------------------------------------------------------------------------
// Estágios (BR-061)

// transitions é a tabela de estágios: de onde se pode ir para onde por decisão humana.
var transitions = map[string][]string{
	StageIdentified:    {StageUnderAnalysis, StageValidated, StageDismissed},
	StageEstimated:     {StageUnderAnalysis, StageValidated, StageDismissed},
	StageUnderAnalysis: {StageValidated, StageEstimated, StageDismissed},
	StageValidated:     {StageDisputed, StageRecovered, StageUnderAnalysis, StageDismissed},
	StageDisputed:      {StageRecovered, StageValidated, StageDismissed},
	StageRecovered:     {StageValidated},
	StageDismissed:     {StageUnderAnalysis},
}

func transitionsOf(f *Finding, liveDispute bool) []Transition {
	out := []Transition{}
	// Com contestação em andamento, quem move o achado é a contestação.
	if liveDispute || (f.Stage == StageRecovered && f.RecoveryDisputeID != nil) {
		return out
	}
	for _, target := range transitions[f.Stage] {
		if target == StageDisputed && f.AuditFindingID != nil {
			continue // achado de auditoria entra em contestação pelo módulo de contestações
		}
		t := Transition{TargetStage: target, Label: stageLabels[target], Requires: []string{"justification"}}
		switch target {
		case StageEstimated:
			t.Requires = append(t.Requires, "amount", "estimation_method")
		case StageDismissed:
			t.Requires = append(t.Requires, "dismiss_kind")
		case StageRecovered:
			t.Requires = append(t.Requires, "recovered_amount", "proof")
		}
		out = append(out, t)
	}
	return out
}

func parseAmount(field string, raw *string, fields *[]httpx.FieldError) *decimal.Decimal {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	value, err := decimal.NewFromString(strings.TrimSpace(*raw))
	if err != nil || value.IsNegative() || value.Exponent() < -6 || value.NumDigits() > 20 {
		*fields = append(*fields, httpx.FieldError{Field: field, Code: "invalid_amount"})
		return nil
	}
	return &value
}

// Promote move o achado de estágio por decisão humana, com autor, instante e justificativa.
func (s *Service) Promote(ctx context.Context, scope db.Scope, id uuid.UUID, req PromoteRequest, info RequestInfo) (*FindingDetail, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("mudança de estágio sem usuário identificado")
	}
	var fields []httpx.FieldError
	target := strings.TrimSpace(req.TargetStage)
	if !oneOf(target, Stages) {
		fields = append(fields, httpx.FieldError{Field: "target_stage", Code: "invalid_value"})
	}
	justification := strings.TrimSpace(req.Justification)
	if len([]rune(justification)) < minJustificationSize {
		fields = append(fields, httpx.FieldError{Field: "justification", Code: "required"})
	}
	amount := parseAmount("amount", req.Amount, &fields)
	recovered := parseAmount("recovered_amount", req.RecoveredAmount, &fields)
	parseID := func(field, raw string) *uuid.UUID {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil
		}
		parsed, err := uuid.Parse(raw)
		if err != nil {
			fields = append(fields, httpx.FieldError{Field: field, Code: "invalid_uuid"})
			return nil
		}
		return &parsed
	}
	proofTx := parseID("proof_transaction_id", req.ProofTransactionID)
	proofMov := parseID("proof_movement_id", req.ProofMovementID)
	proofDoc := parseID("proof_document_id", req.ProofDocumentID)
	method := strings.TrimSpace(req.EstimationMethod)
	dismissKind := strings.TrimSpace(req.DismissKind)
	switch target {
	case StageEstimated:
		if amount == nil {
			fields = append(fields, httpx.FieldError{Field: "amount", Code: "required"})
		}
		if method == "" {
			fields = append(fields, httpx.FieldError{Field: "estimation_method", Code: "required"})
		}
	case StageDismissed:
		if !oneOf(dismissKind, []string{"false_positive", "unrecoverable", "not_a_loss"}) {
			fields = append(fields, httpx.FieldError{Field: "dismiss_kind", Code: "invalid_value"})
		}
	case StageRecovered:
		// BR-064: recuperado exige valor e comprovação.
		if recovered == nil || !recovered.IsPositive() {
			fields = append(fields, httpx.FieldError{Field: "recovered_amount", Code: "required"})
		}
		if proofTx == nil && proofMov == nil && proofDoc == nil {
			fields = append(fields, httpx.FieldError{Field: "proof_transaction_id", Code: "proof_required"})
		}
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}

	var detail *FindingDetail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		visible, active, err := getFindingTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := clientLock(ctx, tx, visible.ClientID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM leakage_findings WHERE id = $1 FOR UPDATE`, id); err != nil {
			return err
		}
		f, active, err := getFindingTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if !active {
			return conflict("finding_inactive", "Este achado foi descartado porque a condição deixou de existir nos dados. Se ela voltar, um novo achado será criado.")
		}
		live, err := inLiveDispute(ctx, tx, f)
		if err != nil {
			return err
		}
		if live || (f.Stage == StageRecovered && f.RecoveryDisputeID != nil) {
			return conflict("managed_by_dispute", "Este achado integra uma contestação: o estágio é conduzido pela contestação.")
		}
		if target == f.Stage {
			return conflict("same_stage", "O achado já está neste estágio.")
		}
		if !oneOf(target, transitions[f.Stage]) {
			return conflict("invalid_transition", fmt.Sprintf("Não é possível passar de \"%s\" para \"%s\".",
				stageLabels[f.Stage], stageLabels[target]))
		}
		if target == StageDisputed && f.AuditFindingID != nil {
			return conflict("use_dispute_flow", "Este achado vem de uma auditoria: a contestação é aberta no módulo de contestações, a partir do achado aprovado.")
		}

		newAmount, newEstimate, newMethod := f.Amount, f.AmountIsEstimate, f.EstimationMethod
		switch target {
		case StageEstimated:
			v := amount.String()
			newAmount, newEstimate, newMethod = &v, true, &method
		case StageValidated:
			if amount != nil {
				// Valor apurado na análise substitui a estimativa.
				v := amount.String()
				newAmount, newEstimate, newMethod = &v, false, nil
			}
		}
		var recoveredText *string
		if target == StageRecovered {
			// BR-063: valor estimado nunca é o recuperado — o recuperado é o que foi comprovado.
			if f.Amount != nil && !f.AmountIsEstimate && recovered.GreaterThan(dec(*f.Amount)) {
				return rule("recovered_exceeds_amount", "recovered_amount", "O valor recuperado não pode ser maior que o valor apurado do achado.")
			}
			check := func(field, query string, proof *uuid.UUID) error {
				if proof == nil {
					return nil
				}
				var ok bool
				if err := tx.QueryRow(ctx, query, *proof, f.ClientID).Scan(&ok); err != nil {
					return err
				}
				if !ok {
					return invalid(field, "not_found")
				}
				return nil
			}
			if err := check("proof_transaction_id", `SELECT EXISTS (SELECT 1 FROM transactions WHERE id = $1 AND client_id = $2
				AND deleted_at IS NULL AND direction = 'inflow')`, proofTx); err != nil {
				return err
			}
			if err := check("proof_movement_id", `SELECT EXISTS (SELECT 1 FROM financial_movements WHERE id = $1 AND client_id = $2
				AND direction = 'inflow')`, proofMov); err != nil {
				return err
			}
			if err := check("proof_document_id", `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1 AND client_id = $2
				AND purged_at IS NULL)`, proofDoc); err != nil {
				return err
			}
			v := recovered.String()
			recoveredText = &v
		} else {
			proofTx, proofMov, proofDoc = nil, nil, nil
		}
		var kind *string
		if target == StageDismissed {
			kind = &dismissKind
		}
		if _, err := tx.Exec(ctx, `
			UPDATE leakage_findings
			   SET stage = $2, amount = $3::numeric, amount_is_estimate = $4, estimation_method = $5, dismiss_kind = $6,
			       recovered_amount = $7::numeric, recovery_transaction_id = $8, recovery_movement_id = $9,
			       recovery_document_id = $10, recovery_dispute_id = NULL, touched_by_human = true,
			       stage_changed_at = now(), stage_changed_by = $11
			 WHERE id = $1`, id, target, newAmount, newEstimate, newMethod, kind, recoveredText, proofTx, proofMov, proofDoc,
			*scope.UserID); err != nil {
			return fmt.Errorf("mudança de estágio falhou: %w", err)
		}
		from := f.Stage
		details := map[string]any{"previous_amount": f.Amount, "amount": newAmount, "amount_is_estimate": newEstimate,
			"estimation_method": newMethod, "dismiss_kind": kind, "recovered_amount": recoveredText,
			"previous_recovered_amount": f.RecoveredAmount, "proof_transaction_id": proofTx, "proof_movement_id": proofMov,
			"proof_document_id": proofDoc}
		if err := event(ctx, tx, f.ClientID, id, "stage_changed", &from, &target, justification, details, scope.UserID, "user"); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, f.ClientID, "leakage.stage_changed", "leakage_finding", id,
			map[string]any{"stage": from, "amount": f.Amount, "recovered_amount": f.RecoveredAmount},
			map[string]any{"stage": target, "amount": newAmount, "recovered_amount": recoveredText, "justification": justification,
				"dismiss_kind": kind})); err != nil {
			return err
		}
		detail, err = detailTx(ctx, tx, id)
		return err
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	return detail, nil, nil
}

// ---------------------------------------------------------------------------------------------
// Ligação com contestações. São chamadas pelo pacote disputes, dentro da transação dele.

const linkedFindings = `f.client_id = $1 AND f.active AND (f.audit_finding_id = ANY($2::uuid[]) OR EXISTS (
	SELECT 1 FROM leakage_signals s WHERE s.finding_id = f.id AND s.active
	   AND s.details->>'audit_finding_id' = ANY(SELECT x::text FROM unnest($2::uuid[]) x)))`

type linked struct {
	id    uuid.UUID
	stage string
}

func lockLinked(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, auditFindingIDs []uuid.UUID, stages []string) ([]linked, error) {
	if err := clientLock(ctx, tx, clientID); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT f.id, f.stage FROM leakage_findings f WHERE `+linkedFindings+`
		AND f.stage = ANY($3::text[]) ORDER BY f.id FOR UPDATE OF f`, clientID, auditFindingIDs, stages)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []linked
	for rows.Next() {
		var l linked
		if err := rows.Scan(&l.id, &l.stage); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// MarkDisputedTx leva a "em contestação" os achados de vazamento ligados aos achados de auditoria de
// uma contestação que acaba de ser enviada.
func MarkDisputedTx(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, auditFindingIDs []uuid.UUID, disputeID uuid.UUID,
	actor *uuid.UUID, justification string) error {
	list, err := lockLinked(ctx, tx, clientID, auditFindingIDs,
		[]string{StageIdentified, StageEstimated, StageUnderAnalysis, StageValidated})
	if err != nil {
		return err
	}
	for _, l := range list {
		if _, err := tx.Exec(ctx, `UPDATE leakage_findings SET stage = 'disputed', touched_by_human = true,
			stage_changed_at = now(), stage_changed_by = $2 WHERE id = $1`, l.id, actor); err != nil {
			return err
		}
		from, to := l.stage, StageDisputed
		if err := event(ctx, tx, clientID, l.id, "stage_changed", &from, &to, justification,
			map[string]any{"dispute_id": disputeID}, actor, actorType(actor)); err != nil {
			return err
		}
	}
	return nil
}

func actorType(actor *uuid.UUID) string {
	if actor == nil {
		return "system"
	}
	return "user"
}

// MarkRecoveredTx registra, no achado de vazamento ligado ao achado de auditoria, o valor recuperado e
// comprovado em uma contestação (BR-064). Recuperações sucessivas acumulam.
func MarkRecoveredTx(ctx context.Context, tx pgx.Tx, clientID, auditFindingID, disputeID uuid.UUID, amount decimal.Decimal,
	actor *uuid.UUID, justification string) error {
	list, err := lockLinked(ctx, tx, clientID, []uuid.UUID{auditFindingID},
		[]string{StageIdentified, StageEstimated, StageUnderAnalysis, StageValidated, StageDisputed, StageRecovered})
	if err != nil {
		return err
	}
	for _, l := range list {
		if _, err := tx.Exec(ctx, `UPDATE leakage_findings SET stage = 'recovered',
			recovered_amount = coalesce(recovered_amount, 0) + $2::numeric, recovery_dispute_id = $3, touched_by_human = true,
			stage_changed_at = now(), stage_changed_by = $4 WHERE id = $1`, l.id, amount.String(), disputeID, actor); err != nil {
			return err
		}
		from, to := l.stage, StageRecovered
		if err := event(ctx, tx, clientID, l.id, "stage_changed", &from, &to, justification,
			map[string]any{"dispute_id": disputeID, "recovered_amount": amount.String()}, actor, actorType(actor)); err != nil {
			return err
		}
	}
	return nil
}

// ReverseRecoveryTx desfaz uma recuperação registrada por contestação. Sem valor recuperado restante,
// o achado volta a "em contestação".
func ReverseRecoveryTx(ctx context.Context, tx pgx.Tx, clientID, auditFindingID, disputeID uuid.UUID, amount decimal.Decimal,
	actor *uuid.UUID, justification string) error {
	list, err := lockLinked(ctx, tx, clientID, []uuid.UUID{auditFindingID}, []string{StageRecovered})
	if err != nil {
		return err
	}
	for _, l := range list {
		var stage string
		if err := tx.QueryRow(ctx, `
			UPDATE leakage_findings
			   SET stage = CASE WHEN recovered_amount - $2::numeric > 0 THEN 'recovered' ELSE 'disputed' END,
			       recovered_amount = CASE WHEN recovered_amount - $2::numeric > 0 THEN recovered_amount - $2::numeric END,
			       recovery_dispute_id = CASE WHEN recovered_amount - $2::numeric > 0 THEN recovery_dispute_id END,
			       stage_changed_at = now(), stage_changed_by = $3
			 WHERE id = $1 RETURNING stage`, l.id, amount.String(), actor).Scan(&stage); err != nil {
			return err
		}
		from := l.stage
		if err := event(ctx, tx, clientID, l.id, "stage_changed", &from, &stage, justification,
			map[string]any{"dispute_id": disputeID, "reversed_amount": amount.String()}, actor, actorType(actor)); err != nil {
			return err
		}
	}
	return nil
}

// MarkDisputeClosedTx trata os achados que ainda estavam "em contestação" quando ela foi encerrada:
// sem recuperação, viram descartados como irrecuperáveis; contestação retirada, voltam a validados.
func MarkDisputeClosedTx(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, auditFindingIDs []uuid.UUID, disputeID uuid.UUID,
	withdrawn bool, actor *uuid.UUID, justification string) error {
	list, err := lockLinked(ctx, tx, clientID, auditFindingIDs, []string{StageDisputed})
	if err != nil {
		return err
	}
	for _, l := range list {
		to := StageDismissed
		var kind *string
		if withdrawn {
			to = StageValidated
		} else {
			k := "unrecoverable"
			kind = &k
		}
		if _, err := tx.Exec(ctx, `UPDATE leakage_findings SET stage = $2, dismiss_kind = $3, stage_changed_at = now(),
			stage_changed_by = $4 WHERE id = $1`, l.id, to, kind, actor); err != nil {
			return err
		}
		from := l.stage
		if err := event(ctx, tx, clientID, l.id, "stage_changed", &from, &to, justification,
			map[string]any{"dispute_id": disputeID, "dismiss_kind": kind}, actor, actorType(actor)); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------------------------
// Indicadores (BR-062)

const summaryNotice = "Cada estágio tem seu próprio total, por moeda e por natureza do valor (apurado ou estimado). " +
	"Não existe total geral: valores de estágios ou de moedas diferentes não são somados."

func stageBreakdown(ctx context.Context, tx pgx.Tx, group string, conds []string, values []any) (map[string][]StageSummary, error) {
	query := `
		SELECT ` + group + `, f.stage, f.currency, (f.stage <> 'recovered' AND f.amount_is_estimate),
		       sum(CASE WHEN f.stage = 'recovered' THEN f.recovered_amount ELSE f.amount END)::text,
		       count(*), count(*) FILTER (WHERE f.stage <> 'recovered' AND f.amount IS NULL)
		  FROM leakage_findings f` + where(conds) + `
		 GROUP BY 1, 2, 3, 4 ORDER BY 1, 2, 3, 4`
	rows, err := tx.Query(ctx, query, values...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type cell struct {
		count  int64
		values []StageValue
	}
	acc := map[string]map[string]*cell{}
	for rows.Next() {
		var key, stage string
		var v StageValue
		if err := rows.Scan(&key, &stage, &v.Currency, &v.Estimated, &v.Amount, &v.Count, &v.UnknownCount); err != nil {
			return nil, err
		}
		v.AmountBasis = "amount"
		if stage == StageRecovered {
			v.AmountBasis = "recovered_amount"
		}
		if acc[key] == nil {
			acc[key] = map[string]*cell{}
		}
		if acc[key][stage] == nil {
			acc[key][stage] = &cell{}
		}
		acc[key][stage].count += v.Count
		acc[key][stage].values = append(acc[key][stage].values, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[string][]StageSummary{}
	for key, stages := range acc {
		out[key] = fillStages(stages, func(c *cell) (int64, []StageValue) { return c.count, c.values })
	}
	return out, nil
}

func fillStages[T any](stages map[string]*T, read func(*T) (int64, []StageValue)) []StageSummary {
	out := make([]StageSummary, 0, len(Stages))
	for _, stage := range Stages {
		item := StageSummary{Stage: stage, Label: stageLabels[stage], Values: []StageValue{}}
		if stages != nil && stages[stage] != nil {
			item.Count, item.Values = read(stages[stage])
		}
		out = append(out, item)
	}
	return out
}

func emptyStages() []StageSummary {
	return fillStages[struct{}](nil, nil)
}

func summaryFilter(f Filter) map[string]any {
	return map[string]any{"client_id": f.ClientID, "company_id": f.CompanyID, "detector_key": f.DetectorKeys,
		"currency": nullable(f.Currency), "date_from": f.DateFrom, "date_to": f.DateTo}
}

// Summary devolve os indicadores por estágio, moeda e natureza do valor. Não há total geral.
func (s *Service) Summary(ctx context.Context, scope db.Scope, f Filter) (*Summary, error) {
	f.Stages = nil
	out := &Summary{Stages: emptyStages(), Recurring: emptyStages(), Meta: SummaryMeta{Filters: summaryFilter(f),
		GeneratedAt: s.now().UTC(), Notice: summaryNotice}}
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var a args
		conds := filterConds(f, &a)
		all, err := stageBreakdown(ctx, tx, "'all'", conds, a.values)
		if err != nil {
			return err
		}
		if v, ok := all["all"]; ok {
			out.Stages = v
		}
		var b args
		recurring := true
		g := f
		g.IsRecurring = &recurring
		rec, err := stageBreakdown(ctx, tx, "'all'", filterConds(g, &b), b.values)
		if err != nil {
			return err
		}
		if v, ok := rec["all"]; ok {
			out.Recurring = v
		}
		return tx.QueryRow(ctx, `SELECT max(finished_at) FROM leakage_runs r WHERE r.status = 'completed'
			AND ($1::uuid IS NULL OR r.client_id = $1)`, f.ClientID).Scan(&out.Meta.LastRunAt)
	})
	return out, err
}

// DetectorsSummary devolve os treze detectores com método, limitações, disponibilidade e os achados de
// cada um por estágio.
func (s *Service) DetectorsSummary(ctx context.Context, scope db.Scope, f Filter) ([]DetectorSummary, error) {
	f.Stages, f.DetectorKeys = nil, nil
	out := make([]DetectorSummary, 0, len(Detectors))
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var a args
		byDetector, err := stageBreakdown(ctx, tx, "f.detector_key", filterConds(f, &a), a.values)
		if err != nil {
			return err
		}
		// A disponibilidade depende do cliente: só é apurada quando há exatamente um em vista.
		clientID := f.ClientID
		if clientID == nil && !scope.All && len(scope.ClientIDs) == 1 {
			clientID = &scope.ClientIDs[0]
		}
		start, end := "0001-01-01", "9999-12-31"
		if f.DateFrom != nil {
			start = *f.DateFrom
		}
		if f.DateTo != nil {
			end = *f.DateTo
		}
		cache := map[string]Availability{}
		for _, d := range Detectors {
			item := DetectorSummary{Key: d.Key, Label: d.Label, Description: d.Description, Method: d.Method,
				Limitations: d.Limitations, Version: d.Version, Requires: d.Requires, Stages: emptyStages()}
			if v, ok := byDetector[d.Key]; ok {
				item.Stages = v
			}
			av, ok := cache[d.Requires]
			if !ok {
				av = Availability{Status: "unknown"}
				if clientID == nil {
					reason := "selecione um cliente: a disponibilidade depende dos dados de cada cliente"
					av.Reason = &reason
				} else {
					okAv, reason, err := availability(ctx, tx, d.Requires, *clientID, start, end)
					if err != nil {
						return err
					}
					av.Status = "available"
					if !okAv {
						text := "indisponível: " + reason
						av = Availability{Status: "unavailable", Reason: &text}
					}
				}
				cache[d.Requires] = av
			}
			item.Availability = av
			out = append(out, item)
		}
		return nil
	})
	return out, err
}

// UseMailer liga o envio de e-mail. Sem ele, o módulo continua notificando só dentro da plataforma.
func (s *Service) UseMailer(m notify.Dispatcher) *Service {
	s.mailer = m
	return s
}
