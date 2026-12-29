package audits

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

	"github.com/sylux/hermes/services/api/internal/audits/engine"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const (
	defaultLimit = 50
	maxLimit     = 200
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

// currentRuleset congela as regras vigentes: os tipos de cláusula por taxa são do ruleset versionado;
// a tolerância vem das configurações da instância.
func (s *Service) currentRuleset(ctx context.Context) (engine.Ruleset, error) {
	tolerance, err := s.settings.Decimal(ctx, SettingAmountTolerance)
	if err != nil {
		return engine.Ruleset{}, err
	}
	if tolerance.IsNegative() {
		return engine.Ruleset{}, errors.New("configuração audits.amount_tolerance negativa")
	}
	return engine.Ruleset{Version: engine.RulesetVersion, AmountTolerance: tolerance,
		Timezone: txfilter.InstanceTimezone, ClauseTypes: engine.DefaultClauseTypes()}, nil
}

func fieldsOf(err error) ([]httpx.FieldError, error) {
	var v *validationError
	if errors.As(err, &v) {
		return v.fields, nil
	}
	return nil, err
}

func oneOf(value string, accepted []string) bool {
	for _, item := range accepted {
		if item == value {
			return true
		}
	}
	return false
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

// ---------------------------------------------------------------------------------------------
// Auditorias

const auditColumns = `a.id, a.client_id, c.legal_name, a.company_id, co.legal_name, a.code, a.title, a.category,
	a.period_start::text, a.period_end::text, a.status, a.priority, a.owner_user_id, ow.full_name, a.due_date::text,
	a.engine_version, a.ruleset_version, a.ruleset::text, a.input_hash::text, a.result_hash::text, a.run_count,
	a.last_run::text, a.failure_reason, a.queued_at, a.started_at, a.finished_at, a.approved_by, ap.full_name,
	a.approved_at, a.approval_note, a.rejected_by, rj.full_name, a.rejected_at, a.rejection_reason, a.closed_at,
	a.created_by, cr.full_name, a.created_at, a.updated_at`

const auditFrom = `audits a
	JOIN clients c ON c.id = a.client_id
	JOIN users cr ON cr.id = a.created_by
	LEFT JOIN companies co ON co.id = a.company_id
	LEFT JOIN users ow ON ow.id = a.owner_user_id
	LEFT JOIN users ap ON ap.id = a.approved_by
	LEFT JOIN users rj ON rj.id = a.rejected_by`

func userRef(id *uuid.UUID, name *string) *UserRef {
	if id == nil {
		return nil
	}
	ref := &UserRef{ID: *id}
	if name != nil {
		ref.FullName = *name
	}
	return ref
}

func scanAudit(row pgx.Row) (*Audit, error) {
	var (
		a                               Audit
		ruleset                         string
		lastRun                         *string
		ownerID, approvedID, rejectedID *uuid.UUID
		ownerName, approvedName, rjName *string
	)
	err := row.Scan(&a.ID, &a.ClientID, &a.ClientName, &a.CompanyID, &a.CompanyName, &a.Code, &a.Title, &a.Category,
		&a.PeriodStart, &a.PeriodEnd, &a.Status, &a.Priority, &ownerID, &ownerName, &a.DueDate,
		&a.EngineVersion, &a.RulesetVersion, &ruleset, &a.InputHash, &a.ResultHash, &a.RunCount,
		&lastRun, &a.FailureReason, &a.QueuedAt, &a.StartedAt, &a.FinishedAt, &approvedID, &approvedName,
		&a.ApprovedAt, &a.ApprovalNote, &rejectedID, &rjName, &a.RejectedAt, &a.RejectionReason, &a.ClosedAt,
		&a.CreatedBy.ID, &a.CreatedBy.FullName, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return nil, err
	}
	a.Ruleset = json.RawMessage(ruleset)
	a.LastRun = json.RawMessage("null")
	if lastRun != nil {
		a.LastRun = json.RawMessage(*lastRun)
	}
	a.Owner, a.ApprovedBy, a.RejectedBy = userRef(ownerID, ownerName), userRef(approvedID, approvedName), userRef(rejectedID, rjName)
	a.Totals, a.ByClassification, a.ByStatus = []CurrencyTotals{}, []Count{}, []Count{}
	return &a, nil
}

// loadAuditNumbers preenche os totais por moeda e as contagens a partir dos achados vigentes.
func loadAuditNumbers(ctx context.Context, tx pgx.Tx, audits []*Audit) error {
	if len(audits) == 0 {
		return nil
	}
	index := map[uuid.UUID]*Audit{}
	ids := make([]uuid.UUID, 0, len(audits))
	for _, a := range audits {
		index[a.ID] = a
		ids = append(ids, a.ID)
	}
	rows, err := tx.Query(ctx, `
		SELECT f.audit_id, f.currency, count(*), sum(f.charged_value)::text,
		       count(*) FILTER (WHERE f.expected_value IS NOT NULL),
		       (sum(f.charged_value) FILTER (WHERE f.expected_value IS NOT NULL))::text,
		       sum(f.expected_value)::text, sum(f.difference_value)::text, sum(f.financial_impact)::text
		  FROM audit_findings f
		 WHERE f.audit_id = ANY($1) AND f.active
		 GROUP BY f.audit_id, f.currency ORDER BY f.audit_id, f.currency`, ids)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id uuid.UUID
		var t CurrencyTotals
		if err := rows.Scan(&id, &t.Currency, &t.FindingCount, &t.AnalyzedAmount, &t.ComparedCount, &t.ComparedChargedAmount,
			&t.ExpectedAmount, &t.DifferenceAmount, &t.FinancialImpact); err != nil {
			rows.Close()
			return err
		}
		index[id].Totals = append(index[id].Totals, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `
		SELECT f.audit_id, 'c', f.classification, count(*) FROM audit_findings f
		 WHERE f.audit_id = ANY($1) AND f.active GROUP BY 1, 3
		UNION ALL
		SELECT f.audit_id, 's', f.status, count(*) FROM audit_findings f
		 WHERE f.audit_id = ANY($1) AND f.active GROUP BY 1, 3
		 ORDER BY 1, 2, 3`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var kind string
		var c Count
		if err := rows.Scan(&id, &kind, &c.Key, &c.Count); err != nil {
			return err
		}
		a := index[id]
		if kind == "c" {
			a.ByClassification = append(a.ByClassification, c)
			continue
		}
		a.ByStatus = append(a.ByStatus, c)
		if c.Key == FindingPending || c.Key == FindingRejected {
			a.PendingReview += c.Count
		}
	}
	return rows.Err()
}

func getAuditTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Audit, error) {
	a, err := scanAudit(tx.QueryRow(ctx, `SELECT `+auditColumns+` FROM `+auditFrom+` WHERE a.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return a, loadAuditNumbers(ctx, tx, []*Audit{a})
}

func (s *Service) GetAudit(ctx context.Context, scope db.Scope, id uuid.UUID) (*Audit, error) {
	var a *Audit
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		a, err = getAuditTx(ctx, tx, id)
		return err
	})
	return a, err
}

func (s *Service) ListAudits(ctx context.Context, scope db.Scope, f AuditFilter) ([]Audit, *httpx.Page, error) {
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, nil, err
	}
	limit := clampLimit(f.Limit)
	var a args
	var conds []string
	if f.ClientID != nil {
		conds = append(conds, "a.client_id = "+a.add(*f.ClientID))
	}
	if f.Status != "" {
		conds = append(conds, "a.status = "+a.add(f.Status))
	}
	if f.Category != "" {
		conds = append(conds, "a.category = "+a.add(f.Category))
	}
	if cur != nil {
		conds = append(conds, "(a.created_at, a.id) < ("+a.add(cur.At)+", "+a.add(cur.ID)+")")
	}
	query := `SELECT ` + auditColumns + ` FROM ` + auditFrom + where(conds) +
		` ORDER BY a.created_at DESC, a.id DESC LIMIT ` + a.add(limit+1)

	var list []*Audit
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, a.values...)
		if err != nil {
			return err
		}
		for rows.Next() {
			item, err := scanAudit(rows)
			if err != nil {
				rows.Close()
				return err
			}
			list = append(list, item)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(list) > limit {
			list = list[:limit+1]
		}
		return loadAuditNumbers(ctx, tx, list)
	})
	if err != nil {
		return nil, nil, err
	}
	page := &httpx.Page{}
	if len(list) > limit {
		list = list[:limit]
		last := list[limit-1]
		page = &httpx.Page{HasMore: true, NextCursor: encodeCursor(timeCursor{At: last.CreatedAt, ID: last.ID})}
	}
	out := make([]Audit, 0, len(list))
	for _, item := range list {
		out = append(out, *item)
	}
	return out, page, nil
}

func parseOptionalID(field, raw string, required bool, fields *[]httpx.FieldError) *uuid.UUID {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if required {
			*fields = append(*fields, httpx.FieldError{Field: field, Code: "required"})
		}
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		*fields = append(*fields, httpx.FieldError{Field: field, Code: "invalid_uuid"})
		return nil
	}
	return &id
}

func parseDay(field, raw string, required bool, fields *[]httpx.FieldError) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if required {
			*fields = append(*fields, httpx.FieldError{Field: field, Code: "required"})
		}
		return nil
	}
	day, err := time.Parse(time.DateOnly, raw)
	if err != nil {
		*fields = append(*fields, httpx.FieldError{Field: field, Code: "invalid_date"})
		return nil
	}
	return &day
}

// enqueueRunTx põe a auditoria na fila. Cada execução tem tarefa própria (chave com o número da execução).
func (s *Service) enqueueRunTx(ctx context.Context, tx pgx.Tx, clientID, auditID uuid.UUID) error {
	var runCount int
	if err := tx.QueryRow(ctx, `UPDATE audits SET status = 'queued', queued_at = now(), failure_reason = NULL
		WHERE id = $1 RETURNING run_count`, auditID).Scan(&runCount); err != nil {
		return err
	}
	key := fmt.Sprintf("%s:%s:%d:%d", TaskType, auditID, runCount+1, s.now().UnixNano())
	if _, err := s.queue.EnqueueTx(ctx, tx, QueueName, TaskType, &clientID, map[string]string{"audit_id": auditID.String()}, key); err != nil {
		return fmt.Errorf("enfileiramento da auditoria falhou: %w", err)
	}
	return nil
}

// CreateAudit valida o pedido, congela o ruleset e grava a auditoria; com Run, já a enfileira.
func (s *Service) CreateAudit(ctx context.Context, scope db.Scope, req CreateAuditRequest, info RequestInfo) (*Audit, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("auditoria sem usuário identificado")
	}
	var fields []httpx.FieldError
	clientID := parseOptionalID("client_id", req.ClientID, true, &fields)
	companyID := parseOptionalID("company_id", req.CompanyID, false, &fields)
	ownerID := parseOptionalID("owner_user_id", req.OwnerUserID, false, &fields)
	start := parseDay("period_start", req.PeriodStart, true, &fields)
	end := parseDay("period_end", req.PeriodEnd, true, &fields)
	var due *time.Time
	if req.DueDate != nil {
		due = parseDay("due_date", *req.DueDate, false, &fields)
	}
	if start != nil && end != nil {
		switch {
		case end.Before(*start):
			fields = append(fields, httpx.FieldError{Field: "period_end", Code: "before_period_start"})
		case int(end.Sub(*start).Hours()/24)+1 > MaxPeriodDays:
			fields = append(fields, httpx.FieldError{Field: "period_end", Code: "period_too_long"})
		}
	}
	category := strings.TrimSpace(req.Category)
	if category == "" {
		category = "all"
	}
	if !oneOf(category, Categories) {
		fields = append(fields, httpx.FieldError{Field: "category", Code: "invalid_value"})
	}
	priority := strings.TrimSpace(req.Priority)
	if priority == "" {
		priority = "normal"
	}
	if !oneOf(priority, Priorities) {
		fields = append(fields, httpx.FieldError{Field: "priority", Code: "invalid_value"})
	}
	title := strings.TrimSpace(req.Title)
	if len(title) > 200 {
		fields = append(fields, httpx.FieldError{Field: "title", Code: "too_long"})
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}
	if title == "" {
		title = fmt.Sprintf("Auditoria de %s a %s", start.Format("02/01/2006"), end.Format("02/01/2006"))
	}
	ruleset, err := s.currentRuleset(ctx)
	if err != nil {
		return nil, nil, err
	}
	rulesetJSON, err := json.Marshal(ruleset)
	if err != nil {
		return nil, nil, err
	}
	scopeJSON, _ := json.Marshal(map[string]any{"client_id": clientID, "company_id": companyID, "category": category,
		"fee_types": categoryFeeTypes[category], "period_start": req.PeriodStart, "period_end": req.PeriodEnd})

	var audit *Audit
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
		if ownerID != nil {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND status = 'active')`, *ownerID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return invalid("owner_user_id", "not_found")
			}
		}
		id := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO audits (id, client_id, company_id, title, category, scope, period_start, period_end, priority,
			        owner_user_id, due_date, engine_version, ruleset_version, ruleset, created_by)
			VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7::date, $8::date, $9, $10, $11::date, $12, $13, $14::jsonb, $15)`,
			id, *clientID, companyID, title, category, string(scopeJSON), req.PeriodStart, req.PeriodEnd, priority,
			ownerID, due, engine.Version, ruleset.Version, string(rulesetJSON), *scope.UserID); err != nil {
			return fmt.Errorf("gravação da auditoria falhou: %w", err)
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, *clientID, "audits.created", "audit", id, nil, map[string]any{
			"company_id": companyID, "category": category, "period_start": req.PeriodStart, "period_end": req.PeriodEnd,
			"engine_version": engine.Version, "ruleset_version": ruleset.Version, "run": req.Run})); err != nil {
			return err
		}
		if req.Run {
			if err := s.enqueueRunTx(ctx, tx, *clientID, id); err != nil {
				return err
			}
		}
		audit, err = getAuditTx(ctx, tx, id)
		return err
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	if req.Run {
		s.queue.Notify(ctx, QueueName)
	}
	return audit, nil, nil
}

// UpdateAudit altera dados de condução (título, prioridade, responsável, prazo), nunca o recorte nem as regras.
func (s *Service) UpdateAudit(ctx context.Context, scope db.Scope, id uuid.UUID, req UpdateAuditRequest, info RequestInfo) (*Audit, []httpx.FieldError, error) {
	var fields []httpx.FieldError
	var ownerID *uuid.UUID
	clearOwner := false
	if req.OwnerUserID != nil {
		if strings.TrimSpace(*req.OwnerUserID) == "" {
			clearOwner = true
		} else {
			ownerID = parseOptionalID("owner_user_id", *req.OwnerUserID, false, &fields)
		}
	}
	var due *time.Time
	clearDue := false
	if req.DueDate != nil {
		if strings.TrimSpace(*req.DueDate) == "" {
			clearDue = true
		} else {
			due = parseDay("due_date", *req.DueDate, false, &fields)
		}
	}
	if req.Priority != nil && !oneOf(*req.Priority, Priorities) {
		fields = append(fields, httpx.FieldError{Field: "priority", Code: "invalid_value"})
	}
	if req.Title != nil && (strings.TrimSpace(*req.Title) == "" || len(*req.Title) > 200) {
		fields = append(fields, httpx.FieldError{Field: "title", Code: "invalid_value"})
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}
	var audit *Audit
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		before, err := getAuditTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if before.Status == StatusClosed {
			return conflict("audit_closed", "Auditoria encerrada não pode ser alterada.")
		}
		if ownerID != nil {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND status = 'active')`, *ownerID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return invalid("owner_user_id", "not_found")
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE audits SET title = coalesce($2, title), priority = coalesce($3, priority),
			       owner_user_id = CASE WHEN $4 THEN NULL ELSE coalesce($5, owner_user_id) END,
			       due_date = CASE WHEN $6 THEN NULL ELSE coalesce($7::date, due_date) END
			 WHERE id = $1`, id, trimPtr(req.Title), req.Priority, clearOwner, ownerID, clearDue, due); err != nil {
			return err
		}
		audit, err = getAuditTx(ctx, tx, id)
		if err != nil {
			return err
		}
		return ops.LogTx(ctx, tx, s.entry(scope, info, audit.ClientID, "audits.updated", "audit", id,
			map[string]any{"title": before.Title, "priority": before.Priority, "owner": before.Owner, "due_date": before.DueDate},
			map[string]any{"title": audit.Title, "priority": audit.Priority, "owner": audit.Owner, "due_date": audit.DueDate}))
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	return audit, nil, nil
}

func trimPtr(value *string) *string {
	if value == nil {
		return nil
	}
	text := strings.TrimSpace(*value)
	return &text
}

// RequestRun enfileira a execução (ou reexecução) de uma auditoria, sempre com o ruleset original dela.
func (s *Service) RequestRun(ctx context.Context, scope db.Scope, id uuid.UUID, info RequestInfo) (*Audit, error) {
	var audit *Audit
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := lockAudit(ctx, tx, id)
		if err != nil {
			return err
		}
		switch current.status {
		case StatusQueued, StatusRunning:
			return conflict("audit_running", "A auditoria já está na fila ou em execução.")
		case StatusApproved, StatusClosed:
			return conflict("audit_finalized", "Auditoria aprovada ou encerrada não é reexecutada: crie uma nova auditoria para reavaliar o período.")
		}
		if err := s.enqueueRunTx(ctx, tx, current.clientID, id); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, current.clientID, "audits.run_requested", "audit", id,
			map[string]any{"status": current.status},
			map[string]any{"status": StatusQueued, "ruleset_version": current.ruleset.Version})); err != nil {
			return err
		}
		audit, err = getAuditTx(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.queue.Notify(ctx, QueueName)
	return audit, nil
}

// ApproveAudit conclui a auditoria: exige que não haja achado aguardando revisão e aprova, em lote, os
// achados revisados — recusando se quem aprova revisou algum deles (separação de funções).
func (s *Service) ApproveAudit(ctx context.Context, scope db.Scope, id uuid.UUID, note string, info RequestInfo) (*Audit, error) {
	if scope.UserID == nil {
		return nil, errors.New("aprovação sem usuário identificado")
	}
	var audit *Audit
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		visible, err := getAuditTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := clientLock(ctx, tx, visible.ClientID); err != nil {
			return err
		}
		current, err := lockAudit(ctx, tx, id)
		if err != nil {
			return err
		}
		if current.status != StatusInReview && current.status != StatusValidated {
			return conflict("audit_not_reviewable", "Só uma auditoria executada e em revisão pode ser aprovada.")
		}
		var pending, own int64
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE status IN ('pending_review', 'rejected')),
			       count(*) FILTER (WHERE status = 'reviewed' AND reviewed_by = $2)
			  FROM audit_findings WHERE audit_id = $1 AND active`, id, *scope.UserID).Scan(&pending, &own); err != nil {
			return err
		}
		if pending > 0 {
			return rule("review_incomplete", "",
				fmt.Sprintf("A auditoria tem %d achado(s) aguardando revisão humana. Conclua a revisão antes de aprovar.", pending))
		}
		if own > 0 {
			return rule("segregation_of_duties", "",
				fmt.Sprintf("Você revisou %d achado(s) desta auditoria. Quem revisa não aprova: a aprovação cabe a outra pessoa.", own))
		}
		rows, err := tx.Query(ctx, `
			UPDATE audit_findings SET status = 'approved', approved_by = $2, approved_at = now(), approval_note = $3
			 WHERE audit_id = $1 AND active AND status = 'reviewed'
			RETURNING id, classification`, id, *scope.UserID, nullIfEmpty(note))
		if err != nil {
			return err
		}
		type approvedRow struct {
			id    uuid.UUID
			class string
		}
		approved, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (approvedRow, error) {
			var r approvedRow
			err := row.Scan(&r.id, &r.class)
			return r, err
		})
		if err != nil {
			return err
		}
		reviewed, done := FindingReviewed, FindingApproved
		why := strings.TrimSpace(note)
		if why == "" {
			why = "Aprovado com a auditoria " + current.code + "."
		}
		for _, f := range approved {
			class := f.class
			if err := history(ctx, tx, current.clientID, f.id, "approved", &class, &class, &reviewed, &done, why,
				map[string]any{"with_audit": true}, scope.UserID, "user"); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE audits SET status = 'approved', approved_by = $2, approved_at = now(), approval_note = $3
			WHERE id = $1`, id, *scope.UserID, nullIfEmpty(note)); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, current.clientID, "audits.approved", "audit", id,
			map[string]any{"status": current.status},
			map[string]any{"status": StatusApproved, "findings_approved": len(approved), "note": strings.TrimSpace(note)})); err != nil {
			return err
		}
		audit, err = getAuditTx(ctx, tx, id)
		return err
	})
	return audit, err
}

func nullIfEmpty(value string) *string {
	text := strings.TrimSpace(value)
	if text == "" {
		return nil
	}
	return &text
}

// RejectAudit devolve a auditoria: o motivo é obrigatório; ela pode ser reexecutada.
func (s *Service) RejectAudit(ctx context.Context, scope db.Scope, id uuid.UUID, reason string, info RequestInfo) (*Audit, error) {
	if scope.UserID == nil {
		return nil, errors.New("rejeição sem usuário identificado")
	}
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) < minRationaleSize {
		return nil, rule("reason_required", "reason", "Informe o motivo da rejeição (ao menos 10 caracteres).")
	}
	return s.finalize(ctx, scope, id, info, "audits.rejected", []string{StatusInReview, StatusValidated},
		`UPDATE audits SET status = 'rejected', rejected_by = $2, rejected_at = now(), rejection_reason = $3 WHERE id = $1`,
		reason, StatusRejected, "Só uma auditoria executada e em revisão pode ser rejeitada.")
}

// CloseAudit encerra uma auditoria aprovada ou rejeitada.
func (s *Service) CloseAudit(ctx context.Context, scope db.Scope, id uuid.UUID, reason string, info RequestInfo) (*Audit, error) {
	if scope.UserID == nil {
		return nil, errors.New("encerramento sem usuário identificado")
	}
	return s.finalize(ctx, scope, id, info, "audits.closed", []string{StatusApproved, StatusRejected, StatusDraft, StatusFailed},
		`UPDATE audits SET status = 'closed', closed_by = $2, closed_at = now() WHERE id = $1 AND ($3::text IS NULL OR true)`,
		strings.TrimSpace(reason), StatusClosed, "Só uma auditoria aprovada, rejeitada, em rascunho ou com falha pode ser encerrada.")
}

func (s *Service) finalize(ctx context.Context, scope db.Scope, id uuid.UUID, info RequestInfo, action string, from []string,
	update, reason, target, refusal string) (*Audit, error) {
	var audit *Audit
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := lockAudit(ctx, tx, id)
		if err != nil {
			return err
		}
		if !oneOf(current.status, from) {
			return conflict("invalid_audit_status", refusal)
		}
		if _, err := tx.Exec(ctx, update, id, *scope.UserID, reason); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, current.clientID, action, "audit", id,
			map[string]any{"status": current.status}, map[string]any{"status": target, "reason": reason})); err != nil {
			return err
		}
		audit, err = getAuditTx(ctx, tx, id)
		return err
	})
	return audit, err
}

// ---------------------------------------------------------------------------------------------
// Achados

const findingColumns = `f.id, f.client_id, c.legal_name, f.audit_id, a.code, a.status, f.company_id, co.legal_name,
	f.fact_kind, f.transaction_id, f.payment_fee_id, f.raw_record_id, f.financial_account_id, fa.display_name,
	f.fee_type, f.provider_key, f.occurred_on::text, f.base_amount::text, f.charged_rate::text, f.expected_rate::text,
	f.expected_value::text, f.charged_value::text, f.difference_value::text, f.currency, f.origin, f.rule_key,
	f.rule_version, f.reference_document_id, d.title, d.doc_type, d.current_version, f.data_source, f.confidence::text,
	f.financial_impact::text, f.rationale, f.limitations, f.requires_validation, f.expected_source,
	f.expected_source_validated, f.source_conflict, f.contract_id, f.contract_clause_id, f.charged_after_contract_end,
	f.engine_classification, f.classification, f.classification_origin, f.status, f.reviewed_by, rv.full_name,
	f.reviewed_at, f.review_rationale, f.approved_by, ap.full_name, f.approved_at, f.approval_note,
	f.recovered_amount::text, f.needs_reevaluation, f.reevaluation_reason, f.active, f.ended_at, f.end_kind, f.end_reason,
	(SELECT count(*) FROM audit_evidences e WHERE e.audit_finding_id = f.id AND e.revoked_at IS NULL),
	(SELECT count(*) FROM audit_evidences e WHERE e.audit_finding_id = f.id AND e.revoked_at IS NULL
	    AND e.evidence_type <> 'market_reference'
	    AND (e.document_id IS NOT NULL OR e.contract_clause_id IS NOT NULL OR e.tax_rule_id IS NOT NULL)),
	dp.id, dp.code, f.created_at, f.updated_at`

const findingFrom = `audit_findings f
	JOIN audits a ON a.id = f.audit_id
	JOIN clients c ON c.id = f.client_id
	JOIN companies co ON co.id = f.company_id
	LEFT JOIN financial_accounts fa ON fa.id = f.financial_account_id
	LEFT JOIN documents d ON d.id = f.reference_document_id
	LEFT JOIN users rv ON rv.id = f.reviewed_by
	LEFT JOIN users ap ON ap.id = f.approved_by
	LEFT JOIN dispute_findings df ON df.audit_finding_id = f.id AND df.active
	LEFT JOIN disputes dp ON dp.id = df.dispute_id`

func scanFinding(row pgx.Row) (*Finding, error) {
	var (
		f                            Finding
		docID                        *uuid.UUID
		docTitle, docType            *string
		docVersion                   *int
		reviewedID, approvedID       *uuid.UUID
		reviewedName, approvedName   *string
		providerKey, accountName     *string
		endKind, endReason, reevalWh *string
	)
	err := row.Scan(&f.ID, &f.ClientID, &f.ClientName, &f.AuditID, &f.AuditCode, &f.AuditStatus, &f.CompanyID, &f.CompanyName,
		&f.FactKind, &f.TransactionID, &f.PaymentFeeID, &f.RawRecordID, &f.FinancialAccountID, &accountName,
		&f.FeeType, &providerKey, &f.OccurredOn, &f.BaseAmount, &f.ChargedRate, &f.ExpectedRate,
		&f.ExpectedValue, &f.ChargedValue, &f.DifferenceValue, &f.Currency, &f.Origin, &f.RuleKey,
		&f.RuleVersion, &docID, &docTitle, &docType, &docVersion, &f.DataSource, &f.Confidence,
		&f.FinancialImpact, &f.Rationale, &f.Limitations, &f.RequiresValidation, &f.ExpectedSource,
		&f.ExpectedSourceValidated, &f.SourceConflict, &f.ContractID, &f.ContractClauseID, &f.ChargedAfterContractEnd,
		&f.EngineClassification, &f.Classification, &f.ClassificationOrigin, &f.Status, &reviewedID, &reviewedName,
		&f.ReviewedAt, &f.ReviewRationale, &approvedID, &approvedName, &f.ApprovedAt, &f.ApprovalNote,
		&f.RecoveredAmount, &f.NeedsReevaluation, &reevalWh, &f.Active, &f.EndedAt, &endKind, &endReason,
		&f.EvidenceCount, &f.DocumentaryEvidences, &f.DisputeID, &f.DisputeCode, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return nil, err
	}
	f.ProviderKey, f.AccountName = providerKey, accountName
	f.EndKind, f.EndReason, f.ReevaluationReason = endKind, endReason, reevalWh
	f.ReviewedBy, f.ApprovedBy = userRef(reviewedID, reviewedName), userRef(approvedID, approvedName)
	if docID != nil && docTitle != nil && docType != nil && docVersion != nil {
		f.ReferenceDocument = &DocumentRef{ID: *docID, Title: *docTitle, DocType: *docType, CurrentVersion: *docVersion}
	}
	return &f, nil
}

func getFindingTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Finding, error) {
	f, err := scanFinding(tx.QueryRow(ctx, `SELECT `+findingColumns+` FROM `+findingFrom+` WHERE f.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return f, err
}

func (s *Service) ListFindings(ctx context.Context, scope db.Scope, f FindingFilter) ([]Finding, *httpx.Page, error) {
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, nil, err
	}
	limit := clampLimit(f.Limit)
	var a args
	var conds []string
	if f.ClientID != nil {
		conds = append(conds, "f.client_id = "+a.add(*f.ClientID))
	}
	if f.AuditID != nil {
		conds = append(conds, "f.audit_id = "+a.add(*f.AuditID))
	}
	if f.CompanyID != nil {
		conds = append(conds, "f.company_id = "+a.add(*f.CompanyID))
	}
	if f.TransactionID != nil {
		conds = append(conds, "f.transaction_id = "+a.add(*f.TransactionID))
	}
	if len(f.Classifications) > 0 {
		conds = append(conds, "f.classification = ANY("+a.add(f.Classifications)+"::text[])")
	}
	if len(f.Statuses) > 0 {
		conds = append(conds, "f.status = ANY("+a.add(f.Statuses)+"::text[])")
	}
	if len(f.FeeTypes) > 0 {
		conds = append(conds, "f.fee_type = ANY("+a.add(f.FeeTypes)+"::text[])")
	}
	if f.ExpectedSource != "" {
		conds = append(conds, "f.expected_source = "+a.add(f.ExpectedSource))
	}
	if f.NeedsReevaluation != nil {
		// "Precisa reavaliar" cobre a sinalização do motor e a cláusula alterada depois do uso (BR-075).
		stale := `(f.needs_reevaluation OR EXISTS (SELECT 1 FROM contract_clause_usages u
			WHERE u.entity_type = '` + ClauseUseEntity + `' AND u.entity_id = f.id::text AND u.stale AND u.resolved_at IS NULL))`
		if *f.NeedsReevaluation {
			conds = append(conds, stale)
		} else {
			conds = append(conds, "NOT "+stale)
		}
	}
	if f.HasImpact != nil {
		if *f.HasImpact {
			conds = append(conds, "f.financial_impact > 0")
		} else {
			conds = append(conds, "(f.financial_impact IS NULL OR f.financial_impact = 0)")
		}
	}
	if f.AfterContractEnd != nil {
		conds = append(conds, "f.charged_after_contract_end = "+a.add(*f.AfterContractEnd))
	}
	if len(f.AuditStatuses) > 0 {
		conds = append(conds, "EXISTS (SELECT 1 FROM audits fa WHERE fa.id = f.audit_id AND fa.status = ANY("+a.add(f.AuditStatuses)+"::text[]))")
	}
	if f.Currency != "" {
		conds = append(conds, "f.currency = "+a.add(f.Currency))
	}
	switch {
	case f.Active == nil:
		conds = append(conds, "f.active")
	default:
		conds = append(conds, "f.active = "+a.add(*f.Active))
	}
	if f.DateFrom != nil {
		conds = append(conds, "f.occurred_on >= "+a.add(*f.DateFrom)+"::date")
	}
	if f.DateTo != nil {
		conds = append(conds, "f.occurred_on <= "+a.add(*f.DateTo)+"::date")
	}
	if cur != nil {
		conds = append(conds, "(f.created_at, f.id) < ("+a.add(cur.At)+", "+a.add(cur.ID)+")")
	}
	query := `SELECT ` + findingColumns + ` FROM ` + findingFrom + where(conds) +
		` ORDER BY f.created_at DESC, f.id DESC LIMIT ` + a.add(limit+1)

	list := make([]Finding, 0, limit)
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, a.values...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			item, err := scanFinding(rows)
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
		page = &httpx.Page{HasMore: true, NextCursor: encodeCursor(timeCursor{At: last.CreatedAt, ID: last.ID})}
	}
	return list, page, nil
}

const evidenceColumns = `e.id, e.audit_finding_id, e.evidence_type, e.origin, e.document_id, d.title, d.doc_type,
	d.current_version, e.document_version, e.page_number, e.excerpt, e.location::text, e.contract_clause_id,
	k.contract_id, k.label, k.version, e.tax_rule_id, tr.title, e.transaction_id, e.movement_id, e.raw_record_id,
	e.reconciliation_item_id, e.note, e.hash::text, e.added_by, ab.full_name, e.added_at, e.revoked_at, e.revoked_by,
	rb.full_name, e.revoke_reason`

const evidenceFrom = `audit_evidences e
	LEFT JOIN documents d ON d.id = e.document_id
	LEFT JOIN contract_clauses k ON k.id = e.contract_clause_id
	LEFT JOIN tax_rules tr ON tr.id = e.tax_rule_id
	LEFT JOIN users ab ON ab.id = e.added_by
	LEFT JOIN users rb ON rb.id = e.revoked_by`

func scanEvidence(row pgx.Row) (*Evidence, error) {
	var (
		e                   Evidence
		docID               *uuid.UUID
		docTitle, docType   *string
		docCurrent          *int
		location            *string
		addedID, revokedID  *uuid.UUID
		addedName, revokedN *string
	)
	err := row.Scan(&e.ID, &e.FindingID, &e.EvidenceType, &e.Origin, &docID, &docTitle, &docType, &docCurrent,
		&e.DocumentVersion, &e.PageNumber, &e.Excerpt, &location, &e.ContractClauseID, &e.ContractID, &e.ClauseLabel,
		&e.ClauseVersion, &e.TaxRuleID, &e.TaxRuleTitle, &e.TransactionID, &e.MovementID, &e.RawRecordID,
		&e.ReconciliationItemID, &e.Note, &e.Hash, &addedID, &addedName, &e.AddedAt, &e.RevokedAt, &revokedID,
		&revokedN, &e.RevokeReason)
	if err != nil {
		return nil, err
	}
	if docID != nil && docTitle != nil && docType != nil && docCurrent != nil {
		e.Document = &DocumentRef{ID: *docID, Title: *docTitle, DocType: *docType, CurrentVersion: *docCurrent}
	}
	e.Location = json.RawMessage("null")
	if location != nil {
		e.Location = json.RawMessage(*location)
	}
	e.AddedBy, e.RevokedBy = userRef(addedID, addedName), userRef(revokedID, revokedN)
	e.Documentary = e.EvidenceType != "market_reference" && (docID != nil || e.ContractClauseID != nil || e.TaxRuleID != nil)
	return &e, nil
}

func listEvidencesTx(ctx context.Context, tx pgx.Tx, findingID uuid.UUID) ([]Evidence, error) {
	rows, err := tx.Query(ctx, `SELECT `+evidenceColumns+` FROM `+evidenceFrom+`
		WHERE e.audit_finding_id = $1 ORDER BY e.added_at, e.id`, findingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Evidence{}
	for rows.Next() {
		e, err := scanEvidence(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

func listHistoryTx(ctx context.Context, tx pgx.Tx, findingID uuid.UUID) ([]HistoryEvent, error) {
	rows, err := tx.Query(ctx, `
		SELECT h.id, h.event_type, h.from_classification, h.to_classification, h.from_status, h.to_status, h.rationale,
		       h.details::text, h.actor_user_id, u.full_name, h.actor_type, h.created_at
		  FROM audit_finding_history h LEFT JOIN users u ON u.id = h.actor_user_id
		 WHERE h.audit_finding_id = $1 ORDER BY h.created_at, h.seq`, findingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HistoryEvent{}
	for rows.Next() {
		var h HistoryEvent
		var details string
		var actorID *uuid.UUID
		var actorName *string
		if err := rows.Scan(&h.ID, &h.EventType, &h.FromClassification, &h.ToClassification, &h.FromStatus, &h.ToStatus,
			&h.Rationale, &details, &actorID, &actorName, &h.ActorType, &h.CreatedAt); err != nil {
			return nil, err
		}
		h.Details, h.Actor = json.RawMessage(details), userRef(actorID, actorName)
		out = append(out, h)
	}
	return out, rows.Err()
}

// adverse são as classificações que apontam para uma cobrança possivelmente incorreta.
var adverse = []string{engine.ClassDivergence, engine.ClassPossiblyUndue, engine.ClassDuplicated,
	engine.ClassAboveContract, engine.ClassTaxInconsistency}

func openAudit(status string) bool {
	return status == StatusInReview || status == StatusValidated || status == StatusRejected
}

// locksOf explica as travas de estado do achado (sem considerar permissão nem quem é o usuário).
func locksOf(f *Finding) Locks {
	lock := func(reasons ...string) Lock {
		out := Lock{Allowed: true, Reasons: []string{}}
		for _, r := range reasons {
			if r != "" {
				out.Allowed = false
				out.Reasons = append(out.Reasons, r)
			}
		}
		return out
	}
	when := func(cond bool, reason string) string {
		if cond {
			return reason
		}
		return ""
	}
	inactive := when(!f.Active, "O achado foi encerrado e não recebe mais decisões.")
	closedAudit := when(!openAudit(f.AuditStatus), "A auditoria não está em revisão (está em execução, aprovada ou encerrada).")
	disputed := when(f.DisputeID != nil, "O achado integra uma contestação em andamento.")
	approved := when(f.Status == FindingApproved, "O achado já foi aprovado; reabra-o para reclassificar.")
	return Locks{
		Classify: lock(inactive, closedAudit, disputed, approved),
		ConfirmIrregular: lock(inactive, closedAudit, disputed,
			when(f.Status != FindingReviewed, "Falta revisão humana registrada: o achado precisa ser classificado por um revisor antes (BR-044)."),
			when(f.Status == FindingReviewed && !oneOf(f.Classification, adverse),
				"A classificação revisada não aponta divergência: só divergência, possivelmente indevida, duplicada, acima da taxa contratada ou inconsistência tributária podem ser confirmadas como irregulares."),
			when(f.DocumentaryEvidences == 0, "Falta evidência documental anexada: documento, cláusula contratual ou norma (BR-044).")),
		Approve: lock(inactive, closedAudit, when(f.Status != FindingReviewed, "Só um achado revisado pode ser aprovado.")),
		Reject:  lock(inactive, closedAudit, when(f.Status != FindingReviewed, "Só um achado revisado pode ser devolvido ao revisor.")),
		Reopen: lock(inactive, closedAudit, disputed,
			when(f.Status == FindingPending, "O achado já aguarda revisão.")),
		AddEvidence: lock(inactive, when(f.AuditStatus == StatusClosed, "A auditoria está encerrada.")),
	}
}

func (s *Service) GetFinding(ctx context.Context, scope db.Scope, id uuid.UUID) (*FindingDetail, error) {
	var detail *FindingDetail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		detail, err = findingDetailTx(ctx, tx, id)
		return err
	})
	return detail, err
}

func findingDetailTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*FindingDetail, error) {
	f, err := getFindingTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	detail := &FindingDetail{Finding: *f, Locks: locksOf(f)}
	var calculation string
	if err := tx.QueryRow(ctx, `SELECT calculation::text FROM audit_findings WHERE id = $1`, id).Scan(&calculation); err != nil {
		return nil, err
	}
	detail.Calculation = json.RawMessage(calculation)
	if detail.Evidences, err = listEvidencesTx(ctx, tx, id); err != nil {
		return nil, err
	}
	if detail.History, err = listHistoryTx(ctx, tx, id); err != nil {
		return nil, err
	}
	if detail.StaleUses, err = staleUses(ctx, tx, id); err != nil {
		return nil, err
	}
	return detail, nil
}

// UseMailer liga o envio de e-mail. Sem ele, o módulo continua notificando só dentro da plataforma.
func (s *Service) UseMailer(m notify.Dispatcher) *Service {
	s.mailer = m
	return s
}
