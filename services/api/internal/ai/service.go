package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/documents"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/reconciliation"
)

// Options reúne o que o serviço usa além do banco, das configurações e da fila.
type Options struct {
	// Model é o identificador do modelo no provedor (configuração HERMES_AI_MODEL).
	Model string
	// Documents e Reconciliation recebem os dois encaminhamentos de proposta aceita. Sem eles, a
	// aceitação das finalidades que encaminham é recusada.
	Documents      *documents.Service
	Reconciliation *reconciliation.Service
}

type Service struct {
	database *db.DB
	// aiDatabase é a conexão em que a camada de IA trabalha. Por padrão é a da aplicação, com o
	// papel hermes_ai assumido por transação; SetAIDatabase permite uma credencial separada.
	aiDatabase *db.DB
	settings   Settings
	queue      Queue
	provider   Provider
	model      string
	documents  *documents.Service
	recon      *reconciliation.Service
	now        func() time.Time
}

// NewService monta o serviço. provider nulo significa provedor não configurado: as rotas respondem
// "indisponível" e nenhuma tarefa chama serviço externo.
func NewService(database *db.DB, settings Settings, queue Queue, provider Provider, opts Options) *Service {
	return &Service{database: database, aiDatabase: database, settings: settings, queue: queue, provider: provider,
		model: strings.TrimSpace(opts.Model), documents: opts.Documents, recon: opts.Reconciliation, now: time.Now}
}

// SetAIDatabase faz a camada de IA usar outra conexão (por exemplo, um usuário de banco próprio,
// membro de hermes_ai). O papel hermes_ai continua sendo assumido em cada transação.
func (s *Service) SetAIDatabase(database *db.DB) {
	if database != nil {
		s.aiDatabase = database
	}
}

// Available informa se há provedor configurado.
func (s *Service) Available() bool { return s.provider != nil && s.model != "" }

// asAI executa fn com o papel de banco da camada de IA (BR-101): dentro da transação escopada, os
// privilégios passam a ser os de hermes_ai — sem INSERT, UPDATE ou DELETE em tabela financeira.
// SET LOCAL vale até o fim da transação; nenhum texto do modelo chega a virar SQL.
func (s *Service) asAI(ctx context.Context, scope db.Scope, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return s.aiDatabase.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+aiRole); err != nil {
			return fmt.Errorf("o papel de banco da camada de IA não pôde ser assumido: %w", err)
		}
		return fn(ctx, tx)
	})
}

func purposeInfo(p *Purpose) PurposeInfo {
	return PurposeInfo{Key: p.Key, Label: p.Label, Description: p.Description, EntityType: p.EntityType,
		EntityLabel: p.EntityLabel, PromptVersion: p.PromptVersion, DataSent: p.DataSent, DataMasked: p.DataMasked,
		Destination: p.Destination, Forward: optional(p.Forward), ForwardPermission: optional(p.ForwardPermission),
		NeedsPeriod: p.NeedsPeriod, AcceptsPages: p.AcceptsPages, ConsentTerm: p.ConsentTerm()}
}

// Status devolve a disponibilidade do provedor e as capacidades. É a única leitura que funciona sem
// provedor configurado: é ela que diz à tela por que o restante está indisponível.
func (s *Service) Status() Status {
	out := Status{Available: s.Available(), ConsentTermVersion: ConsentTermVersion, Purposes: make([]PurposeInfo, 0, len(purposes))}
	for _, p := range purposes {
		out.Purposes = append(out.Purposes, purposeInfo(p))
	}
	if !out.Available {
		out.Reason = optional(unavailableDetail)
		return out
	}
	name := s.provider.Name()
	out.Provider, out.Model = &name, &s.model
	return out
}

func (s *Service) entry(scope db.Scope, info RequestInfo, clientID uuid.UUID, action, entityType string, id uuid.UUID,
	before, after any) ops.Entry {
	return ops.Entry{ClientID: &clientID, ActorUserID: scope.UserID, Action: action, EntityType: entityType,
		EntityID: id.String(), Before: before, After: after, IP: info.IP, UserAgent: info.UserAgent, RequestID: info.RequestID}
}

func cleanText(field, raw string, limit int) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", invalid(field, "required")
	}
	if utf8.RuneCountInString(text) > limit {
		return "", invalid(field, "too_long")
	}
	return text, nil
}

// --- consentimento (BR-106) ---

const consentColumns = `c.id, c.client_id, cl.legal_name, c.purpose, c.term_version, c.term_text, c.evidence_note,
	c.granted_by, gu.full_name, c.granted_at, c.revoked_by, ru.full_name, c.revoked_at, c.revoke_reason`

const consentFrom = `ai_consents c JOIN clients cl ON cl.id = c.client_id
	LEFT JOIN users gu ON gu.id = c.granted_by LEFT JOIN users ru ON ru.id = c.revoked_by`

func scanConsent(row pgx.Row) (*Consent, error) {
	var (
		c                    Consent
		grantedBy, revokedBy *uuid.UUID
		grantedName, revName *string
	)
	if err := row.Scan(&c.ID, &c.ClientID, &c.ClientName, &c.Purpose, &c.TermVersion, &c.TermText, &c.EvidenceNote,
		&grantedBy, &grantedName, &c.GrantedAt, &revokedBy, &revName, &c.RevokedAt, &c.RevokeReason); err != nil {
		return nil, err
	}
	c.PurposeLabel, c.Active = purposeLabel(c.Purpose), c.RevokedAt == nil
	c.GrantedBy, c.RevokedBy = userRef(grantedBy, grantedName), userRef(revokedBy, revName)
	return &c, nil
}

// ListConsents devolve os consentimentos visíveis no escopo, vigentes primeiro.
func (s *Service) ListConsents(ctx context.Context, scope db.Scope, clientID *uuid.UUID) ([]Consent, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	out := []Consent{}
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+consentColumns+` FROM `+consentFrom+`
			WHERE ($1::uuid IS NULL OR c.client_id = $1)
			ORDER BY (c.revoked_at IS NULL) DESC, c.granted_at DESC, c.id DESC LIMIT 500`, clientID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanConsent(rows)
			if err != nil {
				return err
			}
			out = append(out, *c)
		}
		return rows.Err()
	})
	return out, err
}

// GrantConsent registra o consentimento de um cliente para uma finalidade. Quem registra confirma a
// versão do termo que leu; o texto gravado é o do sistema, nunca um texto vindo da requisição.
func (s *Service) GrantConsent(ctx context.Context, scope db.Scope, req GrantConsentRequest, info RequestInfo) (*Consent, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	if scope.UserID == nil {
		return nil, errors.New("consentimento sem usuário identificado")
	}
	clientID, err := uuid.Parse(strings.TrimSpace(req.ClientID))
	if err != nil {
		return nil, invalid("client_id", "invalid_uuid")
	}
	purpose, ok := purposeOf(req.Purpose)
	if !ok {
		return nil, invalid("purpose", "invalid_value")
	}
	if strings.TrimSpace(req.TermVersion) != ConsentTermVersion {
		return nil, invalid("term_version", "outdated_term")
	}
	note, err := cleanText("evidence_note", req.EvidenceNote, maxJustification)
	if err != nil {
		return nil, err
	}
	var out *Consent
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM clients WHERE id = $1)`, clientID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		var id uuid.UUID
		err := tx.QueryRow(ctx, `
			INSERT INTO ai_consents (client_id, purpose, term_version, term_text, evidence_note, granted_by)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (client_id, purpose) WHERE revoked_at IS NULL DO NOTHING
			RETURNING id`, clientID, purpose.Key, ConsentTermVersion, purpose.ConsentTerm(), note, scope.UserID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return conflict("ai_consent_exists", "Já existe consentimento vigente deste cliente para esta finalidade.")
		}
		if err != nil {
			return err
		}
		if out, err = scanConsent(tx.QueryRow(ctx, `SELECT `+consentColumns+` FROM `+consentFrom+` WHERE c.id = $1`, id)); err != nil {
			return err
		}
		return ops.LogTx(ctx, tx, s.entry(scope, info, clientID, "ai.consent_granted", "ai_consent", id, nil, map[string]any{
			"purpose": purpose.Key, "term_version": ConsentTermVersion, "evidence_note": note}))
	})
	return out, err
}

// RevokeConsent revoga um consentimento. Vale para os envios seguintes: análise na fila é bloqueada
// no momento do envio.
func (s *Service) RevokeConsent(ctx context.Context, scope db.Scope, id uuid.UUID, reason string, info RequestInfo) (*Consent, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	if scope.UserID == nil {
		return nil, errors.New("revogação sem usuário identificado")
	}
	text, err := cleanText("reason", reason, maxJustification)
	if err != nil {
		return nil, err
	}
	var out *Consent
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var (
			clientID uuid.UUID
			purpose  string
			revoked  *time.Time
		)
		err := tx.QueryRow(ctx, `SELECT client_id, purpose, revoked_at FROM ai_consents WHERE id = $1 FOR UPDATE`, id).
			Scan(&clientID, &purpose, &revoked)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if revoked != nil {
			return conflict("ai_consent_revoked", "Este consentimento já foi revogado.")
		}
		if _, err := tx.Exec(ctx, `UPDATE ai_consents SET revoked_at = now(), revoked_by = $2, revoke_reason = $3 WHERE id = $1`,
			id, scope.UserID, text); err != nil {
			return err
		}
		if out, err = scanConsent(tx.QueryRow(ctx, `SELECT `+consentColumns+` FROM `+consentFrom+` WHERE c.id = $1`, id)); err != nil {
			return err
		}
		return ops.LogTx(ctx, tx, s.entry(scope, info, clientID, "ai.consent_revoked", "ai_consent", id,
			map[string]any{"purpose": purpose, "active": true}, map[string]any{"purpose": purpose, "active": false, "reason": text}))
	})
	return out, err
}

// activeConsent devolve o consentimento vigente do cliente para a finalidade, ou uuid.Nil.
func activeConsent(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, purpose string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM ai_consents WHERE client_id = $1 AND purpose = $2 AND revoked_at IS NULL`,
		clientID, purpose).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// --- solicitação de análise ---

var entityTables = map[string]string{
	EntityDocument:    `documents WHERE id = $1`,
	EntityTransaction: `transactions WHERE id = $1 AND deleted_at IS NULL`,
	EntityCompany:     `companies WHERE id = $1`,
	EntityAudit:       `audits WHERE id = $1`,
	EntityDispute:     `disputes WHERE id = $1`,
}

func parseParams(purpose *Purpose, req AnalysisRequest) (analysisParams, error) {
	var params analysisParams
	if purpose.NeedsPeriod {
		start, errStart := time.Parse("2006-01-02", strings.TrimSpace(req.PeriodStart))
		end, errEnd := time.Parse("2006-01-02", strings.TrimSpace(req.PeriodEnd))
		switch {
		case errStart != nil:
			return params, invalid("period_start", "invalid_date")
		case errEnd != nil:
			return params, invalid("period_end", "invalid_date")
		case end.Before(start):
			return params, invalid("period_end", "before_start")
		case end.Sub(start) > maxPeriodDays*24*time.Hour:
			return params, invalid("period_end", "period_too_long")
		}
		params.PeriodStart, params.PeriodEnd = civil(start), civil(end)
	}
	if purpose.AcceptsPages {
		if req.PageStart < 0 {
			return params, invalid("page_start", "invalid_value")
		}
		if req.PageEnd < 0 || (req.PageEnd > 0 && req.PageEnd < req.PageStart) {
			return params, invalid("page_end", "invalid_value")
		}
		params.PageStart, params.PageEnd = req.PageStart, req.PageEnd
	}
	return params, nil
}

// RequestAnalysis registra o pedido de análise e o põe na fila. Nada é enviado aqui; e nada entra na
// fila sem provedor configurado, sem consentimento vigente do cliente para a finalidade (BR-106) ou
// com o orçamento mensal de tokens do cliente esgotado.
func (s *Service) RequestAnalysis(ctx context.Context, scope db.Scope, req AnalysisRequest, info RequestInfo) (*Run, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	if scope.UserID == nil {
		return nil, errors.New("análise sem usuário identificado")
	}
	purpose, ok := purposeOf(req.Purpose)
	if !ok {
		return nil, invalid("purpose", "invalid_value")
	}
	entityID, err := uuid.Parse(strings.TrimSpace(req.EntityID))
	if err != nil {
		return nil, invalid("entity_id", "invalid_uuid")
	}
	params, err := parseParams(purpose, req)
	if err != nil {
		return nil, err
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	budget, err := s.settings.Int(ctx, KeyMonthlyBudget)
	if err != nil {
		return nil, err
	}

	runID := uuid.New()
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var clientID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT client_id FROM `+entityTables[purpose.EntityType], entityID).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("entity_id", "not_found")
		}
		if err != nil {
			return err
		}
		consentID, err := activeConsent(ctx, tx, clientID, purpose.Key)
		if err != nil {
			return err
		}
		if consentID == uuid.Nil {
			return conflict("ai_consent_required",
				"O cliente não tem consentimento vigente para enviar dados ao provedor de IA nesta finalidade. Registre o consentimento antes de solicitar a análise.")
		}
		if budget > 0 {
			var used int64
			if err := tx.QueryRow(ctx, `
				SELECT COALESCE(sum(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0)), 0) FROM ai_runs
				 WHERE client_id = $1 AND requested_at >= date_trunc('month', now())`, clientID).Scan(&used); err != nil {
				return err
			}
			if used >= int64(budget) {
				return conflict("ai_budget_exceeded", fmt.Sprintf(
					"O cliente já consumiu %d tokens neste mês, e o orçamento mensal por cliente é de %d.", used, budget))
			}
		}
		var open bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ai_runs WHERE client_id = $1 AND purpose = $2
			AND entity_id = $3 AND status IN ('queued', 'running'))`, clientID, purpose.Key, entityID).Scan(&open); err != nil {
			return err
		}
		if open {
			return conflict("ai_analysis_in_progress", "Já existe uma análise em andamento para este registro e esta finalidade.")
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO ai_runs (id, client_id, purpose, entity_type, entity_id, params, consent_id, provider, model,
			                     prompt_version, requested_by)
			VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9, $10, $11)`,
			runID, clientID, purpose.Key, purpose.EntityType, entityID, string(rawParams), consentID, s.provider.Name(),
			s.model, purpose.PromptVersion, scope.UserID); err != nil {
			return fmt.Errorf("registro da análise falhou: %w", err)
		}
		if _, err := s.queue.EnqueueTx(ctx, tx, QueueName, TaskType, &clientID,
			map[string]string{"run_id": runID.String(), "client_id": clientID.String()}, TaskType+":"+runID.String()); err != nil {
			return err
		}
		return ops.LogTx(ctx, tx, s.entry(scope, info, clientID, "ai.analysis_requested", "ai_run", runID, nil, map[string]any{
			"purpose": purpose.Key, "entity_type": purpose.EntityType, "entity_id": entityID, "params": params,
			"provider": s.provider.Name(), "model": s.model, "prompt_version": purpose.PromptVersion, "consent_id": consentID}))
	})
	if err != nil {
		return nil, err
	}
	s.queue.Notify(ctx, QueueName)
	return s.getRun(ctx, scope, runID)
}

// --- leituras ---

const runColumns = `r.id, r.client_id, cl.legal_name, r.purpose, r.entity_type, r.entity_id, r.params, r.status,
	r.provider, r.model, r.prompt_version, r.provider_calls, r.input_tokens, r.output_tokens,
	r.estimated_cost_usd::text, r.failure_code, r.failure_reason, r.requested_by, u.full_name, r.requested_at,
	r.started_at, r.finished_at, (SELECT p.id FROM ai_proposals p WHERE p.run_id = r.id)`

const runFrom = `ai_runs r JOIN clients cl ON cl.id = r.client_id LEFT JOIN users u ON u.id = r.requested_by`

func scanRun(row pgx.Row, extra ...any) (*Run, error) {
	var (
		r         Run
		requester *uuid.UUID
		name      *string
		params    string
	)
	dest := append([]any{&r.ID, &r.ClientID, &r.ClientName, &r.Purpose, &r.EntityType, &r.EntityID, &params, &r.Status,
		&r.Provider, &r.Model, &r.PromptVersion, &r.ProviderCalls, &r.InputTokens, &r.OutputTokens, &r.EstimatedCostUSD,
		&r.FailureCode, &r.FailureReason, &requester, &name, &r.RequestedAt, &r.StartedAt, &r.FinishedAt, &r.ProposalID}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	r.Params, r.PurposeLabel, r.RequestedBy = json.RawMessage(params), purposeLabel(r.Purpose), userRef(requester, name)
	return &r, nil
}

func (s *Service) getRun(ctx context.Context, scope db.Scope, id uuid.UUID) (*Run, error) {
	var out *Run
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = scanRun(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM `+runFrom+` WHERE r.id = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// GetRun devolve uma análise com o corpo efetivamente enviado ao provedor.
func (s *Service) GetRun(ctx context.Context, scope db.Scope, id uuid.UUID) (*RunDetail, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	var out *RunDetail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var sent *string
		run, err := scanRun(tx.QueryRow(ctx, `SELECT `+runColumns+`, r.request_payload::text FROM `+runFrom+` WHERE r.id = $1`, id), &sent)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = &RunDetail{Run: *run, SentPayload: json.RawMessage("null")}
		if sent != nil {
			out.SentPayload = json.RawMessage(*sent)
		}
		return nil
	})
	return out, err
}

type queryArgs struct{ values []any }

func (a *queryArgs) add(value any) string {
	a.values = append(a.values, value)
	return fmt.Sprintf("$%d", len(a.values))
}

// ListRuns devolve o histórico de análises, da mais recente para a mais antiga.
func (s *Service) ListRuns(ctx context.Context, scope db.Scope, f RunFilter) ([]Run, *httpx.Page, error) {
	if !s.Available() {
		return nil, nil, ErrUnavailable
	}
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, nil, err
	}
	limit := clampLimit(f.Limit)
	args := &queryArgs{}
	conds := []string{"true"}
	if f.ClientID != nil {
		conds = append(conds, "r.client_id = "+args.add(*f.ClientID))
	}
	if f.Status != "" {
		conds = append(conds, "r.status = "+args.add(f.Status))
	}
	if f.Purpose != "" {
		conds = append(conds, "r.purpose = "+args.add(f.Purpose))
	}
	if cur != nil {
		conds = append(conds, "(r.requested_at, r.id) < ("+args.add(cur.At)+", "+args.add(cur.ID)+")")
	}
	out := []Run{}
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+runColumns+` FROM `+runFrom+` WHERE `+strings.Join(conds, " AND ")+`
			ORDER BY r.requested_at DESC, r.id DESC LIMIT `+args.add(limit+1), args.values...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			run, err := scanRun(rows)
			if err != nil {
				return err
			}
			out = append(out, *run)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	page := &httpx.Page{}
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next := encodeCursor(last.RequestedAt, last.ID)
		page.NextCursor, page.HasMore = next, true
	}
	return out, page, nil
}

const proposalColumns = `p.id, p.client_id, cl.legal_name, p.run_id, p.purpose, p.entity_type, p.entity_id, p.status,
	p.output::text, p.model, p.prompt_version, p.input_tokens, p.output_tokens, p.estimated_cost_usd::text,
	p.requested_by, ru.full_name, p.decided_by, du.full_name, p.decided_at, p.decision_justification,
	p.forwarded::text, p.created_at`

const proposalFrom = `ai_proposals p JOIN clients cl ON cl.id = p.client_id
	LEFT JOIN users ru ON ru.id = p.requested_by LEFT JOIN users du ON du.id = p.decided_by`

func scanProposal(row pgx.Row) (*Proposal, error) {
	var (
		p                    Proposal
		requester, decider   *uuid.UUID
		requesterName, dName *string
		output, forwarded    string
	)
	if err := row.Scan(&p.ID, &p.ClientID, &p.ClientName, &p.RunID, &p.Purpose, &p.EntityType, &p.EntityID, &p.Status,
		&output, &p.Model, &p.PromptVersion, &p.InputTokens, &p.OutputTokens, &p.EstimatedCostUSD, &requester,
		&requesterName, &decider, &dName, &p.DecidedAt, &p.DecisionJustification, &forwarded, &p.CreatedAt); err != nil {
		return nil, err
	}
	p.Output, p.Forwarded = json.RawMessage(output), json.RawMessage(forwarded)
	p.RequestedBy, p.DecidedBy, p.PurposeLabel = userRef(requester, requesterName), userRef(decider, dName), purposeLabel(p.Purpose)
	if purpose, ok := purposeOf(p.Purpose); ok {
		p.Destination, p.Forward, p.ForwardPermission = purpose.Destination, optional(purpose.Forward), optional(purpose.ForwardPermission)
	}
	return &p, nil
}

func getProposalTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Proposal, error) {
	p, err := scanProposal(tx.QueryRow(ctx, `SELECT `+proposalColumns+` FROM `+proposalFrom+` WHERE p.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

func (s *Service) GetProposal(ctx context.Context, scope db.Scope, id uuid.UUID) (*Proposal, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	var out *Proposal
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = getProposalTx(ctx, tx, id)
		return err
	})
	return out, err
}

// ListProposals devolve a fila de propostas, da mais recente para a mais antiga.
func (s *Service) ListProposals(ctx context.Context, scope db.Scope, f ProposalFilter) ([]Proposal, *httpx.Page, error) {
	if !s.Available() {
		return nil, nil, ErrUnavailable
	}
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, nil, err
	}
	limit := clampLimit(f.Limit)
	args := &queryArgs{}
	conds := []string{"true"}
	if f.ClientID != nil {
		conds = append(conds, "p.client_id = "+args.add(*f.ClientID))
	}
	if f.Status != "" {
		conds = append(conds, "p.status = "+args.add(f.Status))
	}
	if f.Purpose != "" {
		conds = append(conds, "p.purpose = "+args.add(f.Purpose))
	}
	if f.EntityType != "" {
		conds = append(conds, "p.entity_type = "+args.add(f.EntityType))
	}
	if f.EntityID != nil {
		conds = append(conds, "p.entity_id = "+args.add(*f.EntityID))
	}
	if cur != nil {
		conds = append(conds, "(p.created_at, p.id) < ("+args.add(cur.At)+", "+args.add(cur.ID)+")")
	}
	out := []Proposal{}
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+proposalColumns+` FROM `+proposalFrom+` WHERE `+strings.Join(conds, " AND ")+`
			ORDER BY p.created_at DESC, p.id DESC LIMIT `+args.add(limit+1), args.values...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanProposal(rows)
			if err != nil {
				return err
			}
			out = append(out, *p)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	page := &httpx.Page{}
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next := encodeCursor(last.CreatedAt, last.ID)
		page.NextCursor, page.HasMore = next, true
	}
	return out, page, nil
}

// Usage devolve o consumo por cliente e finalidade em um mês civil (AAAA-MM, UTC; vazio = mês corrente).
func (s *Service) Usage(ctx context.Context, scope db.Scope, clientID *uuid.UUID, month string) (*Usage, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	start := time.Date(s.now().UTC().Year(), s.now().UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	if strings.TrimSpace(month) != "" {
		parsed, err := time.Parse("2006-01", strings.TrimSpace(month))
		if err != nil {
			return nil, invalid("month", "invalid_date")
		}
		start = parsed
	}
	budget, err := s.settings.Int(ctx, KeyMonthlyBudget)
	if err != nil {
		return nil, err
	}
	out := &Usage{Month: start.Format("2006-01"), MonthlyTokenBudget: budget, Rows: []UsageRow{}, Clients: []ClientBudget{}}
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT r.client_id, cl.legal_name, r.purpose, count(*), count(*) FILTER (WHERE r.status = 'succeeded'),
			       COALESCE(sum(r.provider_calls), 0), COALESCE(sum(r.input_tokens), 0), COALESCE(sum(r.output_tokens), 0),
			       COALESCE(sum(r.estimated_cost_usd), 0)::text
			  FROM ai_runs r JOIN clients cl ON cl.id = r.client_id
			 WHERE r.requested_at >= $1 AND r.requested_at < $2 AND ($3::uuid IS NULL OR r.client_id = $3)
			 GROUP BY r.client_id, cl.legal_name, r.purpose ORDER BY cl.legal_name, r.client_id, r.purpose`,
			start, start.AddDate(0, 1, 0), clientID)
		if err != nil {
			return err
		}
		defer rows.Close()
		totals := map[uuid.UUID]*ClientBudget{}
		for rows.Next() {
			var row UsageRow
			if err := rows.Scan(&row.ClientID, &row.ClientName, &row.Purpose, &row.Analyses, &row.Succeeded,
				&row.ProviderCalls, &row.InputTokens, &row.OutputTokens, &row.EstimatedCostUSD); err != nil {
				return err
			}
			row.PurposeLabel = purposeLabel(row.Purpose)
			out.Rows = append(out.Rows, row)
			total := totals[row.ClientID]
			if total == nil {
				out.Clients = append(out.Clients, ClientBudget{ClientID: row.ClientID, ClientName: row.ClientName})
				total = &out.Clients[len(out.Clients)-1]
				totals[row.ClientID] = total
			}
			total.TokensUsed += row.InputTokens + row.OutputTokens
		}
		// Os ponteiros em totals apontam para out.Clients; a fatia não cresce mais depois do laço.
		for i := range out.Clients {
			if total := totals[out.Clients[i].ClientID]; total != &out.Clients[i] {
				out.Clients[i].TokensUsed = total.TokensUsed
			}
		}
		return rows.Err()
	})
	return out, err
}

// --- decisão humana (BR-103, BR-104) ---

// extractionConfidence traduz o grau de confiança declarado pelo modelo para a coluna numérica da
// biblioteca de documentos. É uma convenção fixa de apresentação, não uma medida.
var extractionConfidence = map[string]string{"low": "0.25", "medium": "0.50", "high": "0.75"}

// Decide registra a decisão de uma pessoa sobre uma proposta, com justificativa. Rejeitar só registra.
// Aceitar também só registra — nenhuma ação financeira decorre da aceitação —, com duas exceções que
// são, elas mesmas, filas de revisão humana: extração proposta entra na biblioteca como "suggested" e
// sugestão de conciliação entra na conciliação como "awaiting_review".
func (s *Service) Decide(ctx context.Context, scope db.Scope, id uuid.UUID, accept bool, justification string,
	info RequestInfo, can func(permission string) bool) (*Proposal, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	if scope.UserID == nil {
		return nil, errors.New("decisão sem usuário identificado")
	}
	text, err := cleanText("justification", justification, maxJustification)
	if err != nil {
		return nil, err
	}
	var out *Proposal
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM ai_proposals WHERE id = $1 FOR UPDATE`, id).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != ProposalProposed {
			return conflict("ai_proposal_decided", "Esta proposta já foi decidida.")
		}
		proposal, err := getProposalTx(ctx, tx, id)
		if err != nil {
			return err
		}
		newStatus, action := ProposalRejected, "ai.proposal_rejected"
		forwarded := []Forwarded{}
		if accept {
			newStatus, action = ProposalAccepted, "ai.proposal_accepted"
			if forwarded, err = s.forward(ctx, tx, scope, proposal, info, can); err != nil {
				return err
			}
		}
		rawForwarded, err := json.Marshal(forwarded)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE ai_proposals SET status = $2, decided_by = $3, decided_at = now(),
			decision_justification = $4, forwarded = $5::jsonb WHERE id = $1`,
			id, newStatus, scope.UserID, text, string(rawForwarded)); err != nil {
			return fmt.Errorf("registro da decisão falhou: %w", err)
		}
		if out, err = getProposalTx(ctx, tx, id); err != nil {
			return err
		}
		return ops.LogTx(ctx, tx, s.entry(scope, info, proposal.ClientID, action, "ai_proposal", id,
			map[string]any{"status": ProposalProposed},
			map[string]any{"status": newStatus, "justification": text, "purpose": proposal.Purpose,
				"entity_type": proposal.EntityType, "entity_id": proposal.EntityID, "forwarded": forwarded}))
	})
	return out, err
}

func storedItems[T any](proposal *Proposal) ([]T, error) {
	var stored struct {
		Items []T `json:"items"`
	}
	if err := json.Unmarshal(proposal.Output, &stored); err != nil {
		return nil, fmt.Errorf("saída gravada da proposta ilegível: %w", err)
	}
	return stored.Items, nil
}

func (s *Service) forward(ctx context.Context, tx pgx.Tx, scope db.Scope, proposal *Proposal, info RequestInfo,
	can func(string) bool) ([]Forwarded, error) {
	out := []Forwarded{}
	purpose, ok := purposeOf(proposal.Purpose)
	if !ok || purpose.Forward == ForwardNone {
		return out, nil
	}
	if can == nil || !can(purpose.ForwardPermission) {
		return nil, &ForbiddenError{Detail: fmt.Sprintf(
			"Aceitar esta proposta encaminha o resultado a outro módulo e exige a permissão %s.", purpose.ForwardPermission)}
	}
	switch purpose.Forward {
	case ForwardDocumentExtraction:
		items, err := storedItems[DocumentItem](proposal)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return out, nil
		}
		if s.documents == nil {
			return nil, conflict("ai_forward_unavailable", "A biblioteca de documentos não está ligada à camada de IA nesta instância.")
		}
		var output StoredOutput
		if err := json.Unmarshal(proposal.Output, &output); err != nil {
			return nil, err
		}
		confidence, err := decimal.NewFromString(extractionConfidence[output.Confidence.Level])
		if err != nil {
			return nil, fmt.Errorf("grau de confiança gravado inválido: %w", err)
		}
		for _, item := range items {
			extraction, err := item.extraction()
			if err != nil {
				return nil, conflict("ai_forward_failed", "Uma extração proposta tem valor ilegível e não pôde ser encaminhada.")
			}
			created, err := s.documents.CreateAssistedExtractionTx(ctx, tx,
				ops.Entry{ActorUserID: scope.UserID, IP: info.IP, UserAgent: info.UserAgent, RequestID: info.RequestID},
				*scope.UserID, proposal.EntityID, documents.AssistedExtraction{ManualExtraction: extraction,
					ExtractorVersion: proposal.Model + " " + proposal.PromptVersion, Confidence: confidence})
			var validation *documents.ValidationError
			switch {
			case errors.As(err, &validation):
				return nil, conflict("ai_forward_failed", "Uma extração proposta não pôde ser encaminhada: "+validation.Detail+".")
			case errors.Is(err, documents.ErrNotFound), errors.Is(err, documents.ErrPurged):
				return nil, conflict("ai_forward_failed", "O documento da proposta não está mais disponível.")
			case err != nil:
				return nil, err
			}
			out = append(out, Forwarded{Type: "document_extraction", ID: created.ID})
		}
	case ForwardReconciliationReview:
		items, err := storedItems[ReconciliationItem](proposal)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return out, nil
		}
		if s.recon == nil {
			return nil, conflict("ai_forward_unavailable", "A conciliação não está ligada à camada de IA nesta instância.")
		}
		movements := make([]uuid.UUID, 0, len(items))
		for _, item := range items {
			movements = append(movements, item.MovementID)
		}
		itemID, err := s.recon.SuggestForReviewTx(ctx, tx, scope, reconciliation.ReviewSuggestion{
			TransactionID: proposal.EntityID, MovementIDs: movements,
			Source: "proposta de IA " + proposal.ID.String() + ", aceita por uma pessoa",
		}, reconciliation.RequestInfo{RequestID: info.RequestID, IP: info.IP, UserAgent: info.UserAgent})
		var recConflict *reconciliation.ConflictError
		switch {
		case errors.As(err, &recConflict):
			return nil, conflict(recConflict.Code, recConflict.Detail)
		case errors.Is(err, reconciliation.ErrNotFound):
			return nil, conflict("ai_forward_failed", "A transação da proposta não está mais disponível.")
		case err != nil:
			return nil, err
		}
		out = append(out, Forwarded{Type: "reconciliation_item", ID: itemID})
	}
	return out, nil
}

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}
