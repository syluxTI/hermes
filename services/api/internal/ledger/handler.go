package ledger

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

type Handler struct {
	repo *Repository
}

func NewHandler(repo *Repository) *Handler {
	return &Handler{repo: repo}
}

// Register registra as rotas do núcleo financeiro no grupo privado já autenticado.
//
// A rota de histórico de saldo vive sob /financial-accounts/:id; o pacote que registra as demais
// rotas de contas precisa usar o mesmo nome de parâmetro (":id").
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("transactions.read")
	write := identity.RequirePermission("transactions.write")

	transactions := r.Group("/transactions")
	transactions.GET("", read, h.listTransactions)
	transactions.GET("/summary", read, h.summarizeTransactions)
	transactions.POST("", write, h.createTransaction)
	transactions.GET("/:id", read, h.getTransaction)
	transactions.GET("/:id/source", read, h.transactionSource)
	transactions.GET("/:id/fees", read, h.transactionFees)
	transactions.GET("/:id/timeline", read, h.transactionTimeline)
	transactions.PATCH("/:id", write, h.updateTransaction)
	transactions.DELETE("/:id", write, h.deleteTransaction)

	movements := r.Group("/financial-movements")
	movements.GET("", read, h.listMovements)
	movements.GET("/summary", read, h.summarizeMovements)
	movements.GET("/:id", read, h.getMovement)
	movements.GET("/:id/source", read, h.movementSource)

	statements := r.Group("/bank-statements")
	statements.GET("", read, h.listStatements)
	statements.GET("/:id", read, h.getStatement)

	fees := r.Group("/payment-fees")
	fees.GET("", read, h.listPaymentFees)
	fees.GET("/summary", read, h.summarizePaymentFees)

	r.GET("/financial-accounts/:id/balance-history", identity.RequirePermission("accounts.read"), h.balanceHistory)
}

type listResponse struct {
	Data any        `json:"data"`
	Page httpx.Page `json:"page"`
	Meta any        `json:"meta"`
}

type filtersMeta struct {
	Filters map[string]any `json:"filters"`
	Sort    string         `json:"sort,omitempty"`
}

func toHTTPFields(fields []FieldError) []httpx.FieldError {
	out := make([]httpx.FieldError, 0, len(fields))
	for _, f := range fields {
		out = append(out, httpx.FieldError{Field: f.Field, Code: f.Code})
	}
	return out
}

func filterFields(errs []txfilter.FieldError) []FieldError {
	out := make([]FieldError, 0, len(errs))
	for _, e := range errs {
		out = append(out, FieldError{Field: e.Field, Code: e.Code})
	}
	return out
}

func invalidFilters(c *gin.Context, fields []FieldError) {
	httpx.Unprocessable(c, "Filtros inválidos: confira os parâmetros indicados", toHTTPFields(fields)...)
}

func (h *Handler) fail(c *gin.Context, err error, notFound string) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpx.Unprocessable(c, validation.Detail, toHTTPFields(validation.Fields)...)
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, notFound)
	case errors.Is(err, ErrInvalidCursor):
		httpx.Unprocessable(c, "Cursor de paginação inválido para esta consulta",
			httpx.FieldError{Field: "cursor", Code: "invalid_cursor"})
	case errors.Is(err, ErrIdempotencyConflict):
		httpx.Conflict(c, "A chave de idempotência já foi usada com outro conteúdo")
	case errors.Is(err, ErrImportedImmutable):
		httpx.Conflict(c, "Dado importado nunca é apagado: só lançamentos manuais podem ser excluídos")
	default:
		_ = c.Error(err)
		httpx.Internal(c)
	}
}

func pathID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return uuid.Nil, false
	}
	return id, true
}

func limitParam(c *gin.Context) (int, bool) {
	limit, ok := parseLimit(c.Query("limit"))
	if !ok {
		httpx.Unprocessable(c, "limit deve estar entre 1 e 200", httpx.FieldError{Field: "limit", Code: "out_of_range"})
	}
	return limit, ok
}

func readBody(c *gin.Context) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes+1))
	if err != nil {
		httpx.BadRequest(c, "Corpo da requisição ilegível ou grande demais")
		return nil, false
	}
	return body, true
}

const (
	transactionNotFound = "Transação inexistente"
	movementNotFound    = "Movimentação inexistente"
	statementNotFound   = "Extrato inexistente"
	accountNotFound     = "Conta financeira inexistente"
)

func (h *Handler) listTransactions(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	filter, errs := txfilter.FromQuery(c.Request.URL.Query())
	fields := filterFields(errs)
	sort := strings.TrimSpace(c.Query("sort"))
	if sort == "" {
		sort = DefaultTransactionSort
	}
	if !contains(TransactionSorts, sort) {
		fields = append(fields, FieldError{Field: "sort", Code: "invalid_value"})
	}
	if len(fields) > 0 {
		invalidFilters(c, fields)
		return
	}
	limit, ok := limitParam(c)
	if !ok {
		return
	}
	items, page, err := h.repo.ListTransactions(c.Request.Context(), scope, filter, sort, limit, c.Query("cursor"))
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	c.JSON(http.StatusOK, listResponse{
		Data: items,
		Page: httpx.Page{NextCursor: page.NextCursor, HasMore: page.HasMore},
		Meta: filtersMeta{Filters: filter.Canonical(), Sort: sort},
	})
}

func (h *Handler) summarizeTransactions(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	filter, errs := txfilter.FromQuery(c.Request.URL.Query())
	if len(errs) > 0 {
		invalidFilters(c, filterFields(errs))
		return
	}
	summary, err := h.repo.SummarizeTransactions(c.Request.Context(), scope, filter)
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	c.JSON(http.StatusOK, struct {
		TransactionSummary
		Meta filtersMeta `json:"meta"`
	}{summary, filtersMeta{Filters: filter.Canonical()}})
}

func (h *Handler) getTransaction(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	transaction, err := h.repo.GetTransaction(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	c.JSON(http.StatusOK, transaction)
}

func (h *Handler) transactionSource(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	source, err := h.repo.TransactionSource(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	c.JSON(http.StatusOK, source)
}

func (h *Handler) transactionFees(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	fees, err := h.repo.TransactionFees(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: fees})
}

func (h *Handler) transactionTimeline(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	events, err := h.repo.TransactionTimeline(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: events})
}

func (h *Handler) createTransaction(c *gin.Context) {
	principal, ok := identity.CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	key, err := ValidateIdempotencyKey(c.GetHeader("Idempotency-Key"))
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	body, ok := readBody(c)
	if !ok {
		return
	}
	input, err := ParseManualTransaction(body)
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	actor := Actor{UserID: principal.UserID, FullName: principal.FullName}
	transaction, created, err := h.repo.CreateManualTransaction(c.Request.Context(), identity.ScopeOf(principal),
		actor, key, input, httpx.RequestID(c))
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, transaction)
}

func (h *Handler) updateTransaction(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	body, ok := readBody(c)
	if !ok {
		return
	}
	patch, err := ParseTransactionPatch(body)
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	transaction, err := h.repo.UpdateTransaction(c.Request.Context(), scope, id, patch, httpx.RequestID(c))
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	c.JSON(http.StatusOK, transaction)
}

func (h *Handler) deleteTransaction(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	rawReason := c.Query("reason")
	if strings.TrimSpace(rawReason) == "" {
		body, ok := readBody(c)
		if !ok {
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			var payload struct {
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal(body, &payload); err != nil {
				httpx.Unprocessable(c, "O corpo deve ser um objeto JSON com o campo reason",
					httpx.FieldError{Field: "reason", Code: "required"})
				return
			}
			rawReason = payload.Reason
		}
	}
	reason, err := ValidateReason(rawReason)
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	if err := h.repo.DeleteTransaction(c.Request.Context(), scope, id, reason, httpx.RequestID(c)); err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) listMovements(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	filter, errs := MovementFilterFromQuery(c.Request.URL.Query())
	if len(errs) > 0 {
		invalidFilters(c, errs)
		return
	}
	limit, ok := limitParam(c)
	if !ok {
		return
	}
	items, page, err := h.repo.ListMovements(c.Request.Context(), scope, filter, limit, c.Query("cursor"))
	if err != nil {
		h.fail(c, err, movementNotFound)
		return
	}
	c.JSON(http.StatusOK, listResponse{
		Data: items,
		Page: httpx.Page{NextCursor: page.NextCursor, HasMore: page.HasMore},
		Meta: filtersMeta{Filters: filter.Canonical(), Sort: movementSort},
	})
}

func (h *Handler) summarizeMovements(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	filter, errs := MovementFilterFromQuery(c.Request.URL.Query())
	if len(errs) > 0 {
		invalidFilters(c, errs)
		return
	}
	summary, err := h.repo.SummarizeMovements(c.Request.Context(), scope, filter)
	if err != nil {
		h.fail(c, err, movementNotFound)
		return
	}
	c.JSON(http.StatusOK, struct {
		MovementSummary
		Meta filtersMeta `json:"meta"`
	}{summary, filtersMeta{Filters: filter.Canonical()}})
}

func (h *Handler) getMovement(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	movement, err := h.repo.GetMovement(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err, movementNotFound)
		return
	}
	c.JSON(http.StatusOK, movement)
}

func (h *Handler) movementSource(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	source, err := h.repo.MovementSource(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err, movementNotFound)
		return
	}
	c.JSON(http.StatusOK, source)
}

func (h *Handler) listStatements(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	filter, errs := StatementFilterFromQuery(c.Request.URL.Query())
	if len(errs) > 0 {
		invalidFilters(c, errs)
		return
	}
	limit, ok := limitParam(c)
	if !ok {
		return
	}
	items, page, err := h.repo.ListStatements(c.Request.Context(), scope, filter, limit, c.Query("cursor"))
	if err != nil {
		h.fail(c, err, statementNotFound)
		return
	}
	c.JSON(http.StatusOK, listResponse{
		Data: items,
		Page: httpx.Page{NextCursor: page.NextCursor, HasMore: page.HasMore},
		Meta: filtersMeta{Filters: filter.Canonical(), Sort: statementSort},
	})
}

func (h *Handler) getStatement(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	statement, err := h.repo.GetStatement(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err, statementNotFound)
		return
	}
	c.JSON(http.StatusOK, statement)
}

func (h *Handler) listPaymentFees(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	filter, errs := FeeFilterFromQuery(c.Request.URL.Query())
	if len(errs) > 0 {
		invalidFilters(c, errs)
		return
	}
	limit, ok := limitParam(c)
	if !ok {
		return
	}
	items, page, err := h.repo.ListPaymentFees(c.Request.Context(), scope, filter, limit, c.Query("cursor"))
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	c.JSON(http.StatusOK, listResponse{
		Data: items,
		Page: httpx.Page{NextCursor: page.NextCursor, HasMore: page.HasMore},
		Meta: filtersMeta{Filters: filter.Canonical(), Sort: feeSort},
	})
}

func (h *Handler) summarizePaymentFees(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	filter, errs := FeeFilterFromQuery(c.Request.URL.Query())
	if len(errs) > 0 {
		invalidFilters(c, errs)
		return
	}
	summary, err := h.repo.SummarizePaymentFees(c.Request.Context(), scope, filter)
	if err != nil {
		h.fail(c, err, transactionNotFound)
		return
	}
	c.JSON(http.StatusOK, struct {
		FeeSummary
		Meta filtersMeta `json:"meta"`
	}{summary, filtersMeta{Filters: filter.Canonical()}})
}

func (h *Handler) balanceHistory(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	params, errs := BalanceHistoryParamsFromQuery(c.Request.URL.Query())
	if len(errs) > 0 {
		invalidFilters(c, errs)
		return
	}
	history, err := h.repo.BalanceHistory(c.Request.Context(), scope, id, params)
	if err != nil {
		h.fail(c, err, accountNotFound)
		return
	}
	c.JSON(http.StatusOK, history)
}
