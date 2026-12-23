package contracts

import (
	"errors"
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

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// Register registra as rotas no grupo privado já autenticado.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("contracts.read")
	write := identity.RequirePermission("contracts.write")
	validate := identity.RequirePermission("contracts.validate")

	contracts := r.Group("/contracts")
	contracts.GET("", read, h.list)
	contracts.POST("", write, h.create)
	contracts.GET("/clause-at", read, h.clauseAtByCounterparty)
	contracts.GET("/:id", read, h.get)
	contracts.PATCH("/:id", write, h.update)
	contracts.POST("/:id/terminate", write, h.terminate)
	contracts.GET("/:id/amendments", read, h.listAmendments)
	contracts.POST("/:id/amendments", write, h.createAmendment)
	contracts.GET("/:id/clauses", read, h.listClauses)
	contracts.POST("/:id/clauses", write, h.createClause)
	contracts.GET("/:id/clause-at", read, h.clauseAtByContract)
	contracts.GET("/:id/dependents", read, h.listDependents)

	clauses := r.Group("/clauses")
	clauses.GET("/:id", read, h.getClause)
	clauses.GET("/:id/history", read, h.clauseHistory)
	clauses.POST("/:id/versions", write, h.newVersion)
	clauses.POST("/:id/validate", validate, h.validateClause)
}

func begin(c *gin.Context) (db.Scope, Actor, bool) {
	principal, ok := identity.CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return db.Scope{}, Actor{}, false
	}
	userID := principal.UserID
	return identity.ScopeOf(principal), Actor{
		UserID: &userID, RequestID: httpx.RequestID(c), IP: c.ClientIP(), UserAgent: c.Request.UserAgent(),
	}, true
}

func pathID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return uuid.Nil, false
	}
	return id, true
}

func bindJSON(c *gin.Context, target any) bool {
	if err := c.ShouldBindJSON(target); err != nil {
		httpx.BadRequest(c, "Corpo JSON inválido")
		return false
	}
	return true
}

func fail(c *gin.Context, err error) {
	var validation *ValidationError
	var state *ConflictError
	switch {
	case errors.As(err, &validation):
		httpx.Unprocessable(c, validation.Error(), validation.Fields...)
	case errors.As(err, &state):
		httpx.Conflict(c, state.Message)
	case errors.Is(err, ErrOverlap):
		httpx.Fail(c, http.StatusConflict, "clause_overlap", "Sobreposição de vigência",
			"Já existe cláusula em vigor para o mesmo contrato, tipo e critério (modalidade, bandeira, parcelas) "+
				"em parte deste período. Suceda ou corrija a cláusula existente em vez de criar outra.")
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, "Contrato inexistente")
	case errors.Is(err, ErrClauseNotFound):
		httpx.NotFound(c, "Cláusula inexistente")
	case errors.Is(err, ErrInvalidCursor):
		httpx.Unprocessable(c, "Cursor inválido", httpx.FieldError{Field: "cursor", Code: "invalid_cursor"})
	case errors.Is(err, ErrInvalidQuery):
		httpx.Unprocessable(c, err.Error())
	default:
		_ = c.Error(err)
		httpx.Internal(c)
	}
}

// queryFields acumula erros de parâmetros de consulta.
type queryFields struct {
	c      *gin.Context
	fields []httpx.FieldError
}

func (q *queryFields) bad(field, code string) {
	q.fields = append(q.fields, httpx.FieldError{Field: field, Code: code})
}

func (q *queryFields) text(field string) string { return strings.TrimSpace(q.c.Query(field)) }

func (q *queryFields) uuid(field string) *uuid.UUID {
	raw := q.text(field)
	if raw == "" {
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		q.bad(field, "invalid_uuid")
		return nil
	}
	return &id
}

func (q *queryFields) oneOf(field string, allowed []string) string {
	value := q.text(field)
	if value != "" && !oneOf(value, allowed) {
		q.bad(field, "invalid_value")
		return ""
	}
	return value
}

func (q *queryFields) date(field string) *time.Time {
	raw := q.text(field)
	if raw == "" {
		return nil
	}
	at, ok := parseDate(raw)
	if !ok {
		q.bad(field, "invalid_date")
		return nil
	}
	return &at
}

func (q *queryFields) boolean(field string) *bool {
	switch q.text(field) {
	case "":
		return nil
	case "true":
		value := true
		return &value
	case "false":
		value := false
		return &value
	}
	q.bad(field, "invalid_value")
	return nil
}

func (q *queryFields) positiveInt(field string) *int {
	raw := q.text(field)
	if raw == "" {
		return nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		q.bad(field, "invalid_value")
		return nil
	}
	return &n
}

// done responde 422 se houve parâmetro inválido e devolve false.
func (q *queryFields) done() bool {
	if len(q.fields) == 0 {
		return true
	}
	httpx.Unprocessable(q.c, "Parâmetros de consulta inválidos", q.fields...)
	return false
}

func (h *Handler) list(c *gin.Context) {
	scope, _, ok := begin(c)
	if !ok {
		return
	}
	q := &queryFields{c: c}
	filter := ContractFilter{
		ClientID: q.uuid("client_id"), CompanyID: q.uuid("company_id"),
		Status: q.oneOf("status", ContractStatuses), CounterpartyKind: q.oneOf("counterparty_kind", CounterpartyKinds),
		Query: q.text("q"), Cursor: q.text("cursor"),
	}
	if limit := q.positiveInt("limit"); limit != nil {
		filter.Limit = *limit
	}
	if !q.done() {
		return
	}
	contracts, next, err := h.service.List(c.Request.Context(), scope, filter)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: contracts, Page: &httpx.Page{NextCursor: next, HasMore: next != ""}})
}

func (h *Handler) get(c *gin.Context) {
	scope, _, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	contract, err := h.service.Get(c.Request.Context(), scope, id)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, contract)
}

func (h *Handler) create(c *gin.Context) {
	scope, actor, ok := begin(c)
	if !ok {
		return
	}
	var req struct {
		CompanyID          uuid.UUID  `json:"company_id"`
		Title              string     `json:"title"`
		CounterpartyName   string     `json:"counterparty_name"`
		CounterpartyTaxID  *string    `json:"counterparty_tax_id"`
		CounterpartyKind   string     `json:"counterparty_kind"`
		ContractType       *string    `json:"contract_type"`
		FinancialAccountID *uuid.UUID `json:"financial_account_id"`
		DocumentID         *uuid.UUID `json:"document_id"`
		SignedAt           *string    `json:"signed_at"`
		EffectiveFrom      string     `json:"effective_from"`
		EffectiveTo        *string    `json:"effective_to"`
		RenewalRule        *string    `json:"renewal_rule"`
		TerminationRule    *string    `json:"termination_rule"`
		Notes              *string    `json:"notes"`
	}
	if !bindJSON(c, &req) {
		return
	}
	contract, err := h.service.Create(c.Request.Context(), scope, ContractInput{
		CompanyID: req.CompanyID, Title: req.Title, CounterpartyName: req.CounterpartyName,
		CounterpartyTaxID: req.CounterpartyTaxID, CounterpartyKind: req.CounterpartyKind,
		ContractType: req.ContractType, FinancialAccountID: req.FinancialAccountID, DocumentID: req.DocumentID,
		SignedAt: req.SignedAt, EffectiveFrom: req.EffectiveFrom, EffectiveTo: req.EffectiveTo,
		RenewalRule: req.RenewalRule, TerminationRule: req.TerminationRule, Notes: req.Notes,
	}, actor)
	if errors.Is(err, ErrNotFound) {
		httpx.NotFound(c, "Empresa inexistente")
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, contract)
}

func (h *Handler) update(c *gin.Context) {
	scope, actor, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var patch ContractPatch
	if !bindJSON(c, &patch) {
		return
	}
	contract, err := h.service.Update(c.Request.Context(), scope, id, patch, actor)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, contract)
}

func (h *Handler) terminate(c *gin.Context) {
	scope, actor, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		TerminatedAt          string     `json:"terminated_at"`
		Reason                string     `json:"reason"`
		TerminationDocumentID *uuid.UUID `json:"termination_document_id"`
	}
	if !bindJSON(c, &req) {
		return
	}
	contract, err := h.service.Terminate(c.Request.Context(), scope, id, TerminateInput{
		TerminatedAt: req.TerminatedAt, Reason: req.Reason, TerminationDocumentID: req.TerminationDocumentID,
	}, actor)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, contract)
}

func (h *Handler) listAmendments(c *gin.Context) {
	scope, _, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	amendments, err := h.service.ListAmendments(c.Request.Context(), scope, id)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: amendments})
}

func (h *Handler) createAmendment(c *gin.Context) {
	scope, actor, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		Title         string     `json:"title"`
		Summary       *string    `json:"summary"`
		DocumentID    *uuid.UUID `json:"document_id"`
		SignedAt      *string    `json:"signed_at"`
		EffectiveFrom string     `json:"effective_from"`
	}
	if !bindJSON(c, &req) {
		return
	}
	amendment, err := h.service.CreateAmendment(c.Request.Context(), scope, id, AmendmentInput{
		Title: req.Title, Summary: req.Summary, DocumentID: req.DocumentID,
		SignedAt: req.SignedAt, EffectiveFrom: req.EffectiveFrom,
	}, actor)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, amendment)
}

func (h *Handler) listClauses(c *gin.Context) {
	scope, _, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	q := &queryFields{c: c}
	filter := ClauseFilter{On: q.date("on")}
	if include := q.boolean("include_history"); include != nil {
		filter.IncludeHistory = *include
	}
	if !q.done() {
		return
	}
	clauses, err := h.service.ListClauses(c.Request.Context(), scope, id, filter)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: clauses})
}

func (h *Handler) createClause(c *gin.Context) {
	scope, actor, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var input ClauseInput
	if !bindJSON(c, &input) {
		return
	}
	clause, err := h.service.CreateClause(c.Request.Context(), scope, id, input, actor)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, clause)
}

func (h *Handler) getClause(c *gin.Context) {
	scope, _, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	clause, err := h.service.GetClause(c.Request.Context(), scope, id)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, clause)
}

func (h *Handler) clauseHistory(c *gin.Context) {
	scope, _, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	versions, err := h.service.ClauseHistory(c.Request.Context(), scope, id)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: versions})
}

func (h *Handler) newVersion(c *gin.Context) {
	scope, actor, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		Mode         string `json:"mode"`
		ChangeReason string `json:"change_reason"`
		ClauseInput
	}
	if !bindJSON(c, &req) {
		return
	}
	clause, err := h.service.NewVersion(c.Request.Context(), scope, id, VersionInput{
		Mode: strings.TrimSpace(req.Mode), ChangeReason: req.ChangeReason, Fields: req.ClauseInput,
	}, actor)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, clause)
}

func (h *Handler) validateClause(c *gin.Context) {
	scope, actor, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if !bindJSON(c, &req) {
		return
	}
	clause, err := h.service.ValidateClause(c.Request.Context(), scope, id, strings.TrimSpace(req.Decision), req.Note, actor)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, clause)
}

// clauseQuery lê os parâmetros comuns das duas consultas de cláusula vigente.
func clauseQuery(q *queryFields) ClauseQuery {
	query := ClauseQuery{
		ClauseType: q.oneOf("type", ClauseTypes),
		Criteria:   Criteria{Modality: q.text("modality"), Brand: q.text("brand"), Installments: q.positiveInt("installments")},
	}
	if query.ClauseType == "" && q.text("type") == "" {
		q.bad("type", "required")
	}
	if date := q.date("date"); date != nil {
		query.Date = *date
	} else if q.text("date") == "" {
		q.bad("date", "required")
	}
	if only := q.boolean("only_validated"); only != nil {
		query.OnlyValidated = *only
	}
	return query
}

func (h *Handler) clauseAtByContract(c *gin.Context) {
	scope, _, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	q := &queryFields{c: c}
	query := clauseQuery(q)
	if !q.done() {
		return
	}
	// 404 para contrato inexistente ou fora do escopo, antes de qualquer resolução.
	if _, err := h.service.Get(c.Request.Context(), scope, id); err != nil {
		fail(c, err)
		return
	}
	query.Counterparty = CounterpartyRef{ContractID: &id}
	res, err := h.service.ClauseAt(c.Request.Context(), scope, query)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *Handler) clauseAtByCounterparty(c *gin.Context) {
	scope, _, ok := begin(c)
	if !ok {
		return
	}
	q := &queryFields{c: c}
	query := clauseQuery(q)
	company := q.uuid("company_id")
	if company == nil && q.text("company_id") == "" {
		q.bad("company_id", "required")
	}
	query.Counterparty = CounterpartyRef{
		TaxID: q.text("counterparty_tax_id"), Name: q.text("counterparty_name"),
		FinancialAccountID: q.uuid("financial_account_id"),
	}
	if digitsOnly(query.Counterparty.TaxID) == "" && CounterpartyKey(query.Counterparty.Name) == "" &&
		query.Counterparty.FinancialAccountID == nil && q.text("financial_account_id") == "" {
		q.bad("counterparty_tax_id", "required")
	}
	if !q.done() {
		return
	}
	query.CompanyID = *company
	res, err := h.service.ClauseAt(c.Request.Context(), scope, query)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *Handler) listDependents(c *gin.Context) {
	scope, _, ok := begin(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	q := &queryFields{c: c}
	stale := q.boolean("stale")
	if !q.done() {
		return
	}
	usages, err := h.service.ListDependents(c.Request.Context(), scope, id, stale)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: usages})
}
