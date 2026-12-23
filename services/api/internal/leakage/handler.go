package leakage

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

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const maxRequestBody = 64 << 10

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// Register registra as rotas de vazamento de receita no grupo privado já autenticado.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("leakage.read")
	g := r.Group("/leakage")
	g.GET("/summary", read, h.summary)
	g.GET("/detectors", read, h.detectors)
	g.GET("/findings", read, h.listFindings)
	g.GET("/findings/:id", read, h.getFinding)
	g.POST("/findings/:id/promote", identity.RequirePermission("audits.classify"), h.promote)
	g.GET("/runs", read, h.listRuns)
	g.GET("/runs/:id", read, h.getRun)
	g.POST("/runs", identity.RequirePermission("audits.run"), h.createRun)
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

func pathID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return uuid.Nil, false
	}
	return id, true
}

func decodeBody(c *gin.Context, dst any) bool {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBody+1))
	if err != nil || len(raw) > maxRequestBody {
		httpx.BadRequest(c, "Corpo da requisição ilegível ou grande demais")
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		httpx.BadRequest(c, "JSON inválido")
		return false
	}
	return true
}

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

func (q *query) bad(name, code string) {
	q.fields = append(q.fields, httpx.FieldError{Field: name, Code: code})
}

func (q *query) uuid(name string) *uuid.UUID {
	raw := q.text(name)
	if raw == "" {
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		q.bad(name, "invalid_uuid")
		return nil
	}
	return &id
}

func (q *query) list(name string, accepted []string) []string {
	var out []string
	for _, raw := range q.c.QueryArray(name) {
		for _, part := range strings.Split(raw, ",") {
			value := strings.TrimSpace(part)
			if value == "" {
				continue
			}
			if !oneOf(value, accepted) {
				q.bad(name, "invalid_value")
				continue
			}
			if !oneOf(value, out) {
				out = append(out, value)
			}
		}
	}
	return out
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
	q.bad(name, "invalid_value")
	return nil
}

func (q *query) day(name string) *string {
	raw := q.text(name)
	if raw == "" {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, raw); err != nil {
		q.bad(name, "invalid_date")
		return nil
	}
	return &raw
}

func (q *query) limit() int {
	raw := q.text("limit")
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		q.bad("limit", "invalid_value")
		return 0
	}
	return n
}

func (q *query) filter() Filter {
	f := Filter{ClientID: q.uuid("client_id"), CompanyID: q.uuid("company_id"), Stages: q.list("stage", Stages),
		DetectorKeys: q.list("detector_key", DetectorKeys()), Currency: strings.ToUpper(q.text("currency")),
		IsRecurring: q.boolean("is_recurring"), Estimated: q.boolean("amount_is_estimate"),
		AuditFindingID: q.uuid("audit_finding_id"), DateFrom: q.day("date_from"), DateTo: q.day("date_to"),
		Limit: q.limit(), Cursor: q.text("cursor")}
	if f.Currency != "" && len(f.Currency) != 3 {
		q.bad("currency", "invalid_value")
	}
	return f
}

func (q *query) ok() bool {
	if len(q.fields) > 0 {
		httpx.Unprocessable(q.c, "Parâmetros de consulta inválidos", q.fields...)
		return false
	}
	return true
}

func (h *Handler) summary(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	f := q.filter()
	if !q.ok() {
		return
	}
	out, err := h.service.Summary(c.Request.Context(), scope, f)
	if fail(c, nil, err, "") {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) detectors(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	f := q.filter()
	if !q.ok() {
		return
	}
	out, err := h.service.DetectorsSummary(c.Request.Context(), scope, f)
	if fail(c, nil, err, "") {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out, "meta": gin.H{"notice": summaryNotice}})
}

func (h *Handler) listFindings(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	f := q.filter()
	if !q.ok() {
		return
	}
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
	id, ok := pathID(c)
	if !ok {
		return
	}
	detail, err := h.service.GetFinding(c.Request.Context(), scope, id)
	if fail(c, nil, err, "Achado de vazamento não encontrado") {
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (h *Handler) promote(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req PromoteRequest
	if !decodeBody(c, &req) {
		return
	}
	detail, fields, err := h.service.Promote(c.Request.Context(), scope, id, req, requestInfo(c))
	if fail(c, fields, err, "Achado de vazamento não encontrado") {
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (h *Handler) listRuns(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	f := RunFilter{ClientID: q.uuid("client_id"), Limit: q.limit(), Cursor: q.text("cursor")}
	if status := q.text("status"); status != "" {
		if !oneOf(status, RunStatuses) {
			q.bad("status", "invalid_value")
		}
		f.Status = status
	}
	if !q.ok() {
		return
	}
	list, page, err := h.service.ListRuns(c.Request.Context(), scope, f)
	if fail(c, nil, err, "") {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: list, Page: page})
}

func (h *Handler) getRun(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	run, err := h.service.GetRun(c.Request.Context(), scope, id)
	if fail(c, nil, err, "Execução não encontrada") {
		return
	}
	c.JSON(http.StatusOK, run)
}

func (h *Handler) createRun(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	var req CreateRunRequest
	if !decodeBody(c, &req) {
		return
	}
	run, fields, err := h.service.CreateRun(c.Request.Context(), scope, req, requestInfo(c))
	if fail(c, fields, err, "") {
		return
	}
	c.JSON(http.StatusAccepted, run)
}
