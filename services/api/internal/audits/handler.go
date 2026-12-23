package audits

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/audits/engine"
	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const maxRequestBody = 256 << 10

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// Register registra as rotas de auditoria, achados e análise de taxas no grupo privado já autenticado.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("audits.read")
	run := identity.RequirePermission("audits.run")
	classify := identity.RequirePermission("audits.classify")
	approve := identity.RequirePermission("audits.approve")

	a := r.Group("/audits")
	a.POST("", run, h.createAudit)
	a.GET("", read, h.listAudits)
	a.GET("/:id", read, h.getAudit)
	a.PATCH("/:id", run, h.updateAudit)
	a.POST("/:id/run", run, h.runAudit)
	a.GET("/:id/findings", read, h.listAuditFindings)
	a.POST("/:id/approve", approve, h.approveAudit)
	a.POST("/:id/reject", approve, h.rejectAudit)
	a.POST("/:id/close", approve, h.closeAudit)

	f := r.Group("/findings")
	f.GET("", read, h.listFindings)
	f.GET("/:id", read, h.getFinding)
	f.PATCH("/:id/classification", classify, h.classify)
	f.POST("/:id/approve", approve, h.approveFinding)
	f.POST("/:id/reject", approve, h.rejectFinding)
	f.POST("/:id/reopen", approve, h.reopenFinding)
	f.POST("/:id/reevaluation/resolve", classify, h.resolveReevaluation)
	f.POST("/:id/evidences", classify, h.addEvidence)
	f.DELETE("/:id/evidences/:evidence_id", classify, h.revokeEvidence)

	r.GET("/fees/analysis", identity.RequirePermission("fees.read"), h.feeAnalysis)
}

func requestInfo(c *gin.Context) RequestInfo {
	return RequestInfo{RequestID: httpx.RequestID(c), IP: c.ClientIP(), UserAgent: c.Request.UserAgent()}
}

func scopeOf(c *gin.Context) (db.Scope, bool) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
	}
	return scope, ok
}

func pathID(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return uuid.Nil, false
	}
	return id, true
}

func decodeBody(c *gin.Context, dst any, optional bool) bool {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBody+1))
	if err != nil || len(raw) > maxRequestBody {
		httpx.BadRequest(c, "Corpo da requisição ilegível ou grande demais")
		return false
	}
	if optional && len(strings.TrimSpace(string(raw))) == 0 {
		return true
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		httpx.BadRequest(c, "JSON inválido")
		return false
	}
	return true
}

// fail traduz os erros do serviço. Devolve true quando já respondeu.
func fail(c *gin.Context, fields []httpx.FieldError, err error, notFound string) bool {
	var conflictErr *ConflictError
	var ruleErr *RuleError
	switch {
	case len(fields) > 0:
		httpx.Unprocessable(c, "A requisição tem campos inválidos", fields...)
	case err == nil:
		return false
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, notFound)
	case errors.Is(err, errInvalidCursor):
		httpx.Unprocessable(c, "Cursor inválido", httpx.FieldError{Field: "cursor", Code: "invalid_cursor"})
	case errors.As(err, &conflictErr):
		httpx.Fail(c, http.StatusConflict, conflictErr.Code, "Conflito de estado", conflictErr.Detail)
	case errors.As(err, &ruleErr):
		var fieldErrors []httpx.FieldError
		if ruleErr.Field != "" {
			fieldErrors = append(fieldErrors, httpx.FieldError{Field: ruleErr.Field, Code: ruleErr.Code})
		}
		httpx.Fail(c, http.StatusUnprocessableEntity, ruleErr.Code, "Regra de negócio não atendida", ruleErr.Detail, fieldErrors...)
	default:
		_ = c.Error(err)
		httpx.Internal(c)
	}
	return true
}

type query struct {
	c      *gin.Context
	fields []httpx.FieldError
}

func (q *query) text(name string) string { return strings.TrimSpace(q.c.Query(name)) }

func (q *query) uuid(name string) *uuid.UUID {
	raw := q.text(name)
	if raw == "" {
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		q.fields = append(q.fields, httpx.FieldError{Field: name, Code: "invalid_uuid"})
		return nil
	}
	return &id
}

func (q *query) oneOf(name string, accepted []string) string {
	value := q.text(name)
	if value != "" && !oneOf(value, accepted) {
		q.fields = append(q.fields, httpx.FieldError{Field: name, Code: "invalid_value"})
		return ""
	}
	return value
}

// list lê um parâmetro repetido ou separado por vírgulas, validando cada valor.
func (q *query) list(name string, accepted []string) []string {
	var out []string
	for _, raw := range q.c.QueryArray(name) {
		for _, part := range strings.Split(raw, ",") {
			value := strings.TrimSpace(part)
			if value == "" {
				continue
			}
			if !oneOf(value, accepted) {
				q.fields = append(q.fields, httpx.FieldError{Field: name, Code: "invalid_value"})
				continue
			}
			if !oneOf(value, out) {
				out = append(out, value)
			}
		}
	}
	return out
}

func (q *query) limit() int {
	raw := q.text("limit")
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		q.fields = append(q.fields, httpx.FieldError{Field: "limit", Code: "invalid_value"})
		return 0
	}
	return n
}

func (q *query) boolean(name string) *bool {
	switch q.text(name) {
	case "":
		return nil
	case "true":
		v := true
		return &v
	case "false":
		v := false
		return &v
	}
	q.fields = append(q.fields, httpx.FieldError{Field: name, Code: "invalid_value"})
	return nil
}

func (q *query) day(name string) *string {
	raw := q.text(name)
	if raw == "" {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, raw); err != nil {
		q.fields = append(q.fields, httpx.FieldError{Field: name, Code: "invalid_date"})
		return nil
	}
	return &raw
}

func (q *query) ok() bool {
	if len(q.fields) > 0 {
		httpx.Unprocessable(q.c, "Parâmetros de consulta inválidos", q.fields...)
		return false
	}
	return true
}

func (h *Handler) createAudit(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	var req CreateAuditRequest
	if !decodeBody(c, &req, false) {
		return
	}
	audit, fields, err := h.service.CreateAudit(c.Request.Context(), scope, req, requestInfo(c))
	if fail(c, fields, err, "Auditoria não encontrada") {
		return
	}
	status := http.StatusCreated
	if req.Run {
		status = http.StatusAccepted
	}
	c.JSON(status, audit)
}

func (h *Handler) listAudits(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	f := AuditFilter{ClientID: q.uuid("client_id"), Status: q.oneOf("status", Statuses),
		Category: q.oneOf("category", Categories), Limit: q.limit(), Cursor: q.text("cursor")}
	if !q.ok() {
		return
	}
	list, page, err := h.service.ListAudits(c.Request.Context(), scope, f)
	if fail(c, nil, err, "") {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: list, Page: page})
}

func (h *Handler) getAudit(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	audit, err := h.service.GetAudit(c.Request.Context(), scope, id)
	if fail(c, nil, err, "Auditoria não encontrada") {
		return
	}
	c.JSON(http.StatusOK, audit)
}

func (h *Handler) updateAudit(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req UpdateAuditRequest
	if !decodeBody(c, &req, false) {
		return
	}
	audit, fields, err := h.service.UpdateAudit(c.Request.Context(), scope, id, req, requestInfo(c))
	if fail(c, fields, err, "Auditoria não encontrada") {
		return
	}
	c.JSON(http.StatusOK, audit)
}

func (h *Handler) runAudit(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	audit, err := h.service.RequestRun(c.Request.Context(), scope, id, requestInfo(c))
	if fail(c, nil, err, "Auditoria não encontrada") {
		return
	}
	c.JSON(http.StatusAccepted, audit)
}

func (h *Handler) auditDecision(c *gin.Context, do func(scope db.Scope, id uuid.UUID, req DecisionRequest) (*Audit, error)) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req DecisionRequest
	if !decodeBody(c, &req, true) {
		return
	}
	audit, err := do(scope, id, req)
	if fail(c, nil, err, "Auditoria não encontrada") {
		return
	}
	c.JSON(http.StatusOK, audit)
}

func (h *Handler) approveAudit(c *gin.Context) {
	h.auditDecision(c, func(scope db.Scope, id uuid.UUID, req DecisionRequest) (*Audit, error) {
		return h.service.ApproveAudit(c.Request.Context(), scope, id, req.Note, requestInfo(c))
	})
}

func (h *Handler) rejectAudit(c *gin.Context) {
	h.auditDecision(c, func(scope db.Scope, id uuid.UUID, req DecisionRequest) (*Audit, error) {
		return h.service.RejectAudit(c.Request.Context(), scope, id, req.Reason, requestInfo(c))
	})
}

func (h *Handler) closeAudit(c *gin.Context) {
	h.auditDecision(c, func(scope db.Scope, id uuid.UUID, req DecisionRequest) (*Audit, error) {
		return h.service.CloseAudit(c.Request.Context(), scope, id, req.Reason, requestInfo(c))
	})
}

func findingFilter(q *query) FindingFilter {
	return FindingFilter{
		ClientID: q.uuid("client_id"), AuditID: q.uuid("audit_id"), CompanyID: q.uuid("company_id"),
		TransactionID:     q.uuid("transaction_id"),
		Classifications:   q.list("classification", engine.Classifications),
		Statuses:          q.list("status", FindingStatuses),
		FeeTypes:          q.list("fee_type", categoryFeeTypes["all"]),
		ExpectedSource:    q.oneOf("expected_source", ExpectedSources),
		NeedsReevaluation: q.boolean("needs_reevaluation"), HasImpact: q.boolean("has_impact"),
		AfterContractEnd: q.boolean("charged_after_contract_end"), Active: q.boolean("active"),
		AuditStatuses: q.list("audit_status", Statuses), Currency: strings.ToUpper(q.text("currency")),
		DateFrom: q.day("date_from"), DateTo: q.day("date_to"), Limit: q.limit(), Cursor: q.text("cursor"),
	}
}

func (h *Handler) listFindings(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	f := findingFilter(q)
	if !q.ok() {
		return
	}
	list, page, err := h.service.ListFindings(c.Request.Context(), scope, f)
	if fail(c, nil, err, "") {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: list, Page: page})
}

func (h *Handler) listAuditFindings(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	q := &query{c: c}
	f := findingFilter(q)
	if !q.ok() {
		return
	}
	// 404 para auditoria fora do escopo, em vez de lista vazia.
	if _, err := h.service.GetAudit(c.Request.Context(), scope, id); fail(c, nil, err, "Auditoria não encontrada") {
		return
	}
	f.AuditID = &id
	list, page, err := h.service.ListFindings(c.Request.Context(), scope, f)
	if fail(c, nil, err, "") {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: list, Page: page})
}

func (h *Handler) getFinding(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	detail, err := h.service.GetFinding(c.Request.Context(), scope, id)
	if fail(c, nil, err, "Achado não encontrado") {
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (h *Handler) classify(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req ClassifyRequest
	if !decodeBody(c, &req, false) {
		return
	}
	canApprove := false
	if principal, ok := identity.CurrentPrincipal(c); ok {
		canApprove = principal.Can("audits.approve")
	}
	detail, err := h.service.Classify(c.Request.Context(), scope, id, req, canApprove, requestInfo(c))
	if fail(c, nil, err, "Achado não encontrado") {
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (h *Handler) findingDecision(c *gin.Context, do func(scope db.Scope, id uuid.UUID, req DecisionRequest) (*FindingDetail, error)) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req DecisionRequest
	if !decodeBody(c, &req, true) {
		return
	}
	detail, err := do(scope, id, req)
	if fail(c, nil, err, "Achado não encontrado") {
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (h *Handler) approveFinding(c *gin.Context) {
	h.findingDecision(c, func(scope db.Scope, id uuid.UUID, req DecisionRequest) (*FindingDetail, error) {
		return h.service.ApproveFinding(c.Request.Context(), scope, id, req.Note, requestInfo(c))
	})
}

func (h *Handler) rejectFinding(c *gin.Context) {
	h.findingDecision(c, func(scope db.Scope, id uuid.UUID, req DecisionRequest) (*FindingDetail, error) {
		return h.service.RejectFinding(c.Request.Context(), scope, id, req.Reason, requestInfo(c))
	})
}

func (h *Handler) reopenFinding(c *gin.Context) {
	h.findingDecision(c, func(scope db.Scope, id uuid.UUID, req DecisionRequest) (*FindingDetail, error) {
		return h.service.ReopenFinding(c.Request.Context(), scope, id, req.Reason, requestInfo(c))
	})
}

func (h *Handler) resolveReevaluation(c *gin.Context) {
	h.findingDecision(c, func(scope db.Scope, id uuid.UUID, req DecisionRequest) (*FindingDetail, error) {
		return h.service.ResolveReevaluation(c.Request.Context(), scope, id, req.Note, requestInfo(c))
	})
}

func (h *Handler) addEvidence(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req EvidenceRequest
	if !decodeBody(c, &req, false) {
		return
	}
	detail, fields, err := h.service.AddEvidence(c.Request.Context(), scope, id, req, requestInfo(c))
	if fail(c, fields, err, "Achado não encontrado") {
		return
	}
	c.JSON(http.StatusCreated, detail)
}

// revokeEvidence atende o DELETE: nada é apagado — a evidência é revogada, com o motivo informado em
// reason (corpo JSON ou query string).
func (h *Handler) revokeEvidence(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	evidenceID, ok := pathID(c, "evidence_id")
	if !ok {
		return
	}
	var req DecisionRequest
	if !decodeBody(c, &req, true) {
		return
	}
	if strings.TrimSpace(req.Reason) == "" {
		req.Reason = c.Query("reason")
	}
	detail, err := h.service.RevokeEvidence(c.Request.Context(), scope, id, evidenceID, req.Reason, requestInfo(c))
	if fail(c, nil, err, "Evidência não encontrada") {
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (h *Handler) feeAnalysis(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	f := FeeAnalysisFilter{
		ClientID: q.uuid("client_id"), CompanyID: q.uuid("company_id"), AccountID: q.uuid("financial_account_id"),
		ProviderKey: q.text("provider_key"), FeeTypes: q.list("fee_type", categoryFeeTypes["all"]),
		DateFrom: q.day("date_from"), DateTo: q.day("date_to"), GroupBy: q.oneOf("group_by", FeeGroupings),
	}
	if !q.ok() {
		return
	}
	out, err := h.service.FeeAnalysis(c.Request.Context(), scope, f)
	if fail(c, nil, err, "") {
		return
	}
	c.JSON(http.StatusOK, out)
}
