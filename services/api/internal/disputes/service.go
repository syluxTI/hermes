package disputes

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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/audits"
	"github.com/sylux/hermes/services/api/internal/leakage"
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
	now      func() time.Time
	mailer   notify.Dispatcher
}

// UseMailer liga os avisos de contestação por e-mail.
func (s *Service) UseMailer(m notify.Dispatcher) *Service {
	s.mailer = m
	return s
}

func NewService(database *db.DB) *Service {
	return &Service{database: database, now: time.Now}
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

func (s *Service) entry(scope db.Scope, info RequestInfo, clientID uuid.UUID, action string, id uuid.UUID, before, after any) ops.Entry {
	return ops.Entry{ClientID: &clientID, ActorUserID: scope.UserID, Action: action, EntityType: "dispute",
		EntityID: id.String(), Before: before, After: after, IP: info.IP, UserAgent: info.UserAgent, RequestID: info.RequestID}
}

func (s *Service) today() string {
	return s.now().In(txfilter.Location()).Format(time.DateOnly)
}

func event(ctx context.Context, tx pgx.Tx, clientID, disputeID uuid.UUID, eventType string, payload any, actor *uuid.UUID) error {
	raw := []byte("{}")
	if payload != nil {
		var err error
		if raw, err = json.Marshal(payload); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO dispute_events (client_id, dispute_id, event_type, payload, actor_user_id)
		VALUES ($1, $2, $3, $4::jsonb, $5)`, clientID, disputeID, eventType, string(raw), actor); err != nil {
		return fmt.Errorf("gravação do evento da contestação falhou: %w", err)
	}
	return nil
}

func lockClient(ctx context.Context, tx pgx.Tx, clientID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('hermes.disputes:' || $1::text, 0))`, clientID.String())
	return err
}

// ---------------------------------------------------------------------------------------------
// Leitura

const disputeColumns = `d.id, d.client_id, c.legal_name, d.audit_id, a.code, d.company_id, co.legal_name, d.code, d.counterparty,
	d.grounds, d.claimed_amount::text, d.currency, d.status, d.deadline::text, d.owner_user_id, ow.full_name,
	d.created_by, cr.full_name, d.prepared_by, pr.full_name, d.prepared_at, d.authorized_by, au.full_name, d.authorized_at,
	d.authorization_note, d.dossier_hash::text, d.submitted_at, d.submitted_by, sb.full_name, d.sent_on::text, d.channel,
	d.channel_detail, d.protocol, d.recovered_amount::text, d.recovered_at, d.closed_at, d.closed_by, cl.full_name,
	d.close_outcome, d.close_reason,
	(SELECT count(*) FROM dispute_findings df WHERE df.dispute_id = d.id AND df.active), d.created_at, d.updated_at`

const disputeFrom = `disputes d
	JOIN clients c ON c.id = d.client_id
	JOIN audits a ON a.id = d.audit_id
	JOIN users cr ON cr.id = d.created_by
	LEFT JOIN companies co ON co.id = d.company_id
	LEFT JOIN users ow ON ow.id = d.owner_user_id
	LEFT JOIN users pr ON pr.id = d.prepared_by
	LEFT JOIN users au ON au.id = d.authorized_by
	LEFT JOIN users sb ON sb.id = d.submitted_by
	LEFT JOIN users cl ON cl.id = d.closed_by`

func ref(id *uuid.UUID, name *string) *UserRef {
	if id == nil {
		return nil
	}
	out := &UserRef{ID: *id}
	if name != nil {
		out.FullName = *name
	}
	return out
}

func scanDispute(row pgx.Row) (*Dispute, error) {
	var d Dispute
	var owner, prepared, authorized, submitted, closed *uuid.UUID
	var ownerName, preparedName, authorizedName, submittedName, closedName *string
	err := row.Scan(&d.ID, &d.ClientID, &d.ClientName, &d.AuditID, &d.AuditCode, &d.CompanyID, &d.CompanyName, &d.Code,
		&d.Counterparty, &d.Grounds, &d.ClaimedAmount, &d.Currency, &d.Status, &d.Deadline, &owner, &ownerName,
		&d.CreatedBy.ID, &d.CreatedBy.FullName, &prepared, &preparedName, &d.PreparedAt, &authorized, &authorizedName,
		&d.AuthorizedAt, &d.AuthorizationNote, &d.DossierHash, &d.SubmittedAt, &submitted, &submittedName, &d.SentOn,
		&d.Channel, &d.ChannelDetail, &d.Protocol, &d.RecoveredAmount, &d.RecoveredAt, &d.ClosedAt, &closed, &closedName,
		&d.CloseOutcome, &d.CloseReason, &d.FindingCount, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, err
	}
	d.Owner, d.PreparedBy, d.AuthorizedBy = ref(owner, ownerName), ref(prepared, preparedName), ref(authorized, authorizedName)
	d.SubmittedBy, d.ClosedBy = ref(submitted, submittedName), ref(closed, closedName)
	return &d, nil
}

func getTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Dispute, error) {
	d, err := scanDispute(tx.QueryRow(ctx, `SELECT `+disputeColumns+` FROM `+disputeFrom+` WHERE d.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

// lockDispute serializa as ações sobre as contestações do cliente e devolve o estado atual.
func lockDispute(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Dispute, error) {
	visible, err := getTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if err := lockClient(ctx, tx, visible.ClientID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM disputes WHERE id = $1 FOR UPDATE`, id); err != nil {
		return nil, err
	}
	return getTx(ctx, tx, id)
}

func (s *Service) List(ctx context.Context, scope db.Scope, f Filter) ([]Dispute, *httpx.Page, error) {
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, nil, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)
	var a args
	var conds []string
	if f.ClientID != nil {
		conds = append(conds, "d.client_id = "+a.add(*f.ClientID))
	}
	if f.AuditID != nil {
		conds = append(conds, "d.audit_id = "+a.add(*f.AuditID))
	}
	if len(f.Statuses) > 0 {
		conds = append(conds, "d.status = ANY("+a.add(f.Statuses)+"::text[])")
	}
	if f.CompanyID != nil {
		conds = append(conds, "d.company_id = "+a.add(*f.CompanyID))
	}
	if f.Currency != "" {
		conds = append(conds, "d.currency = "+a.add(f.Currency))
	}
	if f.SentFrom != nil {
		conds = append(conds, "d.sent_on >= "+a.add(*f.SentFrom)+"::date")
	}
	if f.SentTo != nil {
		conds = append(conds, "d.sent_on <= "+a.add(*f.SentTo)+"::date")
	}
	if f.HasRecovery != nil {
		if *f.HasRecovery {
			conds = append(conds, "d.recovered_amount > 0")
		} else {
			conds = append(conds, "d.recovered_amount = 0")
		}
	}
	recoveredOn := "(d.recovered_at AT TIME ZONE '" + txfilter.InstanceTimezone + "')::date"
	if f.RecoveredFrom != nil {
		conds = append(conds, recoveredOn+" >= "+a.add(*f.RecoveredFrom)+"::date")
	}
	if f.RecoveredTo != nil {
		conds = append(conds, recoveredOn+" <= "+a.add(*f.RecoveredTo)+"::date")
	}
	if cur != nil {
		conds = append(conds, "(d.created_at, d.id) < ("+a.add(cur.At)+", "+a.add(cur.ID)+")")
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	query := `SELECT ` + disputeColumns + ` FROM ` + disputeFrom + where + ` ORDER BY d.created_at DESC, d.id DESC LIMIT ` + a.add(limit+1)
	list := []Dispute{}
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, a.values...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDispute(rows)
			if err != nil {
				return err
			}
			list = append(list, *d)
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

func lock(reasons ...string) Lock {
	out := Lock{Allowed: true, Reasons: []string{}}
	for _, r := range reasons {
		if r != "" {
			out.Allowed = false
			out.Reasons = append(out.Reasons, r)
		}
	}
	return out
}

func when(cond bool, reason string) string {
	if cond {
		return reason
	}
	return ""
}

func firstReason(l Lock) string {
	if len(l.Reasons) == 0 {
		return ""
	}
	return l.Reasons[0]
}

// actionsOf explica o que o estado permite (sem considerar permissão nem quem é o usuário).
func actionsOf(d *Dispute, withoutEvidence int) Actions {
	editable := d.Status == StatusDraft || d.Status == StatusInternalReview
	afterSubmit := d.SubmittedAt != nil && d.Status != StatusClosed
	return Actions{
		Edit:         lock(when(!editable, "Só uma contestação em rascunho ou em revisão interna pode ser alterada.")),
		SendToReview: lock(when(d.Status != StatusDraft, "Só um rascunho pode ir para revisão interna.")),
		RequestAuthorization: lock(
			when(!editable, "A contestação já saiu da preparação."),
			when(editable && d.FindingCount == 0, "A contestação não tem achados."),
			when(editable && len([]rune(strings.TrimSpace(d.Grounds))) < minTextSize, "Falta a fundamentação da contestação."),
			when(editable && withoutEvidence > 0, fmt.Sprintf("%d achado(s) sem evidência documental anexada: o dossiê é congelado com as evidências (BR-094).", withoutEvidence))),
		Authorize: lock(when(d.Status != StatusAwaitingAuthorization, "A contestação não está aguardando autorização."),
			when(d.Status == StatusAwaitingAuthorization && withoutEvidence > 0,
				fmt.Sprintf("%d achado(s) sem evidência documental anexada.", withoutEvidence))),
		RefuseAuthorization: lock(when(d.Status != StatusAwaitingAuthorization, "A contestação não está aguardando autorização.")),
		Submit: lock(when(d.AuthorizedBy == nil, "Sem autorização registrada, o envio não pode ser registrado (BR-092)."),
			when(d.AuthorizedBy != nil && d.Status != StatusAuthorized, "O envio já foi registrado.")),
		RecordResponse: lock(when(!afterSubmit, "Só há resposta a registrar depois do envio.")),
		RecordRecovery: lock(when(!afterSubmit, "Só há recuperação a registrar depois do envio."),
			when(afterSubmit && d.Status == StatusRecovered, "O valor reclamado já foi integralmente recuperado.")),
		Close: lock(when(d.Status == StatusClosed, "A contestação já está encerrada.")),
	}
}

func withoutEvidenceTx(ctx context.Context, tx pgx.Tx, disputeID uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM dispute_findings df
		WHERE df.dispute_id = $1 AND df.active AND NOT audit_finding_has_documentary_evidence(df.audit_finding_id)`, disputeID).Scan(&n)
	return n, err
}

func detailTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Detail, error) {
	d, err := getTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	out := &Detail{Dispute: *d, Findings: []DisputeFinding{}, Events: []Event{}, Recoveries: []Recovery{},
		Dossier: json.RawMessage("null"), Automation: automationNotice}

	rows, err := tx.Query(ctx, `
		SELECT df.id, df.audit_finding_id, df.claimed_amount::text, df.recovered_amount::text, df.active, f.classification,
		       f.status, f.fee_type, f.occurred_on::text, f.charged_value::text, f.expected_value::text, f.currency, f.rationale,
		       (SELECT count(*) FROM audit_evidences e WHERE e.audit_finding_id = f.id AND e.revoked_at IS NULL), df.added_at
		  FROM dispute_findings df JOIN audit_findings f ON f.id = df.audit_finding_id
		 WHERE df.dispute_id = $1 ORDER BY df.active DESC, f.occurred_on, df.id`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var f DisputeFinding
		if err := rows.Scan(&f.ID, &f.AuditFindingID, &f.ClaimedAmount, &f.RecoveredAmount, &f.Active, &f.Classification,
			&f.FindingStatus, &f.FeeType, &f.OccurredOn, &f.ChargedValue, &f.ExpectedValue, &f.Currency, &f.Rationale,
			&f.EvidenceCount, &f.AddedAt); err != nil {
			rows.Close()
			return nil, err
		}
		out.Findings = append(out.Findings, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = tx.Query(ctx, `SELECT e.id, e.event_type, e.payload::text, e.actor_user_id, u.full_name, e.occurred_at
		FROM dispute_events e LEFT JOIN users u ON u.id = e.actor_user_id WHERE e.dispute_id = $1 ORDER BY e.occurred_at, e.seq`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var ev Event
		var payload string
		var actor *uuid.UUID
		var name *string
		if err := rows.Scan(&ev.ID, &ev.EventType, &payload, &actor, &name, &ev.OccurredAt); err != nil {
			rows.Close()
			return nil, err
		}
		ev.Payload, ev.Actor = json.RawMessage(payload), ref(actor, name)
		out.Events = append(out.Events, ev)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = tx.Query(ctx, `SELECT r.id, r.amount::text, r.currency, r.received_on::text, r.credit_transaction_id,
		r.credit_movement_id, r.evidence_document_id, r.allocations::text, r.note, r.recorded_by, u.full_name, r.recorded_at,
		r.reversed_at, r.reversed_by, ru.full_name, r.reversal_reason
		FROM dispute_recoveries r JOIN users u ON u.id = r.recorded_by LEFT JOIN users ru ON ru.id = r.reversed_by
		WHERE r.dispute_id = $1 ORDER BY r.recorded_at, r.seq`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r Recovery
		var allocations string
		var reversedBy *uuid.UUID
		var reversedName *string
		if err := rows.Scan(&r.ID, &r.Amount, &r.Currency, &r.ReceivedOn, &r.CreditTransactionID, &r.CreditMovementID,
			&r.EvidenceDocumentID, &allocations, &r.Note, &r.RecordedBy.ID, &r.RecordedBy.FullName, &r.RecordedAt,
			&r.ReversedAt, &reversedBy, &reversedName, &r.ReversalReason); err != nil {
			rows.Close()
			return nil, err
		}
		if err := json.Unmarshal([]byte(allocations), &r.Allocations); err != nil {
			rows.Close()
			return nil, err
		}
		r.ReversedBy = ref(reversedBy, reversedName)
		out.Recoveries = append(out.Recoveries, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var dossier *string
	var intact *bool
	if err := tx.QueryRow(ctx, `SELECT dossier::text,
		CASE WHEN dossier IS NULL THEN NULL
		     ELSE encode(sha256(convert_to(dossier::text, 'UTF8')), 'hex') = dossier_hash END
		FROM disputes WHERE id = $1`, id).Scan(&dossier, &intact); err != nil {
		return nil, err
	}
	if dossier != nil {
		out.Dossier = json.RawMessage(*dossier)
	}
	out.DossierIntact = intact
	missing, err := withoutEvidenceTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	out.Actions = actionsOf(d, missing)
	return out, nil
}

func (s *Service) Get(ctx context.Context, scope db.Scope, id uuid.UUID) (*Detail, error) {
	var out *Detail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = detailTx(ctx, tx, id)
		return err
	})
	return out, err
}

// ---------------------------------------------------------------------------------------------
// Preparação

type findingRow struct {
	id       uuid.UUID
	impact   decimal.Decimal
	currency string
}

func parseIDs(field string, raw []string, fields *[]httpx.FieldError) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	var out []uuid.UUID
	for _, item := range raw {
		id, err := uuid.Parse(strings.TrimSpace(item))
		if err != nil {
			*fields = append(*fields, httpx.FieldError{Field: field, Code: "invalid_uuid"})
			return nil
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// eligibleFindings confere que cada achado pode entrar na contestação: da mesma auditoria, vigente,
// aprovado, com classificação conclusiva, impacto positivo e fora de outra contestação.
func eligibleFindings(ctx context.Context, tx pgx.Tx, auditID uuid.UUID, ids []uuid.UUID, field string) ([]findingRow, error) {
	rows, err := tx.Query(ctx, `
		SELECT f.id, f.audit_id, f.active, f.status, f.classification, f.financial_impact::text, f.currency,
		       EXISTS (SELECT 1 FROM dispute_findings df WHERE df.audit_finding_id = f.id AND df.active)
		  FROM audit_findings f WHERE f.id = ANY($1) ORDER BY f.id FOR UPDATE OF f`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []findingRow
	for rows.Next() {
		var r findingRow
		var audit uuid.UUID
		var active, taken bool
		var status, classification string
		var impact *string
		if err := rows.Scan(&r.id, &audit, &active, &status, &classification, &impact, &r.currency, &taken); err != nil {
			return nil, err
		}
		switch {
		case audit != auditID:
			return nil, rule("finding_of_another_audit", field, "Todos os achados de uma contestação vêm da mesma auditoria.")
		case !active:
			return nil, rule("finding_inactive", field, "Um dos achados foi encerrado e não pode ser contestado.")
		case status != "approved":
			return nil, rule("finding_not_approved", field, "Só achados aprovados entram em contestação (BR-091).")
		case !oneOf(classification, DisputableClassifications):
			return nil, rule("finding_not_disputable", field,
				"Só achados com conclusão aprovada sustentam uma contestação: possivelmente indevida, acima da taxa contratada, duplicada ou irregularidade confirmada. Divergência identificada e ausência de base documental não são conclusão.")
		case impact == nil:
			return nil, rule("finding_without_impact", field, "Um dos achados não tem impacto financeiro apurado: não há valor a reclamar.")
		case taken:
			return nil, rule("finding_already_disputed", field, "Um dos achados já integra outra contestação: o mesmo valor não é reclamado duas vezes.")
		}
		r.impact = decimal.RequireFromString(*impact)
		if !r.impact.IsPositive() {
			return nil, rule("finding_without_impact", field, "Um dos achados não tem impacto financeiro positivo: não há valor a reclamar.")
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) != len(ids) {
		return nil, invalid(field, "not_found")
	}
	return out, nil
}

func linkFinding(ctx context.Context, tx pgx.Tx, clientID, disputeID uuid.UUID, code string, f findingRow, actor uuid.UUID) error {
	if _, err := tx.Exec(ctx, `INSERT INTO dispute_findings (client_id, dispute_id, audit_finding_id, claimed_amount, added_by)
		VALUES ($1, $2, $3, $4::numeric, $5)`, clientID, disputeID, f.id, f.impact.String(), actor); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.ConstraintName == "dispute_findings_active_finding_unique" {
			return rule("finding_already_disputed", "finding_ids", "Um dos achados já integra outra contestação.")
		}
		return fmt.Errorf("vínculo do achado à contestação falhou: %w", err)
	}
	if err := event(ctx, tx, clientID, disputeID, "finding_added",
		map[string]any{"audit_finding_id": f.id, "claimed_amount": f.impact.String(), "currency": f.currency}, &actor); err != nil {
		return err
	}
	return audits.RecordDisputeEventTx(ctx, tx, clientID, f.id, "dispute_linked",
		"Achado incluído na contestação "+code+".", map[string]any{"dispute_id": disputeID, "dispute_code": code}, &actor)
}

func parseDay(field string, raw *string, fields *[]httpx.FieldError) *string {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	text := strings.TrimSpace(*raw)
	if _, err := time.Parse(time.DateOnly, text); err != nil {
		*fields = append(*fields, httpx.FieldError{Field: field, Code: "invalid_date"})
		return nil
	}
	return &text
}

func parseOptionalID(field, raw string, fields *[]httpx.FieldError) *uuid.UUID {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		*fields = append(*fields, httpx.FieldError{Field: field, Code: "invalid_uuid"})
		return nil
	}
	return &id
}

func checkOwner(ctx context.Context, tx pgx.Tx, owner *uuid.UUID) error {
	if owner == nil {
		return nil
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND status = 'active')`, *owner).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return invalid("owner_user_id", "not_found")
	}
	return nil
}

// Create abre uma contestação a partir de achados aprovados de uma auditoria aprovada (BR-090).
func (s *Service) Create(ctx context.Context, scope db.Scope, req CreateRequest, info RequestInfo) (*Detail, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("contestação sem usuário identificado")
	}
	var fields []httpx.FieldError
	auditID := parseOptionalID("audit_id", req.AuditID, &fields)
	if strings.TrimSpace(req.AuditID) == "" {
		fields = append(fields, httpx.FieldError{Field: "audit_id", Code: "required"})
	}
	ids := parseIDs("finding_ids", req.FindingIDs, &fields)
	if len(req.FindingIDs) == 0 {
		fields = append(fields, httpx.FieldError{Field: "finding_ids", Code: "required"})
	}
	counterparty := strings.TrimSpace(req.Counterparty)
	if counterparty == "" {
		fields = append(fields, httpx.FieldError{Field: "counterparty", Code: "required"})
	} else if len(counterparty) > 200 {
		fields = append(fields, httpx.FieldError{Field: "counterparty", Code: "too_long"})
	}
	grounds := strings.TrimSpace(req.Grounds)
	if len(grounds) > 20000 {
		fields = append(fields, httpx.FieldError{Field: "grounds", Code: "too_long"})
	}
	deadline := parseDay("deadline", req.Deadline, &fields)
	owner := parseOptionalID("owner_user_id", req.OwnerUserID, &fields)
	if len(fields) > 0 {
		return nil, fields, nil
	}

	var out *Detail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var clientID uuid.UUID
		var companyID *uuid.UUID
		var status string
		var approved bool
		err := tx.QueryRow(ctx, `SELECT client_id, company_id, status, approved_by IS NOT NULL FROM audits WHERE id = $1`,
			*auditID).Scan(&clientID, &companyID, &status, &approved)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("audit_id", "not_found")
		}
		if err != nil {
			return err
		}
		// BR-090: contestação nasce de auditoria aprovada.
		if !approved || (status != audits.StatusApproved && status != audits.StatusClosed) {
			return rule("audit_not_approved", "audit_id", "Contestação nasce de uma auditoria aprovada (BR-090). Esta auditoria ainda não foi aprovada.")
		}
		if err := lockClient(ctx, tx, clientID); err != nil {
			return err
		}
		if err := checkOwner(ctx, tx, owner); err != nil {
			return err
		}
		findings, err := eligibleFindings(ctx, tx, *auditID, ids, "finding_ids")
		if err != nil {
			return err
		}
		total := decimal.Zero
		for _, f := range findings {
			if f.currency != findings[0].currency {
				return rule("mixed_currencies", "finding_ids", "Os achados de uma contestação têm de estar na mesma moeda: valores em moedas diferentes não são somados.")
			}
			total = total.Add(f.impact)
		}
		id := uuid.New()
		var code string
		if err := tx.QueryRow(ctx, `
			INSERT INTO disputes (id, client_id, audit_id, company_id, counterparty, grounds, claimed_amount, currency, deadline,
			        owner_user_id, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7::numeric, $8, $9::date, $10, $11) RETURNING code`,
			id, clientID, *auditID, companyID, counterparty, grounds, total.String(), findings[0].currency, deadline, owner,
			*scope.UserID).Scan(&code); err != nil {
			return fmt.Errorf("gravação da contestação falhou: %w", err)
		}
		if err := event(ctx, tx, clientID, id, "created", map[string]any{"audit_id": auditID, "counterparty": counterparty,
			"claimed_amount": total.String(), "currency": findings[0].currency, "finding_count": len(findings)}, scope.UserID); err != nil {
			return err
		}
		for _, f := range findings {
			if err := linkFinding(ctx, tx, clientID, id, code, f, *scope.UserID); err != nil {
				return err
			}
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, clientID, "disputes.created", id, nil, map[string]any{
			"code": code, "audit_id": auditID, "counterparty": counterparty, "claimed_amount": total.String(),
			"currency": findings[0].currency, "finding_ids": ids})); err != nil {
			return err
		}
		out, err = detailTx(ctx, tx, id)
		return err
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	return out, nil, nil
}

// Update altera a contestação enquanto ela está em preparação.
func (s *Service) Update(ctx context.Context, scope db.Scope, id uuid.UUID, req UpdateRequest, info RequestInfo) (*Detail, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("contestação sem usuário identificado")
	}
	var fields []httpx.FieldError
	add := parseIDs("add_finding_ids", req.AddFindingIDs, &fields)
	remove := parseIDs("remove_finding_ids", req.RemoveFindingIDs, &fields)
	deadline := parseDay("deadline", req.Deadline, &fields)
	var owner *uuid.UUID
	if req.OwnerUserID != nil {
		owner = parseOptionalID("owner_user_id", *req.OwnerUserID, &fields)
	}
	if req.Counterparty != nil {
		if text := strings.TrimSpace(*req.Counterparty); text == "" {
			fields = append(fields, httpx.FieldError{Field: "counterparty", Code: "required"})
		} else if len(text) > 200 {
			fields = append(fields, httpx.FieldError{Field: "counterparty", Code: "too_long"})
		}
	}
	if req.Grounds != nil && len(*req.Grounds) > 20000 {
		fields = append(fields, httpx.FieldError{Field: "grounds", Code: "too_long"})
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}
	var out *Detail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		d, err := lockDispute(ctx, tx, id)
		if err != nil {
			return err
		}
		if d.Status != StatusDraft && d.Status != StatusInternalReview {
			return conflict("dispute_locked", "Só uma contestação em rascunho ou em revisão interna pode ser alterada. Depois da autorização o dossiê está congelado (BR-094).")
		}
		if err := checkOwner(ctx, tx, owner); err != nil {
			return err
		}
		changes := map[string]any{}
		counterparty, grounds := d.Counterparty, d.Grounds
		if req.Counterparty != nil && strings.TrimSpace(*req.Counterparty) != d.Counterparty {
			counterparty = strings.TrimSpace(*req.Counterparty)
			changes["counterparty"] = counterparty
		}
		if req.Grounds != nil && strings.TrimSpace(*req.Grounds) != d.Grounds {
			grounds = strings.TrimSpace(*req.Grounds)
			changes["grounds_changed"] = true
		}
		newDeadline := d.Deadline
		if req.ClearDeadline {
			newDeadline = nil
			changes["deadline"] = nil
		} else if deadline != nil {
			newDeadline = deadline
			changes["deadline"] = *deadline
		}
		var ownerID *uuid.UUID
		if d.Owner != nil {
			ownerID = &d.Owner.ID
		}
		if req.OwnerUserID != nil {
			ownerID = owner
			changes["owner_user_id"] = owner
		}
		for _, fid := range remove {
			tag, err := tx.Exec(ctx, `UPDATE dispute_findings SET active = false, removed_by = $3, removed_at = now()
				WHERE dispute_id = $1 AND audit_finding_id = $2 AND active`, id, fid, *scope.UserID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return invalid("remove_finding_ids", "not_found")
			}
			if err := event(ctx, tx, d.ClientID, id, "finding_removed", map[string]any{"audit_finding_id": fid}, scope.UserID); err != nil {
				return err
			}
			if err := audits.RecordDisputeEventTx(ctx, tx, d.ClientID, fid, "dispute_unlinked",
				"Achado retirado da contestação "+d.Code+".", map[string]any{"dispute_id": id, "dispute_code": d.Code}, scope.UserID); err != nil {
				return err
			}
		}
		if len(add) > 0 {
			findings, err := eligibleFindings(ctx, tx, d.AuditID, add, "add_finding_ids")
			if err != nil {
				return err
			}
			for _, f := range findings {
				if f.currency != d.Currency {
					return rule("mixed_currencies", "add_finding_ids", "Os achados de uma contestação têm de estar na mesma moeda.")
				}
				if err := linkFinding(ctx, tx, d.ClientID, id, d.Code, f, *scope.UserID); err != nil {
					return err
				}
			}
		}
		var total string
		var count int
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(claimed_amount), 0)::text, count(*) FROM dispute_findings
			WHERE dispute_id = $1 AND active`, id).Scan(&total, &count); err != nil {
			return err
		}
		if count == 0 {
			return rule("dispute_without_findings", "remove_finding_ids", "A contestação precisa de ao menos um achado. Para desistir dela, encerre-a como retirada.")
		}
		if total != d.ClaimedAmount {
			changes["claimed_amount"] = total
		}
		if len(changes) == 0 && len(add) == 0 && len(remove) == 0 {
			out, err = detailTx(ctx, tx, id)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE disputes SET counterparty = $2, grounds = $3, deadline = $4::date, owner_user_id = $5,
			claimed_amount = $6::numeric WHERE id = $1`, id, counterparty, grounds, newDeadline, ownerID, total); err != nil {
			return fmt.Errorf("alteração da contestação falhou: %w", err)
		}
		if err := event(ctx, tx, d.ClientID, id, "updated", changes, scope.UserID); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, d.ClientID, "disputes.updated", id,
			map[string]any{"counterparty": d.Counterparty, "claimed_amount": d.ClaimedAmount, "deadline": d.Deadline},
			map[string]any{"changes": changes, "added": add, "removed": remove})); err != nil {
			return err
		}
		out, err = detailTx(ctx, tx, id)
		return err
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	return out, nil, nil
}

// transition aplica uma mudança simples de estado, com evento e trilha.
func (s *Service) transition(ctx context.Context, scope db.Scope, id uuid.UUID, info RequestInfo, action, eventType string,
	do func(ctx context.Context, tx pgx.Tx, d *Dispute) (payload map[string]any, err error)) (*Detail, error) {
	if scope.UserID == nil {
		return nil, errors.New("contestação sem usuário identificado")
	}
	var out *Detail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		d, err := lockDispute(ctx, tx, id)
		if err != nil {
			return err
		}
		payload, err := do(ctx, tx, d)
		if err != nil {
			return err
		}
		if err := event(ctx, tx, d.ClientID, id, eventType, payload, scope.UserID); err != nil {
			return err
		}
		out, err = detailTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, d.ClientID, action, id,
			map[string]any{"status": d.Status}, map[string]any{"status": out.Status, "details": payload})); err != nil {
			return err
		}
		return s.mailTransition(ctx, tx, d, out, action, scope)
	})
	return out, err
}

// mailTransition manda e-mail só nas três transições que mudam o que a contraparte sabe: autorização,
// envio e resposta registrada. As demais ficam na notificação interna, para não transformar o fluxo
// de uma contestação em enxurrada de e-mail.
func (s *Service) mailTransition(ctx context.Context, tx pgx.Tx, d *Dispute, out *Detail, action string, scope db.Scope) error {
	if s.mailer == nil {
		return nil
	}
	var template string
	switch action {
	case "disputes.authorized":
		template = "dispute.authorized"
	case "disputes.submitted":
		template = "dispute.submitted"
	case "disputes.response_recorded":
		template = "dispute.event"
	default:
		return nil
	}
	actor := "a equipe"
	if scope.UserID != nil {
		var name string
		if err := tx.QueryRow(ctx, `SELECT full_name FROM users WHERE id = $1`, *scope.UserID).Scan(&name); err == nil {
			actor = name
		}
	}
	return s.mailer.EnqueueToClientTx(ctx, tx, d.ClientID, "disputes.read", notify.Request{
		Template:   template,
		EntityType: "dispute",
		EntityID:   d.ID.String(),
		Vars:       map[string]string{"counterparty": d.Counterparty, "actor": actor},
		Facts: []notify.Fact{
			{Label: "Contestação", Value: out.Code, Mono: true},
			{Label: "Contraparte", Value: d.Counterparty},
			{Label: "Situação", Value: out.Status},
		},
		ActionPath:     "/auditorias/contestacoes/" + d.ID.String(),
		IdempotencyKey: template + ":" + d.ID.String() + ":" + out.Status,
	})
}

// SendToReview leva o rascunho à revisão interna.
func (s *Service) SendToReview(ctx context.Context, scope db.Scope, id uuid.UUID, note string, info RequestInfo) (*Detail, error) {
	return s.transition(ctx, scope, id, info, "disputes.sent_to_review", "sent_to_internal_review",
		func(ctx context.Context, tx pgx.Tx, d *Dispute) (map[string]any, error) {
			if d.Status != StatusDraft {
				return nil, conflict("invalid_status", "Só um rascunho pode ir para revisão interna.")
			}
			_, err := tx.Exec(ctx, `UPDATE disputes SET status = 'internal_review' WHERE id = $1`, id)
			return map[string]any{"note": strings.TrimSpace(note)}, err
		})
}

// RequestAuthorization conclui a preparação e pede a autorização de outra pessoa.
func (s *Service) RequestAuthorization(ctx context.Context, scope db.Scope, id uuid.UUID, note string, info RequestInfo) (*Detail, error) {
	return s.transition(ctx, scope, id, info, "disputes.authorization_requested", "authorization_requested",
		func(ctx context.Context, tx pgx.Tx, d *Dispute) (map[string]any, error) {
			missing, err := withoutEvidenceTx(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			if l := actionsOf(d, missing).RequestAuthorization; !l.Allowed {
				if d.Status != StatusDraft && d.Status != StatusInternalReview {
					return nil, conflict("invalid_status", firstReason(l))
				}
				return nil, rule("dispute_incomplete", "", strings.Join(l.Reasons, " "))
			}
			_, err = tx.Exec(ctx, `UPDATE disputes SET status = 'awaiting_authorization', prepared_by = $2, prepared_at = now()
				WHERE id = $1`, id, *scope.UserID)
			return map[string]any{"note": strings.TrimSpace(note), "claimed_amount": d.ClaimedAmount, "currency": d.Currency}, err
		})
}

// preparers são todos os que criaram, editaram ou prepararam a contestação: nenhum deles a autoriza.
func preparers(ctx context.Context, tx pgx.Tx, id uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT created_by FROM disputes WHERE id = $1
		UNION SELECT prepared_by FROM disputes WHERE id = $1 AND prepared_by IS NOT NULL
		UNION SELECT actor_user_id FROM dispute_events WHERE dispute_id = $1 AND actor_user_id IS NOT NULL
		         AND event_type IN ('created', 'updated', 'finding_added', 'finding_removed', 'sent_to_internal_review',
		                            'authorization_requested')`, id)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]bool{}
	for _, u := range ids {
		out[u] = true
	}
	return out, nil
}

const dossierSQL = `
	SELECT jsonb_build_object(
	    'schema', 'hermes.dispute_dossier/1',
	    'dispute', jsonb_build_object('id', d.id, 'code', d.code, 'counterparty', d.counterparty, 'grounds', d.grounds,
	        'claimed_amount', d.claimed_amount::text, 'currency', d.currency, 'created_by', d.created_by,
	        'prepared_by', d.prepared_by, 'prepared_at', d.prepared_at),
	    'audit', jsonb_build_object('id', a.id, 'code', a.code, 'period_start', a.period_start, 'period_end', a.period_end,
	        'engine_version', a.engine_version, 'ruleset_version', a.ruleset_version, 'result_hash', a.result_hash,
	        'approved_by', a.approved_by, 'approved_at', a.approved_at),
	    'findings', (
	        SELECT jsonb_agg(jsonb_build_object(
	            'id', f.id, 'fact_key', f.fact_key, 'transaction_id', f.transaction_id, 'payment_fee_id', f.payment_fee_id,
	            'occurred_on', f.occurred_on, 'fee_type', f.fee_type, 'classification', f.classification,
	            'expected_value', f.expected_value::text, 'charged_value', f.charged_value::text,
	            'difference_value', f.difference_value::text, 'currency', f.currency, 'origin', f.origin,
	            'rule_key', f.rule_key, 'rule_version', f.rule_version, 'reference_document_id', f.reference_document_id,
	            'data_source', f.data_source, 'confidence', f.confidence::text, 'financial_impact', f.financial_impact::text,
	            'rationale', f.rationale, 'limitations', f.limitations, 'requires_validation', f.requires_validation,
	            'expected_source', f.expected_source, 'contract_id', f.contract_id, 'contract_clause_id', f.contract_clause_id,
	            'reviewed_by', f.reviewed_by, 'reviewed_at', f.reviewed_at, 'review_rationale', f.review_rationale,
	            'approved_by', f.approved_by, 'approved_at', f.approved_at, 'claimed_amount', df.claimed_amount::text,
	            'result_hash', f.result_hash,
	            'evidences', (
	                SELECT coalesce(jsonb_agg(jsonb_build_object(
	                    'id', e.id, 'evidence_type', e.evidence_type, 'origin', e.origin, 'document_id', e.document_id,
	                    'document_version', e.document_version, 'document_checksum_sha256', dv.checksum_sha256,
	                    'page_number', e.page_number, 'excerpt', e.excerpt, 'contract_clause_id', e.contract_clause_id,
	                    'tax_rule_id', e.tax_rule_id, 'transaction_id', e.transaction_id, 'movement_id', e.movement_id,
	                    'raw_record_id', e.raw_record_id, 'reconciliation_item_id', e.reconciliation_item_id,
	                    'note', e.note, 'hash', e.hash, 'added_by', e.added_by, 'added_at', e.added_at) ORDER BY e.hash), '[]'::jsonb)
	                  FROM audit_evidences e
	                  LEFT JOIN document_versions dv ON dv.document_id = e.document_id AND dv.version = e.document_version
	                 WHERE e.audit_finding_id = f.id AND e.revoked_at IS NULL)) ORDER BY f.fact_key)
	          FROM dispute_findings df JOIN audit_findings f ON f.id = df.audit_finding_id
	         WHERE df.dispute_id = d.id AND df.active))
	  FROM disputes d JOIN audits a ON a.id = d.audit_id WHERE d.id = $1`

// Authorize autoriza a contestação e congela o dossiê por hash (BR-093, BR-094). mfaEnabled diz se quem
// autoriza tem segundo fator ativo: sem ele, não há autorização.
func (s *Service) Authorize(ctx context.Context, scope db.Scope, id uuid.UUID, note string, mfaEnabled bool, info RequestInfo) (*Detail, error) {
	return s.transition(ctx, scope, id, info, "disputes.authorized", "authorized",
		func(ctx context.Context, tx pgx.Tx, d *Dispute) (map[string]any, error) {
			if !mfaEnabled {
				return nil, &ForbiddenError{Code: "mfa_required", Detail: "Autorizar contestação exige autenticação em dois fatores ativa na sua conta."}
			}
			if d.Status != StatusAwaitingAuthorization {
				return nil, conflict("invalid_status", "A contestação não está aguardando autorização.")
			}
			// BR-093: quem prepara não autoriza.
			involved, err := preparers(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			if involved[*scope.UserID] {
				return nil, rule("segregation_of_duties", "", "Você participou da preparação desta contestação. Quem prepara não autoriza (BR-093): a autorização cabe a outra pessoa.")
			}
			// O que foi aprovado na preparação precisa continuar valendo no instante da autorização.
			var stale, missing int
			if err := tx.QueryRow(ctx, `
				SELECT count(*) FILTER (WHERE NOT f.active OR f.status <> 'approved' OR NOT (f.classification = ANY($2::text[]))),
				       count(*) FILTER (WHERE NOT audit_finding_has_documentary_evidence(f.id))
				  FROM dispute_findings df JOIN audit_findings f ON f.id = df.audit_finding_id
				 WHERE df.dispute_id = $1 AND df.active`, id, DisputableClassifications).Scan(&stale, &missing); err != nil {
				return nil, err
			}
			if stale > 0 {
				return nil, rule("findings_changed", "", fmt.Sprintf("%d achado(s) deixaram de estar aprovados desde a preparação. Devolva a contestação à preparação.", stale))
			}
			if missing > 0 {
				return nil, rule("evidence_required", "", fmt.Sprintf("%d achado(s) sem evidência documental anexada: o dossiê é congelado com as evidências (BR-094).", missing))
			}
			var hash string
			err = tx.QueryRow(ctx, `
				WITH built AS (`+dossierSQL+`)
				UPDATE disputes SET status = 'authorized', authorized_by = $2, authorized_at = now(), authorization_note = $3,
				       dossier = (SELECT jsonb_build_object FROM built),
				       dossier_hash = encode(sha256(convert_to((SELECT jsonb_build_object FROM built)::text, 'UTF8')), 'hex')
				 WHERE id = $1 RETURNING dossier_hash::text`, id, *scope.UserID, nullable(note)).Scan(&hash)
			if err != nil {
				var pg *pgconn.PgError
				if errors.As(err, &pg) && pg.ConstraintName == "disputes_segregation_check" {
					return nil, rule("segregation_of_duties", "", "Quem prepara não autoriza (BR-093).")
				}
				return nil, fmt.Errorf("autorização da contestação falhou: %w", err)
			}
			return map[string]any{"note": strings.TrimSpace(note), "dossier_hash": hash, "claimed_amount": d.ClaimedAmount,
				"currency": d.Currency}, nil
		})
}

func nullable(value string) *string {
	text := strings.TrimSpace(value)
	if text == "" {
		return nil
	}
	return &text
}

// RefuseAuthorization devolve a contestação à preparação, com o motivo.
func (s *Service) RefuseAuthorization(ctx context.Context, scope db.Scope, id uuid.UUID, reason string, info RequestInfo) (*Detail, error) {
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) < minTextSize {
		return nil, rule("reason_required", "reason", "Informe o motivo da recusa (ao menos 10 caracteres).")
	}
	return s.transition(ctx, scope, id, info, "disputes.authorization_refused", "authorization_refused",
		func(ctx context.Context, tx pgx.Tx, d *Dispute) (map[string]any, error) {
			if d.Status != StatusAwaitingAuthorization {
				return nil, conflict("invalid_status", "A contestação não está aguardando autorização.")
			}
			_, err := tx.Exec(ctx, `UPDATE disputes SET status = 'draft', prepared_by = NULL, prepared_at = NULL WHERE id = $1`, id)
			return map[string]any{"reason": reason}, err
		})
}

func findingIDs(ctx context.Context, tx pgx.Tx, disputeID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT audit_finding_id FROM dispute_findings WHERE dispute_id = $1 AND active ORDER BY audit_finding_id`, disputeID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// Submit registra que um humano enviou a contestação, por fora do sistema. Nada é enviado pelo Hermes
// (BR-092): sem autorização anterior não há registro de envio, e o único canal é o manual.
func (s *Service) Submit(ctx context.Context, scope db.Scope, id uuid.UUID, req SubmitRequest, info RequestInfo) (*Detail, []httpx.FieldError, error) {
	var fields []httpx.FieldError
	if channel := strings.TrimSpace(req.Channel); channel != "" && channel != ChannelManual {
		return nil, nil, rule("no_automatic_submission", "channel",
			"O Hermes não envia contestações: não existe canal integrado. Envie por fora do sistema e registre o envio com o canal \"manual\".")
	}
	detail := strings.TrimSpace(req.ChannelDetail)
	if detail == "" {
		fields = append(fields, httpx.FieldError{Field: "channel_detail", Code: "required"})
	} else if len(detail) > 500 {
		fields = append(fields, httpx.FieldError{Field: "channel_detail", Code: "too_long"})
	}
	sentOn := parseDay("sent_on", &req.SentOn, &fields)
	if strings.TrimSpace(req.SentOn) == "" {
		fields = append(fields, httpx.FieldError{Field: "sent_on", Code: "required"})
	} else if sentOn != nil && *sentOn > s.today() {
		fields = append(fields, httpx.FieldError{Field: "sent_on", Code: "in_the_future"})
	}
	protocol := strings.TrimSpace(req.Protocol)
	if len(protocol) > 200 {
		fields = append(fields, httpx.FieldError{Field: "protocol", Code: "too_long"})
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}
	out, err := s.transition(ctx, scope, id, info, "disputes.submitted", "submitted",
		func(ctx context.Context, tx pgx.Tx, d *Dispute) (map[string]any, error) {
			if d.AuthorizedBy == nil || d.AuthorizedAt == nil {
				return nil, conflict("authorization_required", "Esta contestação não foi autorizada. Sem autorização registrada, o envio não pode ser registrado (BR-092).")
			}
			if d.Status != StatusAuthorized {
				return nil, conflict("invalid_status", "O envio desta contestação já foi registrado.")
			}
			if *sentOn < d.AuthorizedAt.In(txfilter.Location()).Format(time.DateOnly) {
				return nil, invalid("sent_on", "before_authorization")
			}
			if _, err := tx.Exec(ctx, `UPDATE disputes SET status = 'submitted', submitted_at = now(), submitted_by = $2,
				sent_on = $3::date, channel = 'manual', channel_detail = $4, protocol = $5 WHERE id = $1`,
				id, *scope.UserID, *sentOn, detail, nullable(protocol)); err != nil {
				return nil, fmt.Errorf("registro do envio falhou: %w", err)
			}
			ids, err := findingIDs(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			if err := leakage.MarkDisputedTx(ctx, tx, d.ClientID, ids, id, scope.UserID,
				"Contestação "+d.Code+" enviada à contraparte."); err != nil {
				return nil, err
			}
			return map[string]any{"channel": ChannelManual, "channel_detail": detail, "sent_on": *sentOn,
				"protocol": nullable(protocol), "note": strings.TrimSpace(req.Note), "sent_by_system": false}, nil
		})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	return out, nil, nil
}

// AddEvent registra uma resposta da contraparte ou uma anotação de acompanhamento.
func (s *Service) AddEvent(ctx context.Context, scope db.Scope, id uuid.UUID, req EventRequest, info RequestInfo) (*Detail, []httpx.FieldError, error) {
	var fields []httpx.FieldError
	eventType := strings.TrimSpace(req.EventType)
	if eventType != "response_recorded" && eventType != "note" {
		fields = append(fields, httpx.FieldError{Field: "event_type", Code: "invalid_value"})
	}
	description := strings.TrimSpace(req.Description)
	if len([]rune(description)) < minTextSize {
		fields = append(fields, httpx.FieldError{Field: "description", Code: "required"})
	} else if len(description) > 8000 {
		fields = append(fields, httpx.FieldError{Field: "description", Code: "too_long"})
	}
	outcome := strings.TrimSpace(req.Outcome)
	if eventType == "response_recorded" && !oneOf(outcome, ResponseOutcomes) {
		fields = append(fields, httpx.FieldError{Field: "outcome", Code: "invalid_value"})
	}
	documentID := parseOptionalID("document_id", req.DocumentID, &fields)
	occurredOn := parseDay("occurred_on", &req.OccurredOn, &fields)
	if occurredOn != nil && *occurredOn > s.today() {
		fields = append(fields, httpx.FieldError{Field: "occurred_on", Code: "in_the_future"})
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}
	action := "disputes.note_added"
	if eventType == "response_recorded" {
		action = "disputes.response_recorded"
	}
	out, err := s.transition(ctx, scope, id, info, action, eventType,
		func(ctx context.Context, tx pgx.Tx, d *Dispute) (map[string]any, error) {
			if d.Status == StatusClosed {
				return nil, conflict("dispute_closed", "A contestação está encerrada.")
			}
			if documentID != nil {
				var ok bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1 AND client_id = $2 AND purged_at IS NULL)`,
					*documentID, d.ClientID).Scan(&ok); err != nil {
					return nil, err
				}
				if !ok {
					return nil, invalid("document_id", "not_found")
				}
			}
			payload := map[string]any{"description": description, "document_id": documentID, "occurred_on": occurredOn}
			if eventType == "note" {
				return payload, nil
			}
			if d.SubmittedAt == nil {
				return nil, conflict("not_submitted", "Só há resposta a registrar depois do envio.")
			}
			payload["outcome"] = outcome
			status := d.Status
			switch {
			case outcome == "rejected" && (d.Status == StatusSubmitted || d.Status == StatusInProgress):
				status = StatusRejected
			case d.Status == StatusSubmitted || (d.Status == StatusRejected && outcome != "rejected"):
				status = StatusInProgress
			}
			if status != d.Status {
				if _, err := tx.Exec(ctx, `UPDATE disputes SET status = $2 WHERE id = $1`, id, status); err != nil {
					return nil, err
				}
			}
			return payload, nil
		})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	return out, nil, nil
}

func parseMoney(field, raw string, fields *[]httpx.FieldError) *decimal.Decimal {
	value, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil || !value.IsPositive() || value.Exponent() < -6 || value.NumDigits() > 20 {
		*fields = append(*fields, httpx.FieldError{Field: field, Code: "invalid_amount"})
		return nil
	}
	return &value
}

type findingBalance struct {
	rowID     uuid.UUID
	findingID uuid.UUID
	claimed   decimal.Decimal
	recovered decimal.Decimal
}

func balances(ctx context.Context, tx pgx.Tx, disputeID uuid.UUID) ([]findingBalance, error) {
	rows, err := tx.Query(ctx, `SELECT id, audit_finding_id, claimed_amount::text, recovered_amount::text FROM dispute_findings
		WHERE dispute_id = $1 AND active ORDER BY audit_finding_id FOR UPDATE`, disputeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []findingBalance
	for rows.Next() {
		var b findingBalance
		var claimed, recovered string
		if err := rows.Scan(&b.rowID, &b.findingID, &claimed, &recovered); err != nil {
			return nil, err
		}
		b.claimed, b.recovered = decimal.RequireFromString(claimed), decimal.RequireFromString(recovered)
		out = append(out, b)
	}
	return out, rows.Err()
}

// refreshRecovered recalcula o total recuperado e o estado da contestação a partir das recuperações vigentes.
func refreshRecovered(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		UPDATE disputes d
		   SET recovered_amount = t.total,
		       recovered_at = CASE WHEN t.total > 0 THEN coalesce(d.recovered_at, now()) END,
		       status = CASE WHEN d.status = 'closed' THEN d.status
		                     WHEN t.total >= d.claimed_amount THEN 'recovered'
		                     WHEN t.total > 0 THEN 'partially_recovered'
		                     WHEN d.status IN ('recovered', 'partially_recovered') THEN 'in_progress'
		                     ELSE d.status END
		  FROM (SELECT coalesce(sum(amount), 0) AS total FROM dispute_recoveries WHERE dispute_id = $1 AND reversed_at IS NULL) t
		 WHERE d.id = $1`, id)
	return err
}

// RecordRecovery registra um valor recuperado, sempre com comprovação (BR-096), e atualiza o estágio
// do achado de vazamento correspondente. Repetir com a mesma chave de idempotência não registra de novo.
func (s *Service) RecordRecovery(ctx context.Context, scope db.Scope, id uuid.UUID, req RecoveryRequest, idempotencyKey string,
	info RequestInfo) (*Detail, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("recuperação sem usuário identificado")
	}
	var fields []httpx.FieldError
	key := strings.TrimSpace(idempotencyKey)
	if key == "" || len(key) > 200 {
		fields = append(fields, httpx.FieldError{Field: "Idempotency-Key", Code: "required"})
	}
	amount := parseMoney("amount", req.Amount, &fields)
	receivedOn := parseDay("received_on", &req.ReceivedOn, &fields)
	if strings.TrimSpace(req.ReceivedOn) == "" {
		fields = append(fields, httpx.FieldError{Field: "received_on", Code: "required"})
	} else if receivedOn != nil && *receivedOn > s.today() {
		fields = append(fields, httpx.FieldError{Field: "received_on", Code: "in_the_future"})
	}
	creditTx := parseOptionalID("credit_transaction_id", req.CreditTransactionID, &fields)
	creditMov := parseOptionalID("credit_movement_id", req.CreditMovementID, &fields)
	document := parseOptionalID("evidence_document_id", req.EvidenceDocumentID, &fields)
	// BR-096: sem comprovação não há valor recuperado.
	if creditTx == nil && creditMov == nil && document == nil && len(fields) == 0 {
		fields = append(fields, httpx.FieldError{Field: "evidence_document_id", Code: "proof_required"})
	}
	type alloc struct {
		finding uuid.UUID
		amount  decimal.Decimal
	}
	var allocs []alloc
	for _, item := range req.Allocations {
		fid, err := uuid.Parse(strings.TrimSpace(item.AuditFindingID))
		if err != nil {
			fields = append(fields, httpx.FieldError{Field: "allocations", Code: "invalid_uuid"})
			break
		}
		value := parseMoney("allocations", item.Amount, &fields)
		if value == nil {
			break
		}
		allocs = append(allocs, alloc{finding: fid, amount: *value})
	}
	note := strings.TrimSpace(req.Note)
	if len(note) > 4000 {
		fields = append(fields, httpx.FieldError{Field: "note", Code: "too_long"})
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}

	var out *Detail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		d, err := lockDispute(ctx, tx, id)
		if err != nil {
			return err
		}
		var previous *string
		err = tx.QueryRow(ctx, `SELECT amount::text FROM dispute_recoveries WHERE dispute_id = $1 AND idempotency_key = $2`,
			id, key).Scan(&previous)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if previous != nil {
			if !decimal.RequireFromString(*previous).Equal(*amount) {
				return conflict("idempotency_conflict", "Esta chave de idempotência já foi usada com outro valor.")
			}
			out, err = detailTx(ctx, tx, id)
			return err
		}
		if d.SubmittedAt == nil || d.Status == StatusClosed {
			return conflict("invalid_status", "Só há recuperação a registrar em uma contestação enviada e não encerrada.")
		}
		check := func(field, query string, proof *uuid.UUID) error {
			if proof == nil {
				return nil
			}
			var ok bool
			if err := tx.QueryRow(ctx, query, *proof, d.ClientID, d.Currency).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return invalid(field, "not_found")
			}
			return nil
		}
		if err := check("credit_transaction_id", `SELECT EXISTS (SELECT 1 FROM transactions WHERE id = $1 AND client_id = $2
			AND deleted_at IS NULL AND direction = 'inflow' AND currency = $3)`, creditTx); err != nil {
			return err
		}
		if err := check("credit_movement_id", `SELECT EXISTS (SELECT 1 FROM financial_movements WHERE id = $1 AND client_id = $2
			AND direction = 'inflow' AND currency = $3)`, creditMov); err != nil {
			return err
		}
		if err := check("evidence_document_id", `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1 AND client_id = $2
			AND purged_at IS NULL AND $3::text IS NOT NULL)`, document); err != nil {
			return err
		}
		list, err := balances(ctx, tx, id)
		if err != nil {
			return err
		}
		index := map[uuid.UUID]*findingBalance{}
		for i := range list {
			index[list[i].findingID] = &list[i]
		}
		if len(allocs) == 0 {
			if len(list) != 1 {
				return rule("allocations_required", "allocations", "A contestação tem mais de um achado: informe quanto do valor recuperado corresponde a cada um.")
			}
			allocs = []alloc{{finding: list[0].findingID, amount: *amount}}
		}
		sum := decimal.Zero
		seen := map[uuid.UUID]bool{}
		stored := make([]Allocation, 0, len(allocs))
		for _, a := range allocs {
			b := index[a.finding]
			if b == nil || seen[a.finding] {
				return invalid("allocations", "not_found")
			}
			seen[a.finding] = true
			if b.recovered.Add(a.amount).GreaterThan(b.claimed) {
				return rule("recovery_exceeds_claim", "allocations", "O valor recuperado de um achado não pode passar do valor reclamado para ele.")
			}
			sum = sum.Add(a.amount)
			stored = append(stored, Allocation{AuditFindingID: a.finding, Amount: a.amount.String()})
		}
		if !sum.Equal(*amount) {
			return rule("allocations_mismatch", "allocations", "A soma das parcelas por achado tem de ser igual ao valor recuperado.")
		}
		allocationsJSON, _ := json.Marshal(stored)
		recoveryID := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO dispute_recoveries (id, client_id, dispute_id, amount, currency, received_on, credit_transaction_id,
			        credit_movement_id, evidence_document_id, allocations, note, idempotency_key, recorded_by)
			VALUES ($1, $2, $3, $4::numeric, $5, $6::date, $7, $8, $9, $10::jsonb, $11, $12, $13)`,
			recoveryID, d.ClientID, id, amount.String(), d.Currency, *receivedOn, creditTx, creditMov, document,
			string(allocationsJSON), nullable(note), key, *scope.UserID); err != nil {
			return fmt.Errorf("gravação da recuperação falhou: %w", err)
		}
		why := "Valor recuperado na contestação " + d.Code + "."
		for _, a := range allocs {
			if _, err := tx.Exec(ctx, `UPDATE dispute_findings SET recovered_amount = recovered_amount + $2::numeric WHERE id = $1`,
				index[a.finding].rowID, a.amount.String()); err != nil {
				return err
			}
			if err := audits.AdjustRecoveredTx(ctx, tx, a.finding, a.amount); err != nil {
				return err
			}
			if err := audits.RecordDisputeEventTx(ctx, tx, d.ClientID, a.finding, "recovery_recorded", why,
				map[string]any{"dispute_id": id, "recovery_id": recoveryID, "amount": a.amount.String(), "currency": d.Currency},
				scope.UserID); err != nil {
				return err
			}
			if err := leakage.MarkRecoveredTx(ctx, tx, d.ClientID, a.finding, id, a.amount, scope.UserID, why); err != nil {
				return err
			}
		}
		if err := refreshRecovered(ctx, tx, id); err != nil {
			return err
		}
		payload := map[string]any{"recovery_id": recoveryID, "amount": amount.String(), "currency": d.Currency,
			"received_on": *receivedOn, "credit_transaction_id": creditTx, "credit_movement_id": creditMov,
			"evidence_document_id": document, "allocations": stored}
		if err := event(ctx, tx, d.ClientID, id, "recovery_recorded", payload, scope.UserID); err != nil {
			return err
		}
		out, err = detailTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, d.ClientID, "disputes.recovery_recorded", id,
			map[string]any{"status": d.Status, "recovered_amount": d.RecoveredAmount},
			map[string]any{"status": out.Status, "recovered_amount": out.RecoveredAmount, "recovery": payload})); err != nil {
			return err
		}
		if s.mailer == nil {
			return nil
		}
		return s.mailer.EnqueueToClientTx(ctx, tx, d.ClientID, "disputes.read", notify.Request{
			Template:   "dispute.recovered",
			EntityType: "dispute_recovery",
			EntityID:   recoveryID.String(),
			Vars:       map[string]string{"amount": d.Currency + " " + amount.String()},
			Facts: []notify.Fact{
				{Label: "Valor", Value: d.Currency + " " + amount.String(), Mono: true},
				{Label: "Contraparte", Value: d.Counterparty},
				{Label: "Recebido em", Value: *receivedOn, Mono: true},
				{Label: "Contestação", Value: out.Code, Mono: true},
			},
			ActionPath: "/auditorias/contestacoes/" + id.String(),
		})
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	return out, nil, nil
}

// ReverseRecovery estorna uma recuperação registrada por engano. O registro permanece, com quem
// estornou e por quê.
func (s *Service) ReverseRecovery(ctx context.Context, scope db.Scope, id, recoveryID uuid.UUID, reason string, info RequestInfo) (*Detail, error) {
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) < minTextSize {
		return nil, rule("reason_required", "reason", "Informe o motivo do estorno (ao menos 10 caracteres).")
	}
	return s.transition(ctx, scope, id, info, "disputes.recovery_reversed", "recovery_reversed",
		func(ctx context.Context, tx pgx.Tx, d *Dispute) (map[string]any, error) {
			if d.Status == StatusClosed {
				return nil, conflict("dispute_closed", "A contestação está encerrada.")
			}
			var amount, allocations string
			var reversed bool
			err := tx.QueryRow(ctx, `SELECT amount::text, allocations::text, reversed_at IS NOT NULL FROM dispute_recoveries
				WHERE id = $1 AND dispute_id = $2 FOR UPDATE`, recoveryID, id).Scan(&amount, &allocations, &reversed)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrNotFound
			}
			if err != nil {
				return nil, err
			}
			if reversed {
				return nil, conflict("recovery_already_reversed", "Esta recuperação já foi estornada.")
			}
			var stored []Allocation
			if err := json.Unmarshal([]byte(allocations), &stored); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `UPDATE dispute_recoveries SET reversed_at = now(), reversed_by = $2, reversal_reason = $3
				WHERE id = $1`, recoveryID, *scope.UserID, reason); err != nil {
				return nil, err
			}
			why := "Recuperação estornada na contestação " + d.Code + ": " + reason
			for _, a := range stored {
				value := decimal.RequireFromString(a.Amount)
				if _, err := tx.Exec(ctx, `UPDATE dispute_findings SET recovered_amount = recovered_amount - $3::numeric
					WHERE dispute_id = $1 AND audit_finding_id = $2`, id, a.AuditFindingID, value.String()); err != nil {
					return nil, err
				}
				if err := audits.AdjustRecoveredTx(ctx, tx, a.AuditFindingID, value.Neg()); err != nil {
					return nil, err
				}
				if err := audits.RecordDisputeEventTx(ctx, tx, d.ClientID, a.AuditFindingID, "recovery_reversed", why,
					map[string]any{"dispute_id": id, "recovery_id": recoveryID, "amount": a.Amount}, scope.UserID); err != nil {
					return nil, err
				}
				if err := leakage.ReverseRecoveryTx(ctx, tx, d.ClientID, a.AuditFindingID, id, value, scope.UserID, why); err != nil {
					return nil, err
				}
			}
			if err := refreshRecovered(ctx, tx, id); err != nil {
				return nil, err
			}
			return map[string]any{"recovery_id": recoveryID, "amount": amount, "reason": reason}, nil
		})
}

// Close encerra a contestação. Com valor recuperado, o desfecho é o que os números dizem; sem ele, é
// preciso dizer se não houve recuperação ou se a contestação foi retirada.
func (s *Service) Close(ctx context.Context, scope db.Scope, id uuid.UUID, req CloseRequest, info RequestInfo) (*Detail, error) {
	reason := strings.TrimSpace(req.Reason)
	if len([]rune(reason)) < minTextSize {
		return nil, rule("reason_required", "reason", "Informe o motivo do encerramento (ao menos 10 caracteres).")
	}
	requested := strings.TrimSpace(req.Outcome)
	if requested != "" && !oneOf(requested, CloseOutcomes) {
		return nil, rule("invalid_value", "outcome", "Desfecho desconhecido.")
	}
	return s.transition(ctx, scope, id, info, "disputes.closed", "closed",
		func(ctx context.Context, tx pgx.Tx, d *Dispute) (map[string]any, error) {
			if d.Status == StatusClosed {
				return nil, conflict("dispute_closed", "A contestação já está encerrada.")
			}
			recovered := decimal.RequireFromString(d.RecoveredAmount)
			outcome := requested
			switch {
			case recovered.IsPositive():
				outcome = "partially_recovered"
				if recovered.GreaterThanOrEqual(decimal.RequireFromString(d.ClaimedAmount)) {
					outcome = "recovered"
				}
				if requested != "" && requested != outcome {
					return nil, rule("outcome_mismatch", "outcome", "Há valor recuperado registrado: o desfecho é o que os valores dizem. Para outro desfecho, estorne a recuperação antes.")
				}
			case outcome == "not_recovered":
				if d.SubmittedAt == nil {
					return nil, rule("outcome_mismatch", "outcome", "A contestação não foi enviada: encerre-a como retirada.")
				}
			case outcome == "withdrawn":
			default:
				return nil, rule("outcome_required", "outcome", "Sem valor recuperado, informe o desfecho: não recuperado ou retirada.")
			}
			if _, err := tx.Exec(ctx, `UPDATE disputes SET status = 'closed', closed_at = now(), closed_by = $2, close_outcome = $3,
				close_reason = $4 WHERE id = $1`, id, *scope.UserID, outcome, reason); err != nil {
				return nil, fmt.Errorf("encerramento da contestação falhou: %w", err)
			}
			ids, err := findingIDs(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			why := "Contestação " + d.Code + " encerrada: " + reason
			if err := leakage.MarkDisputeClosedTx(ctx, tx, d.ClientID, ids, id, outcome == "withdrawn", scope.UserID, why); err != nil {
				return nil, err
			}
			if outcome == "withdrawn" {
				// Contestação retirada libera os achados: o valor deixou de ser reclamado.
				if _, err := tx.Exec(ctx, `UPDATE dispute_findings SET active = false, removed_by = $2, removed_at = now()
					WHERE dispute_id = $1 AND active`, id, *scope.UserID); err != nil {
					return nil, err
				}
				for _, fid := range ids {
					if err := audits.RecordDisputeEventTx(ctx, tx, d.ClientID, fid, "dispute_unlinked", why,
						map[string]any{"dispute_id": id, "dispute_code": d.Code}, scope.UserID); err != nil {
						return nil, err
					}
				}
			}
			return map[string]any{"outcome": outcome, "reason": reason, "recovered_amount": d.RecoveredAmount,
				"claimed_amount": d.ClaimedAmount, "currency": d.Currency}, nil
		})
}
