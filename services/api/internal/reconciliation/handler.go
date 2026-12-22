package reconciliation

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
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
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

// Register registra as rotas de conciliação no grupo privado já autenticado.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("reconciliation.read")
	run := identity.RequirePermission("reconciliation.run")
	match := identity.RequirePermission("reconciliation.match")
	approve := identity.RequirePermission("reconciliation.approve")

	g := r.Group("/reconciliation")
	g.GET("/summary", read, h.summary)
	g.POST("/runs", run, h.createRun)
	g.GET("/runs", read, h.listRuns)
	g.GET("/runs/:id", read, h.getRun)
	g.GET("/runs/:id/items", read, h.listRunItems)
	g.GET("/items", read, h.listItems)
	g.GET("/items/:id", read, h.getItem)
	g.POST("/items/:id/approve", approve, h.approve)
	g.POST("/items/:id/reject", approve, h.reject)
	g.POST("/items/:id/unmatch", match, h.unmatch)
	g.POST("/matches", match, h.manualMatch)
	g.GET("/review-queue", read, h.reviewQueue)
	g.GET("/records/:kind/:id/candidates", read, h.candidates)
	g.GET("/records/:kind/:id/history", read, h.history)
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

// fail traduz os erros do serviço. Devolve true quando já respondeu.
func fail(c *gin.Context, fields []httpx.FieldError, err error, notFound string) bool {
	var conflict *ConflictError
	switch {
	case len(fields) > 0:
		httpx.Unprocessable(c, "A requisição tem campos inválidos", fields...)
	case err == nil:
		return false
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, notFound)
	case errors.Is(err, errInvalidCursor):
		httpx.Unprocessable(c, "Cursor inválido", httpx.FieldError{Field: "cursor", Code: "invalid_cursor"})
	case errors.As(err, &conflict):
		httpx.Fail(c, http.StatusConflict, conflict.Code, "Conflito de estado", conflict.Detail)
	default:
		_ = c.Error(err)
		httpx.Internal(c)
	}
	return true
}

// query lê os parâmetros de consulta acumulando os erros de campo.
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
	if value != "" && !contains(accepted, value) {
		q.fields = append(q.fields, httpx.FieldError{Field: name, Code: "invalid_value"})
		return ""
	}
	return value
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

// day lê uma data civil AAAA-MM-DD no fuso da instância; endOfDay devolve o início do dia seguinte.
func (q *query) day(name string, endOfDay bool) *time.Time {
	raw := q.text(name)
	if raw == "" {
		return nil
	}
	at, err := time.ParseInLocation(time.DateOnly, raw, txfilter.Location())
	if err != nil {
		q.fields = append(q.fields, httpx.FieldError{Field: name, Code: "invalid_date"})
		return nil
	}
	if endOfDay {
		at = at.AddDate(0, 0, 1)
	}
	return &at
}

func (q *query) ok() bool {
	if len(q.fields) > 0 {
		httpx.Unprocessable(q.c, "Parâmetros de consulta inválidos", q.fields...)
		return false
	}
	return true
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func (h *Handler) createRun(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	var body struct {
		ClientID           string `json:"client_id"`
		CompanyID          string `json:"company_id"`
		FinancialAccountID string `json:"financial_account_id"`
		PeriodStart        string `json:"period_start"`
		PeriodEnd          string `json:"period_end"`
	}
	if !decodeBody(c, &body) {
		return
	}
	run, fields, err := h.service.CreateRun(c.Request.Context(), scope, CreateRunRequest{
		ClientID: body.ClientID, CompanyID: body.CompanyID, FinancialAccountID: body.FinancialAccountID,
		PeriodStart: body.PeriodStart, PeriodEnd: body.PeriodEnd,
	}, requestInfo(c))
	if fail(c, fields, err, "") {
		return
	}
	c.JSON(http.StatusAccepted, run)
}

func (h *Handler) listRuns(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	filter := RunFilter{ClientID: q.uuid("client_id"), Status: q.oneOf("status", RunStatuses), Limit: q.limit(),
		Cursor: q.text("cursor")}
	if !q.ok() {
		return
	}
	runs, page, err := h.service.ListRuns(c.Request.Context(), scope, filter)
	if fail(c, nil, err, "") {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: runs, Page: page})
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
	if fail(c, nil, err, "Execução de conciliação inexistente") {
		return
	}
	c.JSON(http.StatusOK, run)
}

func (q *query) itemFilter() ItemFilter {
	f := ItemFilter{
		ClientID: q.uuid("client_id"), CompanyID: q.uuid("company_id"),
		FinancialAccountID: q.uuid("financial_account_id"), RunID: q.uuid("run_id"),
		TransactionID: q.uuid("transaction_id"), MovementID: q.uuid("movement_id"),
		ReviewState: q.oneOf("review_state", ReviewStates), MatchType: q.oneOf("match_type", MatchTypes),
		Origin: q.oneOf("origin", Origins), ReasonCode: q.text("reason_code"),
		Limit: q.limit(), Cursor: q.text("cursor"),
	}
	// status aceita vários valores: repetido (?status=a&status=b) ou separado por vírgula.
	for _, raw := range q.c.QueryArray("status") {
		for _, value := range strings.Split(raw, ",") {
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			if !contains(Statuses, value) {
				q.fields = append(q.fields, httpx.FieldError{Field: "status", Code: "invalid_value"})
				continue
			}
			f.Statuses = append(f.Statuses, value)
		}
	}
	if currency := strings.ToUpper(q.text("currency")); currency != "" {
		if len(currency) != 3 {
			q.fields = append(q.fields, httpx.FieldError{Field: "currency", Code: "invalid_value"})
		} else {
			f.Currency = currency
		}
	}
	return f
}

func (h *Handler) respondItems(c *gin.Context, scope db.Scope, filter ItemFilter) {
	items, page, err := h.service.ListItems(c.Request.Context(), scope, filter)
	if fail(c, nil, err, "") {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items, Page: page})
}

// listItems lista os resultados. Sem o parâmetro active só vêm os vigentes; active=all traz também
// os encerrados.
func (h *Handler) listItems(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	filter := q.itemFilter()
	switch q.text("active") {
	case "":
		active := true
		filter.Active = &active
	case "all":
	default:
		filter.Active = q.boolean("active")
	}
	if !q.ok() {
		return
	}
	h.respondItems(c, scope, filter)
}

// listRunItems lista tudo o que a execução produziu, inclusive o que uma execução posterior substituiu.
func (h *Handler) listRunItems(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	q := &query{c: c}
	filter := q.itemFilter()
	if !q.ok() {
		return
	}
	if _, err := h.service.GetRun(c.Request.Context(), scope, id); fail(c, nil, err, "Execução de conciliação inexistente") {
		return
	}
	filter.RunID = &id
	h.respondItems(c, scope, filter)
}

// reviewQueue é a fila de revisão humana: resultados vigentes pendentes de decisão.
func (h *Handler) reviewQueue(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	filter := q.itemFilter()
	if !q.ok() {
		return
	}
	active := true
	filter.Active, filter.ReviewState = &active, ReviewPending
	h.respondItems(c, scope, filter)
}

func (h *Handler) getItem(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	item, err := h.service.GetItem(c.Request.Context(), scope, id)
	if fail(c, nil, err, "Resultado de conciliação inexistente") {
		return
	}
	c.JSON(http.StatusOK, item)
}

type decisionBody struct {
	CandidateID   string `json:"candidate_id"`
	Justification string `json:"justification"`
}

func (b decisionBody) candidate(c *gin.Context) (*uuid.UUID, bool) {
	raw := strings.TrimSpace(b.CandidateID)
	if raw == "" {
		return nil, true
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		httpx.Unprocessable(c, "A requisição tem campos inválidos", httpx.FieldError{Field: "candidate_id", Code: "invalid_uuid"})
		return nil, false
	}
	return &id, true
}

func (h *Handler) decide(c *gin.Context, apply func(scope db.Scope, id uuid.UUID, candidate *uuid.UUID, body decisionBody) (*ItemDetail, []httpx.FieldError, error)) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var body decisionBody
	if !decodeBody(c, &body) {
		return
	}
	candidate, ok := body.candidate(c)
	if !ok {
		return
	}
	item, fields, err := apply(scope, id, candidate, body)
	if fail(c, fields, err, "Resultado de conciliação inexistente") {
		return
	}
	c.JSON(http.StatusOK, item)
}

func (h *Handler) approve(c *gin.Context) {
	h.decide(c, func(scope db.Scope, id uuid.UUID, candidate *uuid.UUID, body decisionBody) (*ItemDetail, []httpx.FieldError, error) {
		return h.service.Approve(c.Request.Context(), scope, id, candidate, body.Justification, requestInfo(c))
	})
}

func (h *Handler) reject(c *gin.Context) {
	h.decide(c, func(scope db.Scope, id uuid.UUID, candidate *uuid.UUID, body decisionBody) (*ItemDetail, []httpx.FieldError, error) {
		return h.service.Reject(c.Request.Context(), scope, id, candidate, body.Justification, requestInfo(c))
	})
}

func (h *Handler) unmatch(c *gin.Context) {
	h.decide(c, func(scope db.Scope, id uuid.UUID, _ *uuid.UUID, body decisionBody) (*ItemDetail, []httpx.FieldError, error) {
		return h.service.Unmatch(c.Request.Context(), scope, id, body.Justification, requestInfo(c))
	})
}

func (h *Handler) manualMatch(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	var body struct {
		TransactionIDs []string `json:"transaction_ids"`
		MovementIDs    []string `json:"movement_ids"`
		Justification  string   `json:"justification"`
	}
	if !decodeBody(c, &body) {
		return
	}
	item, fields, err := h.service.ManualMatch(c.Request.Context(), scope, ManualMatchRequest{
		TransactionIDs: body.TransactionIDs, MovementIDs: body.MovementIDs, Justification: body.Justification,
	}, requestInfo(c))
	if fail(c, fields, err, "Registro inexistente") {
		return
	}
	c.JSON(http.StatusCreated, item)
}

func recordKind(c *gin.Context) (string, bool) {
	switch kind := c.Param("kind"); kind {
	case "transactions":
		return KindTransaction, true
	case "movements":
		return KindMovement, true
	}
	httpx.NotFound(c, "Tipo de registro inexistente: use transactions ou movements")
	return "", false
}

func (h *Handler) candidates(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	kind, ok := recordKind(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	out, err := h.service.Candidates(c.Request.Context(), scope, kind, id)
	if fail(c, nil, err, "Registro inexistente") {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) history(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	kind, ok := recordKind(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	out, err := h.service.History(c.Request.Context(), scope, kind, id)
	if fail(c, nil, err, "Registro inexistente") {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) summary(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	q := &query{c: c}
	filter := SummaryFilter{ClientID: q.uuid("client_id"), CompanyID: q.uuid("company_id"),
		FinancialAccountID: q.uuid("financial_account_id"), From: q.day("date_from", false), To: q.day("date_to", true)}
	if filter.From != nil && filter.To != nil && !filter.From.Before(*filter.To) {
		q.fields = append(q.fields, httpx.FieldError{Field: "date_to", Code: "before_date_from"})
	}
	if !q.ok() {
		return
	}
	out, err := h.service.Summary(c.Request.Context(), scope, filter)
	if fail(c, nil, err, "") {
		return
	}
	c.JSON(http.StatusOK, out)
}
