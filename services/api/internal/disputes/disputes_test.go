package disputes

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/audits/audittest"
	"github.com/sylux/hermes/services/api/internal/audits/engine"
	"github.com/sylux/hermes/services/api/internal/leakage"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

const provider = "adquirente-teste"

var info = RequestInfo{RequestID: "teste"}

// world é um cliente com uma auditoria de março/2026: dois achados "acima da taxa contratada"
// aprovados (impacto 15,00 e 20,00, com a cláusula como evidência documental), um achado regular e um
// achado duplicado aprovado sem evidência documental.
type world struct {
	*audittest.Env
	t          *testing.T
	svc        *Service
	leak       *leakage.Service
	f          dbtest.Fixture
	auditID    uuid.UUID
	a, b       uuid.UUID // achados contestáveis: 15,00 e 20,00
	regular    uuid.UUID // achado regular
	kept       uuid.UUID // divergência mantida pelo revisor: aprovada, mas não é conclusão
	noEvidence uuid.UUID // duplicado aprovado, sem evidência documental
	preparer   db.Scope
	authorizer db.Scope
}

func build(t *testing.T, approveAudit bool) *world {
	t.Helper()
	e := audittest.New(t)
	f := dbtest.NewFixture(t, e.Admin)
	w := &world{Env: e, t: t, svc: NewService(e.App), leak: leakage.NewService(e.App, e.Settings, e.Queue), f: f}
	doc := e.Document(f, "contract")
	c := e.Contract(f, provider, "2025-01-01", nil)
	e.Clause(f, c.ID, audittest.Clause{Rate: "2.00", From: "2025-01-01", Validated: true, Document: &doc})
	_, feeA := e.Sale(f, "2026-03-10", "1000.00", provider, "35.00")
	_, feeB := e.Sale(f, "2026-03-11", "1000.00", provider, "40.00")
	_, feeRegular := e.Sale(f, "2026-03-12", "1000.00", provider, "20.00")
	_, feeKept := e.Sale(f, "2026-03-13", "1000.00", provider, "21.00")
	tx := e.Tx(f, audittest.Tx{Day: "2026-03-14", Gross: "500.00"})
	feeNoEvidence := e.Fee(f, audittest.Fee{TxID: tx, Charged: "9.00", Provider: "gateway-sem-contrato",
		ExpectedAmount: audittest.Ptr("7.50"), ExpectedSource: "provider_doc"})
	audit := e.Audit(f, "2026-03-01", "2026-03-31")
	w.auditID = audit.ID
	w.regular = e.FindingOf(f, feeRegular).ID
	w.preparer = f.Scope()
	w.authorizer = audittest.ScopeOf(f, e.User())
	if !approveAudit {
		w.a, w.b = e.FindingOf(f, feeA).ID, e.FindingOf(f, feeB).ID
		return w
	}
	w.a, _ = e.ApprovedFinding(f, feeA, engine.ClassAboveContract)
	w.b, _ = e.ApprovedFinding(f, feeB, engine.ClassAboveContract)
	w.kept, _ = e.ApprovedFinding(f, feeKept, engine.ClassDivergence)
	w.noEvidence, _ = e.ApprovedFinding(f, feeNoEvidence, engine.ClassDuplicated)
	e.ApproveAudit(f, audit.ID, e.User())
	return w
}

func (w *world) ctx() context.Context { return audittest.Ctx(w.t) }

func (w *world) create(findings ...uuid.UUID) *Detail {
	w.t.Helper()
	ids := make([]string, len(findings))
	for i, id := range findings {
		ids[i] = id.String()
	}
	d, fields, err := w.svc.Create(w.ctx(), w.preparer, CreateRequest{AuditID: w.auditID.String(), FindingIDs: ids,
		Counterparty: "Adquirente Teste S.A.", Grounds: "Taxa cobrada acima do percentual da cláusula 4.2 do contrato."}, info)
	if err != nil || len(fields) > 0 {
		w.t.Fatalf("criação da contestação falhou: %v %+v", err, fields)
	}
	return d
}

// authorized leva uma contestação nova até "autorizada".
func (w *world) authorized(findings ...uuid.UUID) *Detail {
	w.t.Helper()
	d := w.create(findings...)
	if _, err := w.svc.RequestAuthorization(w.ctx(), w.preparer, d.ID, "Pronta.", info); err != nil {
		w.t.Fatalf("pedido de autorização falhou: %v", err)
	}
	out, err := w.svc.Authorize(w.ctx(), w.authorizer, d.ID, "Dossiê conferido.", true, info)
	if err != nil {
		w.t.Fatalf("autorização falhou: %v", err)
	}
	return out
}

func (w *world) submitted(findings ...uuid.UUID) *Detail {
	w.t.Helper()
	d := w.authorized(findings...)
	out, fields, err := w.svc.Submit(w.ctx(), w.preparer, d.ID, w.submitRequest(), info)
	if err != nil || len(fields) > 0 {
		w.t.Fatalf("registro de envio falhou: %v %+v", err, fields)
	}
	return out
}

func (w *world) submitRequest() SubmitRequest {
	return SubmitRequest{Channel: ChannelManual, ChannelDetail: "E-mail ao gerente de contas", SentOn: w.svc.today(), Protocol: "PROT-2026-001"}
}

// app executa SQL direto com o papel da aplicação, no escopo do cliente.
func (w *world) app(query string, args ...any) error {
	w.t.Helper()
	return w.App.InScope(w.ctx(), w.f.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, query, args...)
		return err
	})
}

// leakageOf executa a detecção e devolve o achado de vazamento ligado ao achado de auditoria.
func (w *world) leakageRun() {
	w.t.Helper()
	run, fields, err := w.leak.CreateRun(w.ctx(), w.f.Scope(), leakage.CreateRunRequest{ClientID: w.f.ClientID.String(),
		PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31"}, leakage.RequestInfo{RequestID: "teste"})
	if err != nil || len(fields) > 0 {
		w.t.Fatalf("detecção de vazamento: %v %+v", err, fields)
	}
	if err := w.leak.Execute(w.ctx(), run.ID); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) leakageOf(auditFinding uuid.UUID) leakage.Finding {
	w.t.Helper()
	list, _, err := w.leak.ListFindings(w.ctx(), w.f.Scope(), leakage.Filter{Limit: 200})
	if err != nil {
		w.t.Fatal(err)
	}
	for _, item := range list {
		if item.AuditFindingID != nil && *item.AuditFindingID == auditFinding {
			return item
		}
	}
	w.t.Fatalf("não há achado de vazamento ligado ao achado de auditoria %s", auditFinding)
	return leakage.Finding{}
}

func ruleCode(err error) string {
	var r *RuleError
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func conflictCode(err error) string {
	var c *ConflictError
	if errors.As(err, &c) {
		return c.Code
	}
	return ""
}

func money(t *testing.T, what, got, want string) {
	t.Helper()
	if !decimal.RequireFromString(got).Equal(decimal.RequireFromString(want)) {
		t.Fatalf("%s: esperado %s, veio %s", what, want, got)
	}
}

func eventTypes(d *Detail) []string {
	out := make([]string, len(d.Events))
	for i, ev := range d.Events {
		out[i] = ev.EventType
	}
	return out
}

// BR-090: contestação nasce de uma auditoria aprovada; não existe contestação sem auditoria.
func TestBR090_DisputeIsBornFromApprovedAudit(t *testing.T) {
	pending := build(t, false)
	req := CreateRequest{AuditID: pending.auditID.String(), FindingIDs: []string{pending.a.String()}, Counterparty: "Adquirente"}
	if _, _, err := pending.svc.Create(pending.ctx(), pending.preparer, req, info); ruleCode(err) != "audit_not_approved" {
		t.Fatalf("auditoria não aprovada: %v", err)
	}
	req.AuditID = ""
	if _, fields, _ := pending.svc.Create(pending.ctx(), pending.preparer, req, info); len(fields) == 0 || fields[0].Field != "audit_id" {
		t.Fatalf("sem auditoria: %+v", fields)
	}
	req.AuditID = uuid.NewString()
	if _, fields, _ := pending.svc.Create(pending.ctx(), pending.preparer, req, info); len(fields) != 1 || fields[0].Code != "not_found" {
		t.Fatalf("auditoria inexistente: %+v", fields)
	}
	// O banco não guarda contestação sem auditoria, nem pelo papel da aplicação.
	err := pending.app(`INSERT INTO disputes (client_id, audit_id, code, counterparty, currency, created_by)
		VALUES ($1, NULL, 'CT-X', 'Adquirente', 'BRL', $2)`, pending.f.ClientID, pending.f.UserID)
	if err == nil {
		t.Fatal("o banco aceitou contestação sem auditoria")
	}

	w := build(t, true)
	try := func(id uuid.UUID) error {
		_, fields, err := w.svc.Create(w.ctx(), w.preparer, CreateRequest{AuditID: w.auditID.String(), FindingIDs: []string{id.String()},
			Counterparty: "Adquirente"}, info)
		if len(fields) > 0 {
			return errors.New(fields[0].Field + "/" + fields[0].Code)
		}
		return err
	}
	// Só conclusão aprovada sustenta contestação: regular e divergência mantida não entram.
	if err := try(w.regular); ruleCode(err) != "finding_not_approved" {
		t.Fatalf("achado regular, sem aprovação: %v", err)
	}
	if err := try(w.kept); ruleCode(err) != "finding_not_disputable" {
		t.Fatalf("divergência não é conclusão: %v", err)
	}
	d := w.create(w.a, w.b)
	if d.Status != StatusDraft || d.AuditID != w.auditID || d.FindingCount != 2 || d.Currency != "BRL" || d.Code == "" {
		t.Fatalf("contestação criada: %+v", d.Dispute)
	}
	money(t, "valor reclamado = impacto dos achados", d.ClaimedAmount, "35.00")
	// O mesmo valor não é reclamado duas vezes.
	if err := try(w.a); ruleCode(err) != "finding_already_disputed" {
		t.Fatalf("achado já contestado: %v", err)
	}
	if w.Count(`SELECT count(*) FROM activity_logs WHERE entity_type = 'dispute' AND entity_id = $1 AND action = 'disputes.created'`, d.ID.String()) != 1 {
		t.Fatal("a criação não foi para a trilha")
	}
	// O achado de auditoria registra o vínculo no próprio histórico.
	finding, err := w.Audits.GetFinding(w.ctx(), w.f.Scope(), w.a)
	if err != nil {
		t.Fatal(err)
	}
	if last := finding.History[len(finding.History)-1]; last.EventType != "dispute_linked" {
		t.Fatalf("vínculo no histórico do achado: %s", last.EventType)
	}
}

// BR-091: o fluxo tem ordem — preparação → autorização → envio → acompanhamento → recuperação ou
// encerramento — e nenhum passo é pulado.
func TestBR091_FlowFollowsTheOrder(t *testing.T) {
	w := build(t, true)
	d := w.create(w.a)
	ctx := w.ctx()
	credit := w.Tx(w.f, audittest.Tx{Day: "2026-04-02", Kind: "adjustment", Gross: "15.00"})
	recovery := RecoveryRequest{Amount: "15.00", ReceivedOn: w.svc.today(), CreditTransactionID: credit.String()}

	// Rascunho: nada do que vem depois é possível.
	if _, err := w.svc.Authorize(ctx, w.authorizer, d.ID, "", true, info); conflictCode(err) != "invalid_status" {
		t.Fatalf("autorizar rascunho: %v", err)
	}
	if _, _, err := w.svc.Submit(ctx, w.preparer, d.ID, w.submitRequest(), info); conflictCode(err) != "authorization_required" {
		t.Fatalf("enviar rascunho: %v", err)
	}
	if _, _, err := w.svc.AddEvent(ctx, w.preparer, d.ID, EventRequest{EventType: "response_recorded", Description: "Resposta recebida.", Outcome: "accepted"}, info); conflictCode(err) != "not_submitted" {
		t.Fatalf("resposta antes do envio: %v", err)
	}
	if _, _, err := w.svc.RecordRecovery(ctx, w.preparer, d.ID, recovery, "k1", info); conflictCode(err) != "invalid_status" {
		t.Fatalf("recuperação antes do envio: %v", err)
	}
	if !d.Actions.Edit.Allowed || d.Actions.Submit.Allowed || d.Actions.Authorize.Allowed || d.Actions.RecordRecovery.Allowed {
		t.Fatalf("ações do rascunho: %+v", d.Actions)
	}

	step := func(name, want string, got *Detail, err error) *Detail {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Status != want {
			t.Fatalf("%s: estado %s, esperado %s", name, got.Status, want)
		}
		return got
	}
	got, err := w.svc.SendToReview(ctx, w.preparer, d.ID, "", info)
	step("revisão interna", StatusInternalReview, got, err)
	got, err = w.svc.RequestAuthorization(ctx, w.preparer, d.ID, "", info)
	got = step("pedido de autorização", StatusAwaitingAuthorization, got, err)
	if got.PreparedBy == nil || got.PreparedBy.ID != w.f.UserID || got.Actions.Edit.Allowed {
		t.Fatalf("preparação registrada: %+v", got.PreparedBy)
	}
	// Recusada, volta ao rascunho — e o pedido tem de ser refeito.
	got, err = w.svc.RefuseAuthorization(ctx, w.authorizer, d.ID, "Falta citar a cláusula.", info)
	got = step("recusa", StatusDraft, got, err)
	if got.AuthorizedBy != nil || !got.Actions.Edit.Allowed {
		t.Fatalf("recusa não autoriza e devolve à edição: %+v", got.Dispute)
	}
	got, err = w.svc.RequestAuthorization(ctx, w.preparer, d.ID, "", info)
	step("novo pedido", StatusAwaitingAuthorization, got, err)
	got, err = w.svc.Authorize(ctx, w.authorizer, d.ID, "Conferido.", true, info)
	step("autorização", StatusAuthorized, got, err)
	if _, _, err := w.svc.RecordRecovery(ctx, w.preparer, d.ID, recovery, "k1", info); conflictCode(err) != "invalid_status" {
		t.Fatalf("recuperação antes do envio: %v", err)
	}
	got, fields, err := w.svc.Submit(ctx, w.preparer, d.ID, w.submitRequest(), info)
	if len(fields) > 0 {
		t.Fatalf("envio: %+v", fields)
	}
	step("envio", StatusSubmitted, got, err)
	if _, _, err := w.svc.Submit(ctx, w.preparer, d.ID, w.submitRequest(), info); conflictCode(err) != "invalid_status" {
		t.Fatalf("envio registrado duas vezes: %v", err)
	}
	got, _, err = w.svc.AddEvent(ctx, w.preparer, d.ID, EventRequest{EventType: "response_recorded",
		Description: "Contraparte reconheceu a cobrança a maior.", Outcome: "accepted"}, info)
	step("acompanhamento", StatusInProgress, got, err)
	got, _, err = w.svc.RecordRecovery(ctx, w.preparer, d.ID, recovery, "k1", info)
	step("recuperação", StatusRecovered, got, err)
	got, err = w.svc.Close(ctx, w.preparer, d.ID, CloseRequest{Reason: "Valor integralmente creditado."}, info)
	got = step("encerramento", StatusClosed, got, err)
	if got.CloseOutcome == nil || *got.CloseOutcome != "recovered" || got.ClosedBy == nil {
		t.Fatalf("desfecho: %+v", got.CloseOutcome)
	}
	want := []string{"created", "finding_added", "sent_to_internal_review", "authorization_requested", "authorization_refused",
		"authorization_requested", "authorized", "submitted", "response_recorded", "recovery_recorded", "closed"}
	if strings.Join(eventTypes(got), ",") != strings.Join(want, ",") {
		t.Fatalf("eventos do ciclo: %v", eventTypes(got))
	}
	if _, err := w.svc.Close(ctx, w.preparer, d.ID, CloseRequest{Reason: "Encerrar de novo."}, info); conflictCode(err) != "dispute_closed" {
		t.Fatalf("encerrar duas vezes: %v", err)
	}
}

// BR-092: o envio só é registrado se houver autorização; nenhum envio automático, em nenhuma hipótese.
func TestBR092_NoSubmissionWithoutAuthorization(t *testing.T) {
	w := build(t, true)
	d := w.create(w.a)
	ctx := w.ctx()
	queued := w.Queue.Count()
	directSubmit := `UPDATE disputes SET status = 'submitted', submitted_at = now(), submitted_by = $2, sent_on = current_date,
		channel = 'manual', channel_detail = 'direto' WHERE id = $1`

	check := func(stage string) {
		t.Helper()
		if _, _, err := w.svc.Submit(ctx, w.preparer, d.ID, w.submitRequest(), info); conflictCode(err) != "authorization_required" {
			t.Fatalf("%s: o envio deveria ser recusado por falta de autorização: %v", stage, err)
		}
		if err := w.app(directSubmit, d.ID, w.f.UserID); err == nil {
			t.Fatalf("%s: o banco aceitou submitted_at sem authorized_by", stage)
		}
		if w.Count(`SELECT count(*) FROM disputes WHERE id = $1 AND submitted_at IS NULL AND channel IS NULL`, d.ID) != 1 {
			t.Fatalf("%s: a contestação ficou com envio registrado", stage)
		}
	}
	check("rascunho")
	if _, err := w.svc.SendToReview(ctx, w.preparer, d.ID, "", info); err != nil {
		t.Fatal(err)
	}
	check("revisão interna")
	if _, err := w.svc.RequestAuthorization(ctx, w.preparer, d.ID, "", info); err != nil {
		t.Fatal(err)
	}
	check("aguardando autorização")
	if _, err := w.svc.RefuseAuthorization(ctx, w.authorizer, d.ID, "Fundamentação insuficiente.", info); err != nil {
		t.Fatal(err)
	}
	check("autorização recusada")
	if _, err := w.svc.RequestAuthorization(ctx, w.preparer, d.ID, "", info); err != nil {
		t.Fatal(err)
	}
	// Autorizar não envia: a contestação fica autorizada, sem envio, sem tarefa na fila.
	got, err := w.svc.Authorize(ctx, w.authorizer, d.ID, "Conferido.", true, info)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusAuthorized || got.SubmittedAt != nil || got.Channel != nil || w.Queue.Count() != queued {
		t.Fatalf("a autorização não pode enviar nada: %s %v", got.Status, got.SubmittedAt)
	}
	if !strings.Contains(got.Automation, "não envia") {
		t.Fatalf("aviso de automação: %s", got.Automation)
	}
	// Não existe canal integrado: qualquer canal que não seja o registro manual é recusado.
	for _, channel := range []string{"email", "api", "webhook", "automatic"} {
		req := w.submitRequest()
		req.Channel = channel
		if _, _, err := w.svc.Submit(ctx, w.preparer, d.ID, req, info); ruleCode(err) != "no_automatic_submission" {
			t.Fatalf("canal %s: %v", channel, err)
		}
	}
	if err := w.app(`UPDATE disputes SET status = 'submitted', submitted_at = now(), submitted_by = $2, sent_on = current_date,
		channel = 'api', channel_detail = 'integração' WHERE id = $1`, d.ID, w.f.UserID); err == nil {
		t.Fatal("o banco aceitou canal de envio automático")
	}
	req := w.submitRequest()
	req.ChannelDetail = ""
	if _, fields, _ := w.svc.Submit(ctx, w.preparer, d.ID, req, info); len(fields) != 1 || fields[0].Field != "channel_detail" {
		t.Fatalf("envio sem dizer como foi enviado: %+v", fields)
	}
	req = w.submitRequest()
	req.SentOn = "2999-01-01"
	if _, fields, _ := w.svc.Submit(ctx, w.preparer, d.ID, req, info); len(fields) != 1 || fields[0].Code != "in_the_future" {
		t.Fatalf("envio no futuro: %+v", fields)
	}
	// O envio é um humano registrando que enviou: canal manual, quem, quando e protocolo.
	sent, fields, err := w.svc.Submit(ctx, w.preparer, d.ID, w.submitRequest(), info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("registro do envio: %v %+v", err, fields)
	}
	if sent.Status != StatusSubmitted || sent.Channel == nil || *sent.Channel != ChannelManual || sent.SubmittedBy == nil ||
		sent.SubmittedBy.ID != w.f.UserID || sent.Protocol == nil || sent.AuthorizedBy == nil || sent.SubmittedAt.Before(*sent.AuthorizedAt) {
		t.Fatalf("envio registrado: %+v", sent.Dispute)
	}
	if w.Queue.Count() != queued {
		t.Fatal("registrar o envio enfileirou tarefa: não pode haver envio pelo sistema")
	}
	// O registro de envio não é reescrito.
	if err := w.app(`UPDATE disputes SET protocol = 'OUTRO' WHERE id = $1`, d.ID); err == nil {
		t.Fatal("o registro de envio foi alterado")
	}
}

// BR-093: quem prepara não autoriza.
func TestBR093_PreparerDoesNotAuthorize(t *testing.T) {
	w := build(t, true)
	ctx := w.ctx()
	editor := audittest.ScopeOf(w.f, w.User())
	requester := audittest.ScopeOf(w.f, w.User())
	d := w.create(w.a)
	if _, fields, err := w.svc.Update(ctx, editor, d.ID, UpdateRequest{AddFindingIDs: []string{w.b.String()}}, info); err != nil || len(fields) > 0 {
		t.Fatalf("edição: %v %+v", err, fields)
	}
	if _, err := w.svc.RequestAuthorization(ctx, requester, d.ID, "", info); err != nil {
		t.Fatal(err)
	}
	for name, scope := range map[string]db.Scope{"quem criou": w.preparer, "quem editou": editor, "quem pediu a autorização": requester} {
		if _, err := w.svc.Authorize(ctx, scope, d.ID, "", true, info); ruleCode(err) != "segregation_of_duties" {
			t.Fatalf("%s autorizando: %v", name, err)
		}
	}
	// Sem segundo fator ativo não há autorização.
	var forbidden *ForbiddenError
	if _, err := w.svc.Authorize(ctx, w.authorizer, d.ID, "", false, info); !errors.As(err, &forbidden) || forbidden.Code != "mfa_required" {
		t.Fatalf("autorizar sem MFA: %v", err)
	}
	// O banco recusa, mesmo por UPDATE direto do papel da aplicação.
	direct := `UPDATE disputes SET status = 'authorized', authorized_by = $2, authorized_at = now(), dossier = '{}'::jsonb,
		dossier_hash = repeat('a', 64) WHERE id = $1`
	for name, user := range map[string]uuid.UUID{"criador": w.f.UserID, "preparador": *requester.UserID} {
		if err := w.app(direct, d.ID, user); err == nil || !strings.Contains(err.Error(), "disputes_segregation_check") {
			t.Fatalf("UPDATE direto com o %s como autorizador: %v", name, err)
		}
	}
	if w.Count(`SELECT count(*) FROM disputes WHERE id = $1 AND authorized_by IS NULL AND status = 'awaiting_authorization'`, d.ID) != 1 {
		t.Fatal("a contestação não deveria estar autorizada")
	}
	got, err := w.svc.Authorize(ctx, w.authorizer, d.ID, "Conferido.", true, info)
	if err != nil {
		t.Fatalf("autorização por outra pessoa: %v", err)
	}
	if got.AuthorizedBy == nil || got.AuthorizedBy.ID != *w.authorizer.UserID || got.PreparedBy.ID != *requester.UserID ||
		got.AuthorizedBy.ID == got.CreatedBy.ID || got.AuthorizedAt == nil {
		t.Fatalf("autorização: %+v", got.Dispute)
	}
	if w.Count(`SELECT count(*) FROM activity_logs WHERE entity_type = 'dispute' AND entity_id = $1 AND action = 'disputes.authorized'
		AND actor_user_id = $2`, d.ID.String(), *w.authorizer.UserID) != 1 {
		t.Fatal("a autorização não foi para a trilha, com o autor")
	}
}

// BR-094: a contestação carrega as evidências anexadas no momento da autorização, congeladas por hash.
func TestBR094_DossierIsFrozenByHashAtAuthorization(t *testing.T) {
	w := build(t, true)
	ctx := w.ctx()
	// Sem evidência documental não há o que congelar: a preparação não se conclui.
	bare := w.create(w.noEvidence)
	if _, err := w.svc.RequestAuthorization(ctx, w.preparer, bare.ID, "", info); ruleCode(err) != "dispute_incomplete" {
		t.Fatalf("achado sem evidência documental: %v", err)
	}
	if bare.Actions.RequestAuthorization.Allowed || !strings.Contains(strings.Join(bare.Actions.RequestAuthorization.Reasons, " "), "BR-094") {
		t.Fatalf("bloqueio explicado: %+v", bare.Actions.RequestAuthorization)
	}

	before := w.create(w.a, w.b)
	if before.DossierHash != nil || string(before.Dossier) != "null" || before.DossierIntact != nil {
		t.Fatal("antes da autorização não há dossiê")
	}
	if _, err := w.svc.RequestAuthorization(ctx, w.preparer, before.ID, "", info); err != nil {
		t.Fatal(err)
	}
	d, err := w.svc.Authorize(ctx, w.authorizer, before.ID, "Conferido.", true, info)
	if err != nil {
		t.Fatal(err)
	}
	if d.DossierHash == nil || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(*d.DossierHash) || d.DossierIntact == nil || !*d.DossierIntact {
		t.Fatalf("hash do dossiê: %v %v", d.DossierHash, d.DossierIntact)
	}
	var dossier struct {
		Schema  string `json:"schema"`
		Dispute struct {
			ClaimedAmount string `json:"claimed_amount"`
			Grounds       string `json:"grounds"`
		} `json:"dispute"`
		Audit struct {
			ResultHash string `json:"result_hash"`
		} `json:"audit"`
		Findings []struct {
			ID            uuid.UUID `json:"id"`
			ClaimedAmount string    `json:"claimed_amount"`
			Rationale     string    `json:"rationale"`
			Evidences     []struct {
				EvidenceType string     `json:"evidence_type"`
				Hash         string     `json:"hash"`
				DocumentID   *uuid.UUID `json:"document_id"`
				Checksum     *string    `json:"document_checksum_sha256"`
			} `json:"evidences"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(d.Dossier, &dossier); err != nil {
		t.Fatal(err)
	}
	if dossier.Schema != "hermes.dispute_dossier/1" || len(dossier.Findings) != 2 || dossier.Audit.ResultHash == "" || dossier.Dispute.Grounds == "" {
		t.Fatalf("conteúdo do dossiê: %s", d.Dossier)
	}
	money(t, "valor reclamado no dossiê", dossier.Dispute.ClaimedAmount, "35.00")
	for _, f := range dossier.Findings {
		documentary := false
		for _, ev := range f.Evidences {
			if ev.Hash == "" {
				t.Fatalf("evidência sem hash no dossiê: %+v", ev)
			}
			if ev.EvidenceType == "contract_clause" && ev.DocumentID != nil && ev.Checksum != nil && *ev.Checksum != "" {
				documentary = true
			}
		}
		if !documentary || f.Rationale == "" {
			t.Fatalf("o dossiê leva as evidências do achado, com o checksum do documento: %+v", f)
		}
	}
	// O hash gravado é o SHA-256 do dossiê guardado — recalculado de forma independente.
	var recomputed string
	if err := w.Admin.QueryRow(context.Background(), `SELECT encode(sha256(convert_to(dossier::text, 'UTF8')), 'hex') FROM disputes WHERE id = $1`,
		d.ID).Scan(&recomputed); err != nil {
		t.Fatal(err)
	}
	if recomputed != *d.DossierHash {
		t.Fatalf("hash recalculado %s ≠ gravado %s", recomputed, *d.DossierHash)
	}
	// Congelado: nem o serviço nem o papel da aplicação alteram dossiê, autorização, valor ou fundamentação.
	if _, _, err := w.svc.Update(ctx, w.preparer, d.ID, UpdateRequest{Grounds: audittest.Ptr("Outra fundamentação, escrita depois.")}, info); conflictCode(err) != "dispute_locked" {
		t.Fatalf("editar depois da autorização: %v", err)
	}
	for _, set := range []string{`grounds = 'reescrita depois'`, `claimed_amount = 1`, `dossier = '{"schema":"forjado"}'::jsonb`,
		`dossier_hash = repeat('b', 64)`, `counterparty = 'Outra'`, `authorized_at = now() + interval '1 hour'`} {
		if err := w.app(`UPDATE disputes SET `+set+` WHERE id = $1`, d.ID); err == nil || !strings.Contains(err.Error(), "BR-094") {
			t.Fatalf("UPDATE direto (%s) depois da autorização: %v", set, err)
		}
	}
	// Depois da autorização o serviço não inclui nem retira achados.
	if _, _, err := w.svc.Update(ctx, w.preparer, d.ID, UpdateRequest{RemoveFindingIDs: []string{w.b.String()}}, info); conflictCode(err) != "dispute_locked" {
		t.Fatalf("retirar achado depois da autorização: %v", err)
	}
	// O que acontece depois não muda o que foi autorizado: o dossiê do envio é o da autorização.
	sent, _, err := w.svc.Submit(ctx, w.preparer, d.ID, w.submitRequest(), info)
	if err != nil {
		t.Fatal(err)
	}
	if *sent.DossierHash != *d.DossierHash || string(sent.Dossier) != string(d.Dossier) || !*sent.DossierIntact {
		t.Fatal("o dossiê mudou depois da autorização")
	}
	var authorized struct {
		Hash string `json:"dossier_hash"`
	}
	for _, ev := range sent.Events {
		if ev.EventType == "authorized" {
			_ = json.Unmarshal(ev.Payload, &authorized)
		}
	}
	if authorized.Hash != *d.DossierHash {
		t.Fatal("o evento de autorização guarda o hash do dossiê")
	}
}

// BR-095: todo evento do ciclo é append-only em dispute_events.
func TestBR095_EventsAreAppendOnly(t *testing.T) {
	w := build(t, true)
	ctx := w.ctx()
	d := w.submitted(w.a)
	for _, ev := range d.Events {
		if ev.Actor == nil || ev.OccurredAt.IsZero() || len(ev.Payload) == 0 {
			t.Fatalf("evento sem autor, instante ou conteúdo: %+v", ev)
		}
	}
	count := len(d.Events)
	if err := w.app(`UPDATE dispute_events SET payload = '{}'::jsonb WHERE dispute_id = $1`, d.ID); err == nil {
		t.Fatal("um evento da contestação foi alterado")
	}
	if err := w.app(`DELETE FROM dispute_events WHERE dispute_id = $1`, d.ID); err == nil {
		t.Fatal("um evento da contestação foi apagado")
	}
	if err := w.app(`DELETE FROM disputes WHERE id = $1`, d.ID); err == nil {
		t.Fatal("a contestação foi apagada")
	}
	if err := w.app(`DELETE FROM dispute_findings WHERE dispute_id = $1`, d.ID); err == nil {
		t.Fatal("o vínculo com o achado foi apagado")
	}
	if err := w.app(`INSERT INTO dispute_events (client_id, dispute_id, event_type) VALUES ($1, $2, 'inventado')`, w.f.ClientID, d.ID); err == nil {
		t.Fatal("tipo de evento fora do ciclo aceito")
	}
	// Cada passo acrescenta; nada some.
	got, fields, err := w.svc.AddEvent(ctx, w.preparer, d.ID, EventRequest{EventType: "note", Description: "Liguei para o gerente de contas."}, info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("anotação: %v %+v", err, fields)
	}
	if len(got.Events) != count+1 || got.Status != StatusSubmitted {
		t.Fatalf("anotação acrescenta um evento e não muda o estado: %d %s", len(got.Events), got.Status)
	}
	got, _, err = w.svc.AddEvent(ctx, w.preparer, d.ID, EventRequest{EventType: "response_recorded", Description: "Pedido negado pela contraparte.", Outcome: "rejected"}, info)
	if err != nil || got.Status != StatusRejected || len(got.Events) != count+2 {
		t.Fatalf("resposta negativa: %v", err)
	}
	if _, fields, _ := w.svc.AddEvent(ctx, w.preparer, d.ID, EventRequest{EventType: "authorized", Description: "Tentativa de forjar evento."}, info); len(fields) != 1 || fields[0].Field != "event_type" {
		t.Fatalf("evento do ciclo não é registrado à mão: %+v", fields)
	}
	closed, err := w.svc.Close(ctx, w.preparer, d.ID, CloseRequest{Outcome: "not_recovered", Reason: "Contraparte negou em definitivo."}, info)
	if err != nil {
		t.Fatal(err)
	}
	if len(closed.Events) != count+3 || w.Count(`SELECT count(*) FROM dispute_events WHERE dispute_id = $1`, d.ID) != count+3 {
		t.Fatalf("eventos depois do encerramento: %d", len(closed.Events))
	}
	if _, _, err := w.svc.AddEvent(ctx, w.preparer, d.ID, EventRequest{EventType: "note", Description: "Depois de encerrada."}, info); conflictCode(err) != "dispute_closed" {
		t.Fatalf("evento em contestação encerrada: %v", err)
	}
}

// BR-096: valor recuperado só é registrado com comprovação, e atualiza o estágio do achado de vazamento.
func TestBR096_RecoveryRequiresProofAndUpdatesLeakage(t *testing.T) {
	w := build(t, true)
	other := dbtest.NewFixture(t, w.Admin)
	ctx := w.ctx()
	w.leakageRun()
	if l := w.leakageOf(w.a); l.Stage != leakage.StageIdentified || l.DetectorKey != "excess_fee" {
		t.Fatalf("achado de vazamento antes da contestação: %s %s", l.DetectorKey, l.Stage)
	}
	d := w.authorized(w.a, w.b)
	if l := w.leakageOf(w.a); l.Stage != leakage.StageIdentified {
		t.Fatalf("autorizar não é enviar: o vazamento continua %s", l.Stage)
	}
	if _, _, err := w.svc.Submit(ctx, w.preparer, d.ID, w.submitRequest(), info); err != nil {
		t.Fatal(err)
	}
	if a, b := w.leakageOf(w.a), w.leakageOf(w.b); a.Stage != leakage.StageDisputed || b.Stage != leakage.StageDisputed {
		t.Fatalf("enviada a contestação, os achados de vazamento vão a \"em contestação\": %s %s", a.Stage, b.Stage)
	}
	today := w.svc.today()
	credit := w.Tx(w.f, audittest.Tx{Day: "2026-04-02", Kind: "adjustment", Gross: "10.00"})
	try := func(req RecoveryRequest, key string) (string, error) {
		_, fields, err := w.svc.RecordRecovery(ctx, w.preparer, d.ID, req, key, info)
		if len(fields) > 0 {
			return fields[0].Field + "/" + fields[0].Code, nil
		}
		return "", err
	}
	allocA := []AllocationRequest{{AuditFindingID: w.a.String(), Amount: "10.00"}}

	if code, _ := try(RecoveryRequest{Amount: "10.00", ReceivedOn: today, Allocations: allocA}, "k"); code != "evidence_document_id/proof_required" {
		t.Fatalf("recuperação sem comprovação: %s", code)
	}
	if code, _ := try(RecoveryRequest{Amount: "10.00", ReceivedOn: today, CreditTransactionID: credit.String(), Allocations: allocA}, ""); code != "Idempotency-Key/required" {
		t.Fatalf("sem chave de idempotência: %s", code)
	}
	if code, _ := try(RecoveryRequest{Amount: "10.00", ReceivedOn: today, EvidenceDocumentID: w.Document(other, "receipt").String(), Allocations: allocA}, "k"); code != "evidence_document_id/not_found" {
		t.Fatalf("comprovante de outro cliente: %s", code)
	}
	outflow := w.Tx(w.f, audittest.Tx{Day: "2026-04-02", Direction: "outflow", Kind: "payment", Gross: "10.00"})
	if code, _ := try(RecoveryRequest{Amount: "10.00", ReceivedOn: today, CreditTransactionID: outflow.String(), Allocations: allocA}, "k"); code != "credit_transaction_id/not_found" {
		t.Fatalf("saída não comprova recuperação: %s", code)
	}
	if code, _ := try(RecoveryRequest{Amount: "0", ReceivedOn: today, CreditTransactionID: credit.String(), Allocations: allocA}, "k"); !strings.HasPrefix(code, "amount/") {
		t.Fatalf("valor zero: %s", code)
	}
	if _, err := try(RecoveryRequest{Amount: "10.00", ReceivedOn: today, CreditTransactionID: credit.String()}, "k"); ruleCode(err) != "allocations_required" {
		t.Fatalf("dois achados, sem rateio: %v", err)
	}
	if _, err := try(RecoveryRequest{Amount: "12.00", ReceivedOn: today, CreditTransactionID: credit.String(), Allocations: allocA}, "k"); ruleCode(err) != "allocations_mismatch" {
		t.Fatalf("rateio que não fecha: %v", err)
	}
	if _, err := try(RecoveryRequest{Amount: "15.01", ReceivedOn: today, CreditTransactionID: credit.String(),
		Allocations: []AllocationRequest{{AuditFindingID: w.a.String(), Amount: "15.01"}}}, "k"); ruleCode(err) != "recovery_exceeds_claim" {
		t.Fatalf("recuperado acima do reclamado: %v", err)
	}
	// O banco recusa recuperação sem comprovação, mesmo pelo papel da aplicação.
	if err := w.app(`INSERT INTO dispute_recoveries (client_id, dispute_id, amount, currency, received_on, allocations, idempotency_key, recorded_by)
		VALUES ($1, $2, 10, 'BRL', current_date, '[]'::jsonb, 'direto', $3)`, w.f.ClientID, d.ID, w.f.UserID); err == nil || !strings.Contains(err.Error(), "dispute_recoveries_proof_check") {
		t.Fatalf("INSERT direto sem comprovação: %v", err)
	}
	if w.Count(`SELECT count(*) FROM dispute_recoveries WHERE dispute_id = $1`, d.ID) != 0 {
		t.Fatal("nenhuma recuperação deveria ter sido gravada")
	}

	// Recuperação parcial comprovada por crédito identificado.
	first := RecoveryRequest{Amount: "10.00", ReceivedOn: today, CreditTransactionID: credit.String(), Allocations: allocA, Note: "Crédito no extrato de abril."}
	got, fields, err := w.svc.RecordRecovery(ctx, w.preparer, d.ID, first, "rec-1", info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("recuperação: %v %+v", err, fields)
	}
	if got.Status != StatusPartiallyRecovered || len(got.Recoveries) != 1 || got.Recoveries[0].CreditTransactionID == nil ||
		got.Recoveries[0].RecordedBy.ID != w.f.UserID {
		t.Fatalf("recuperação parcial: %s %+v", got.Status, got.Recoveries)
	}
	money(t, "recuperado", got.RecoveredAmount, "10.00")
	la, lb := w.leakageOf(w.a), w.leakageOf(w.b)
	if la.Stage != leakage.StageRecovered || la.RecoveredAmount == nil || lb.Stage != leakage.StageDisputed || lb.RecoveredAmount != nil {
		t.Fatalf("estágio do vazamento: A=%s B=%s", la.Stage, lb.Stage)
	}
	money(t, "vazamento recuperado", *la.RecoveredAmount, "10.00")
	finding, _ := w.Audits.GetFinding(ctx, w.f.Scope(), w.a)
	money(t, "recuperado no achado de auditoria", finding.RecoveredAmount, "10.00")

	// Repetir com a mesma chave não registra de novo; a mesma chave com outro valor é conflito.
	again, _, err := w.svc.RecordRecovery(ctx, w.preparer, d.ID, first, "rec-1", info)
	if err != nil || len(again.Recoveries) != 1 {
		t.Fatalf("repetição idempotente: %v", err)
	}
	money(t, "recuperado depois da repetição", again.RecoveredAmount, "10.00")
	money(t, "vazamento depois da repetição", *w.leakageOf(w.a).RecoveredAmount, "10.00")
	changed := first
	changed.Amount = "11.00"
	changed.Allocations = []AllocationRequest{{AuditFindingID: w.a.String(), Amount: "11.00"}}
	if _, _, err := w.svc.RecordRecovery(ctx, w.preparer, d.ID, changed, "rec-1", info); conflictCode(err) != "idempotency_conflict" {
		t.Fatalf("mesma chave, outro valor: %v", err)
	}

	// Estorno: o registro fica, com autor e motivo; o vazamento volta a "em contestação".
	reversed, err := w.svc.ReverseRecovery(ctx, w.authorizer, d.ID, got.Recoveries[0].ID, "Crédito era de outra operação.", info)
	if err != nil {
		t.Fatal(err)
	}
	if reversed.Status != StatusInProgress || len(reversed.Recoveries) != 1 || reversed.Recoveries[0].ReversedAt == nil ||
		reversed.Recoveries[0].ReversedBy == nil || reversed.Recoveries[0].ReversalReason == nil {
		t.Fatalf("estorno: %s %+v", reversed.Status, reversed.Recoveries)
	}
	money(t, "recuperado depois do estorno", reversed.RecoveredAmount, "0")
	if l := w.leakageOf(w.a); l.Stage != leakage.StageDisputed || l.RecoveredAmount != nil {
		t.Fatalf("vazamento depois do estorno: %s", l.Stage)
	}
	if _, err := w.svc.ReverseRecovery(ctx, w.authorizer, d.ID, got.Recoveries[0].ID, "Estornar de novo.", info); conflictCode(err) != "recovery_already_reversed" {
		t.Fatalf("estornar duas vezes: %v", err)
	}

	// Recuperação integral, comprovada por documento, rateada entre os dois achados.
	receipt := w.Document(w.f, "receipt")
	full, fields, err := w.svc.RecordRecovery(ctx, w.preparer, d.ID, RecoveryRequest{Amount: "35.00", ReceivedOn: today,
		EvidenceDocumentID: receipt.String(), Allocations: []AllocationRequest{{AuditFindingID: w.a.String(), Amount: "15.00"},
			{AuditFindingID: w.b.String(), Amount: "20.00"}}}, "rec-2", info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("recuperação integral: %v %+v", err, fields)
	}
	if full.Status != StatusRecovered || full.Actions.RecordRecovery.Allowed {
		t.Fatalf("recuperação integral: %s", full.Status)
	}
	money(t, "recuperado total", full.RecoveredAmount, "35.00")
	money(t, "vazamento A", *w.leakageOf(w.a).RecoveredAmount, "15.00")
	money(t, "vazamento B", *w.leakageOf(w.b).RecoveredAmount, "20.00")
	// O indicador "recuperado" do vazamento mostra o comprovado, por moeda, e nada em "em contestação".
	summary, err := w.leak.Summary(ctx, w.f.Scope(), leakage.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range summary.Stages {
		switch stage.Stage {
		case leakage.StageRecovered:
			if len(stage.Values) != 1 || stage.Values[0].Currency != "BRL" || stage.Values[0].Estimated {
				t.Fatalf("total recuperado: %+v", stage.Values)
			}
			money(t, "indicador recuperado", *stage.Values[0].Amount, "35.00")
		case leakage.StageDisputed:
			if stage.Count != 0 {
				t.Fatalf("nada deveria continuar em contestação: %+v", stage)
			}
		}
	}
	if _, err := w.svc.Close(ctx, w.preparer, d.ID, CloseRequest{Outcome: "not_recovered", Reason: "Tentativa de outro desfecho."}, info); ruleCode(err) != "outcome_mismatch" {
		t.Fatalf("desfecho contrário aos valores: %v", err)
	}
}

// Contestação retirada libera os achados, e encerrada sem recuperação descarta o vazamento como irrecuperável.
func TestWithdrawnAndUnrecoveredDisputes(t *testing.T) {
	w := build(t, true)
	ctx := w.ctx()
	w.leakageRun()
	first := w.submitted(w.a)
	if _, err := w.svc.Close(ctx, w.preparer, first.ID, CloseRequest{Reason: "Sem desfecho informado."}, info); ruleCode(err) != "outcome_required" {
		t.Fatalf("encerrar sem desfecho: %v", err)
	}
	if _, err := w.svc.Close(ctx, w.preparer, first.ID, CloseRequest{Outcome: "withdrawn", Reason: "curto"}, info); ruleCode(err) != "reason_required" {
		t.Fatalf("encerrar sem motivo: %v", err)
	}
	closed, err := w.svc.Close(ctx, w.preparer, first.ID, CloseRequest{Outcome: "withdrawn", Reason: "Cliente desistiu da reclamação."}, info)
	if err != nil {
		t.Fatal(err)
	}
	if closed.Status != StatusClosed || *closed.CloseOutcome != "withdrawn" || closed.Findings[0].Active {
		t.Fatalf("retirada: %+v", closed.Dispute)
	}
	if l := w.leakageOf(w.a); l.Stage != leakage.StageValidated {
		t.Fatalf("retirada devolve o vazamento a validado: %s", l.Stage)
	}
	// O achado liberado pode ser contestado de novo; o histórico da primeira permanece.
	second := w.submitted(w.a)
	if second.ID == first.ID || second.Code == first.Code {
		t.Fatal("nova contestação deveria ser outra")
	}
	lost, err := w.svc.Close(ctx, w.preparer, second.ID, CloseRequest{Outcome: "not_recovered", Reason: "Contraparte negou em definitivo."}, info)
	if err != nil || *lost.CloseOutcome != "not_recovered" {
		t.Fatalf("não recuperado: %v", err)
	}
	l := w.leakageOf(w.a)
	if l.Stage != leakage.StageDismissed || l.DismissKind == nil || *l.DismissKind != "unrecoverable" {
		t.Fatalf("sem recuperação, o vazamento é descartado como irrecuperável: %s", l.Stage)
	}
	// Rascunho não enviado só se encerra como retirada.
	draft := w.create(w.b)
	if _, err := w.svc.Close(ctx, w.preparer, draft.ID, CloseRequest{Outcome: "not_recovered", Reason: "Nunca foi enviada."}, info); ruleCode(err) != "outcome_mismatch" {
		t.Fatalf("não enviada encerrada como não recuperada: %v", err)
	}
}

// Edição na preparação: achados entram e saem com histórico; moedas não se misturam.
func TestPreparationEdits(t *testing.T) {
	w := build(t, true)
	ctx := w.ctx()
	d := w.create(w.a)
	got, fields, err := w.svc.Update(ctx, w.preparer, d.ID, UpdateRequest{AddFindingIDs: []string{w.b.String()},
		Deadline: audittest.Ptr("2027-01-31"), Counterparty: audittest.Ptr("Adquirente Teste S.A. — Jurídico")}, info)
	if err != nil || len(fields) > 0 {
		t.Fatalf("edição: %v %+v", err, fields)
	}
	money(t, "valor reclamado recalculado", got.ClaimedAmount, "35.00")
	if got.FindingCount != 2 || got.Deadline == nil || *got.Deadline != "2027-01-31" {
		t.Fatalf("edição: %+v", got.Dispute)
	}
	got, _, err = w.svc.Update(ctx, w.preparer, d.ID, UpdateRequest{RemoveFindingIDs: []string{w.a.String()}}, info)
	if err != nil {
		t.Fatal(err)
	}
	money(t, "valor reclamado depois da remoção", got.ClaimedAmount, "20.00")
	removed := 0
	for _, f := range got.Findings {
		if !f.Active {
			removed++
		}
	}
	if got.FindingCount != 1 || removed != 1 {
		t.Fatalf("o achado removido fica no histórico, inativo: %d ativos, %d removidos", got.FindingCount, removed)
	}
	if _, _, err := w.svc.Update(ctx, w.preparer, d.ID, UpdateRequest{RemoveFindingIDs: []string{w.b.String()}}, info); ruleCode(err) != "dispute_without_findings" {
		t.Fatalf("contestação sem achados: %v", err)
	}
	if _, _, err := w.svc.Update(ctx, w.preparer, d.ID, UpdateRequest{AddFindingIDs: []string{w.kept.String()}}, info); ruleCode(err) != "finding_not_disputable" {
		t.Fatalf("incluir achado sem conclusão: %v", err)
	}
	if _, fields, _ := w.svc.Update(ctx, w.preparer, d.ID, UpdateRequest{Counterparty: audittest.Ptr("  ")}, info); len(fields) != 1 || fields[0].Field != "counterparty" {
		t.Fatalf("contraparte em branco: %+v", fields)
	}
	// Sem fundamentação a preparação não se conclui.
	if _, _, err := w.svc.Update(ctx, w.preparer, d.ID, UpdateRequest{Grounds: audittest.Ptr("")}, info); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.RequestAuthorization(ctx, w.preparer, d.ID, "", info); ruleCode(err) != "dispute_incomplete" {
		t.Fatalf("pedido de autorização sem fundamentação: %v", err)
	}
}

// Isolamento por cliente: contestação fora do escopo é "não encontrada".
func TestClientIsolation(t *testing.T) {
	w := build(t, true)
	other := dbtest.NewFixture(t, w.Admin)
	ctx := w.ctx()
	d := w.create(w.a)
	if _, err := w.svc.RequestAuthorization(ctx, w.preparer, d.ID, "", info); err != nil {
		t.Fatal(err)
	}
	outsider := other.Scope()
	if _, err := w.svc.Get(ctx, outsider, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("leitura fora do escopo: %v", err)
	}
	if _, err := w.svc.Authorize(ctx, outsider, d.ID, "", true, info); !errors.Is(err, ErrNotFound) {
		t.Fatalf("autorização fora do escopo: %v", err)
	}
	if _, _, err := w.svc.Submit(ctx, outsider, d.ID, w.submitRequest(), info); !errors.Is(err, ErrNotFound) {
		t.Fatalf("envio fora do escopo: %v", err)
	}
	if _, _, err := w.svc.Update(ctx, outsider, d.ID, UpdateRequest{Grounds: audittest.Ptr("Alteração de fora do escopo.")}, info); !errors.Is(err, ErrNotFound) {
		t.Fatalf("edição fora do escopo: %v", err)
	}
	if _, err := w.svc.Close(ctx, outsider, d.ID, CloseRequest{Outcome: "withdrawn", Reason: "Encerrar de fora do escopo."}, info); !errors.Is(err, ErrNotFound) {
		t.Fatalf("encerramento fora do escopo: %v", err)
	}
	if _, fields, _ := w.svc.Create(ctx, outsider, CreateRequest{AuditID: w.auditID.String(), FindingIDs: []string{w.b.String()},
		Counterparty: "Adquirente"}, info); len(fields) != 1 || fields[0].Field != "audit_id" || fields[0].Code != "not_found" {
		t.Fatalf("contestação sobre auditoria de outro cliente: %+v", fields)
	}
	list, _, err := w.svc.List(ctx, outsider, Filter{})
	if err != nil || len(list) != 0 {
		t.Fatalf("listagem fora do escopo: %v %d", err, len(list))
	}
	mine, _, err := w.svc.List(ctx, w.preparer, Filter{Statuses: []string{StatusAwaitingAuthorization}})
	if err != nil || len(mine) != 1 || mine[0].ID != d.ID {
		t.Fatalf("listagem do próprio cliente: %v %d", err, len(mine))
	}
	if w.Count(`SELECT count(*) FROM disputes WHERE id = $1 AND status = 'awaiting_authorization' AND authorized_by IS NULL`, d.ID) != 1 {
		t.Fatal("a contestação foi alterada de fora do escopo")
	}
}
