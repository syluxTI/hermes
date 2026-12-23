package integrations

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

// Handler expõe a central de integrações.
type Handler struct {
	service *Service
	logger  *slog.Logger
}

func NewHandler(service *Service, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{service: service, logger: logger}
}

// Register monta as rotas autenticadas.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("integrations.read")
	connect := identity.RequirePermission("integrations.connect")
	sync := identity.RequirePermission("integrations.sync")
	writeOps := identity.RequirePermission("integrations.write_ops")

	group := r.Group("/integrations")
	group.GET("/catalog", read, h.catalog)
	group.POST("/oauth/complete", connect, h.completeOAuth)
	group.GET("", read, h.list)
	group.POST("", connect, h.create)
	group.GET("/:id", read, h.get)
	group.PATCH("/:id", connect, h.update)
	group.DELETE("/:id", connect, h.remove)
	group.GET("/:id/capabilities", read, h.capabilities)
	group.PUT("/:id/credentials/:kind", connect, h.setCredential)
	group.DELETE("/:id/credentials/:kind", connect, h.revokeCredential)
	group.POST("/:id/authorize", connect, h.authorize)
	group.POST("/:id/test-connection", connect, h.test)
	group.PUT("/:id/account", connect, h.setAccount)
	group.POST("/:id/disconnect", connect, h.disconnect)
	group.POST("/:id/suspend", connect, h.suspend)
	group.POST("/:id/resume", connect, h.resume)
	group.POST("/:id/sync", sync, h.sync)
	group.GET("/:id/syncs", read, h.listSyncs)
	group.GET("/:id/syncs/:sync_id", read, h.getSync)
	group.GET("/:id/records", read, h.listRecords)
	group.GET("/:id/webhook-events", read, h.listEvents)
	group.GET("/:id/webhook-events/:event_id", read, h.getEvent)
	group.POST("/:id/operations", writeOps, h.writeOperation)
}

// RegisterPublic monta a rota pública de webhooks. Ela fica fora do grupo autenticado: quem autentica
// a entrega é a assinatura do provedor, conferida contra o segredo da conexão.
func (h *Handler) RegisterPublic(r gin.IRouter) {
	r.POST("/webhooks/integrations/:connection_id", h.receiveWebhook)
}

func (h *Handler) fail(c *gin.Context, err error) {
	var validation *ValidationError
	var state *StateError
	var unavailable *UnavailableError
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, "Integração não encontrada")
	case errors.Is(err, ErrInvalidCursor):
		httpx.BadRequest(c, "Cursor de paginação inválido")
	case errors.As(err, &validation):
		httpx.Unprocessable(c, validation.Detail, validation.Fields...)
	case errors.As(err, &unavailable):
		httpx.Fail(c, http.StatusUnprocessableEntity, "capability_unavailable", "Capacidade indisponível", unavailable.Detail)
	case errors.As(err, &state):
		httpx.Conflict(c, state.Detail)
	default:
		// O erro interno é registrado sem a mensagem original chegar ao cliente.
		h.logger.Error("falha na central de integrações", slog.String("rota", c.FullPath()),
			slog.String("request_id", httpx.RequestID(c)), slog.String("erro", err.Error()))
		httpx.Internal(c)
	}
}

func (h *Handler) scope(c *gin.Context) (db.Scope, bool) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Sessão ausente")
	}
	return scope, ok
}

func pathID(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		// Identificador malformado não corresponde a nada: mesma resposta do inexistente.
		httpx.NotFound(c, "Integração não encontrada")
		return uuid.Nil, false
	}
	return id, true
}

func bindJSON(c *gin.Context, target any) bool {
	if c.Request.Body == nil || c.Request.ContentLength == 0 {
		return true
	}
	if err := c.ShouldBindJSON(target); err != nil {
		httpx.BadRequest(c, "Corpo da requisição não é um JSON válido")
		return false
	}
	return true
}

func queryUUID(c *gin.Context, name string) (*uuid.UUID, bool) {
	value := strings.TrimSpace(c.Query(name))
	if value == "" {
		return nil, true
	}
	id, err := uuid.Parse(value)
	if err != nil {
		httpx.Unprocessable(c, name+" inválido", httpx.FieldError{Field: name, Code: "invalid_value"})
		return nil, false
	}
	return &id, true
}

func queryLimit(c *gin.Context) int {
	limit, _ := strconv.Atoi(c.Query("limit"))
	return limit
}

func page(next string) *httpx.Page {
	return &httpx.Page{NextCursor: next, HasMore: next != ""}
}

func (h *Handler) catalog(c *gin.Context) {
	c.JSON(http.StatusOK, httpx.Collection{Data: h.service.Catalog()})
}

func (h *Handler) list(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	clientID, ok := queryUUID(c, "client_id")
	if !ok {
		return
	}
	companyID, ok := queryUUID(c, "company_id")
	if !ok {
		return
	}
	status := strings.TrimSpace(c.Query("status"))
	if status != "" && !oneOf(status, Statuses...) {
		httpx.Unprocessable(c, "status inválido", httpx.FieldError{Field: "status", Code: "invalid_value"})
		return
	}
	items, next, err := h.service.List(c.Request.Context(), scope, ListFilter{
		ClientID: clientID, CompanyID: companyID, Provider: strings.TrimSpace(c.Query("provider_key")), Status: status,
		Limit: queryLimit(c), Cursor: c.Query("cursor"),
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items, Page: page(next)})
}

func (h *Handler) create(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	var body struct {
		CompanyID           string            `json:"company_id"`
		ProviderKey         string            `json:"provider_key"`
		DisplayName         string            `json:"display_name"`
		Settings            map[string]string `json:"settings"`
		SyncIntervalSeconds *int              `json:"sync_interval_seconds"`
	}
	if !bindJSON(c, &body) {
		return
	}
	companyID, err := uuid.Parse(body.CompanyID)
	if err != nil {
		httpx.Unprocessable(c, "company_id é obrigatório", httpx.FieldError{Field: "company_id", Code: "required"})
		return
	}
	out, err := h.service.Create(c.Request.Context(), scope, ops.RequestEntry(c), CreateInput{
		CompanyID: companyID, ProviderKey: body.ProviderKey, DisplayName: body.DisplayName, Settings: body.Settings,
		SyncIntervalSeconds: body.SyncIntervalSeconds,
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, out)
}

func (h *Handler) get(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Get(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) capabilities(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Get(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"capabilities": out.Capabilities, "resources": out.Resources})
}

func (h *Handler) update(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var body struct {
		DisplayName         *string           `json:"display_name"`
		Settings            map[string]string `json:"settings"`
		SyncIntervalSeconds *int              `json:"sync_interval_seconds"`
		ClearSyncInterval   bool              `json:"clear_sync_interval"`
	}
	if !bindJSON(c, &body) {
		return
	}
	out, err := h.service.Update(c.Request.Context(), scope, ops.RequestEntry(c), id, UpdateInput{
		DisplayName: body.DisplayName, Settings: body.Settings, SyncIntervalSeconds: body.SyncIntervalSeconds,
		ClearInterval: body.ClearSyncInterval,
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) remove(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	if err := h.service.Delete(c.Request.Context(), scope, ops.RequestEntry(c), id); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) setCredential(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var body struct {
		Values map[string]string `json:"values"`
	}
	if !bindJSON(c, &body) {
		return
	}
	out, err := h.service.SetCredential(c.Request.Context(), scope, ops.RequestEntry(c), id, c.Param("kind"), body.Values)
	if err != nil {
		h.fail(c, err)
		return
	}
	// A resposta é a conexão com os metadados da credencial; o valor recebido não é devolvido.
	c.JSON(http.StatusOK, out)
}

type reasonBody struct {
	Reason string `json:"reason"`
}

func (h *Handler) revokeCredential(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var body reasonBody
	if !bindJSON(c, &body) {
		return
	}
	out, err := h.service.RevokeCredential(c.Request.Context(), scope, ops.RequestEntry(c), id, c.Param("kind"), body.Reason)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) authorize(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var body struct {
		RedirectURI string `json:"redirect_uri"`
	}
	if !bindJSON(c, &body) {
		return
	}
	out, err := h.service.Authorize(c.Request.Context(), scope, ops.RequestEntry(c), id, body.RedirectURI)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) completeOAuth(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	var body struct {
		State string `json:"state"`
		Code  string `json:"code"`
	}
	if !bindJSON(c, &body) {
		return
	}
	out, err := h.service.CompleteOAuth(c.Request.Context(), scope, ops.RequestEntry(c), body.State, body.Code)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) test(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	// O teste que falha também é uma resposta 200: o resultado real está em "ok" e "message".
	out, err := h.service.Test(c.Request.Context(), scope, ops.RequestEntry(c), id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) setAccount(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var body struct {
		FinancialAccountID *string `json:"financial_account_id"`
	}
	if !bindJSON(c, &body) {
		return
	}
	var accountID *uuid.UUID
	if body.FinancialAccountID != nil && strings.TrimSpace(*body.FinancialAccountID) != "" {
		parsed, err := uuid.Parse(*body.FinancialAccountID)
		if err != nil {
			httpx.Unprocessable(c, "financial_account_id inválido",
				httpx.FieldError{Field: "financial_account_id", Code: "invalid_value"})
			return
		}
		accountID = &parsed
	}
	out, err := h.service.SetAccount(c.Request.Context(), scope, ops.RequestEntry(c), id, accountID)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) lifecycle(c *gin.Context, action func(scope db.Scope, id uuid.UUID, reason string) (*Connection, error)) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var body reasonBody
	if !bindJSON(c, &body) {
		return
	}
	out, err := action(scope, id, body.Reason)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) disconnect(c *gin.Context) {
	h.lifecycle(c, func(scope db.Scope, id uuid.UUID, reason string) (*Connection, error) {
		return h.service.Disconnect(c.Request.Context(), scope, ops.RequestEntry(c), id, reason)
	})
}

func (h *Handler) suspend(c *gin.Context) {
	h.lifecycle(c, func(scope db.Scope, id uuid.UUID, reason string) (*Connection, error) {
		return h.service.Suspend(c.Request.Context(), scope, ops.RequestEntry(c), id, reason)
	})
}

func (h *Handler) resume(c *gin.Context) {
	h.lifecycle(c, func(scope db.Scope, id uuid.UUID, _ string) (*Connection, error) {
		return h.service.Resume(c.Request.Context(), scope, ops.RequestEntry(c), id)
	})
}

func (h *Handler) sync(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var body struct {
		Mode string `json:"mode"`
		From string `json:"from"`
	}
	if !bindJSON(c, &body) {
		return
	}
	in := SyncInput{Mode: body.Mode}
	if value := strings.TrimSpace(body.From); value != "" {
		from, err := time.ParseInLocation(time.DateOnly, value, txfilter.Location())
		if err != nil {
			httpx.Unprocessable(c, "from deve ser uma data AAAA-MM-DD", httpx.FieldError{Field: "from", Code: "invalid_value"})
			return
		}
		in.From = &from
	}
	out, err := h.service.StartSync(c.Request.Context(), scope, ops.RequestEntry(c), id, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, out)
}

func (h *Handler) listSyncs(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	items, next, err := h.service.ListSyncs(c.Request.Context(), scope, id, queryLimit(c), c.Query("cursor"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items, Page: page(next)})
}

func (h *Handler) getSync(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	syncID, ok := pathID(c, "sync_id")
	if !ok {
		return
	}
	out, err := h.service.GetSync(c.Request.Context(), scope, id, syncID)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) listRecords(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	syncID, ok := queryUUID(c, "integration_sync_id")
	if !ok {
		return
	}
	eventID, ok := queryUUID(c, "webhook_event_id")
	if !ok {
		return
	}
	status := strings.TrimSpace(c.Query("status"))
	if status != "" && !oneOf(status, RecordFetched, RecordPromoted, RecordDuplicate, RecordUpdated, RecordConflict, RecordRejected) {
		httpx.Unprocessable(c, "status inválido", httpx.FieldError{Field: "status", Code: "invalid_value"})
		return
	}
	items, next, err := h.service.ListRecords(c.Request.Context(), scope, id, RecordFilter{
		SyncID: syncID, EventID: eventID, Status: status, Limit: queryLimit(c), Cursor: c.Query("cursor"),
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items, Page: page(next)})
}

func (h *Handler) listEvents(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	status := strings.TrimSpace(c.Query("status"))
	if status != "" && !oneOf(status, EventReceived, EventProcessed, EventIgnored, EventFailed, EventRejected) {
		httpx.Unprocessable(c, "status inválido", httpx.FieldError{Field: "status", Code: "invalid_value"})
		return
	}
	items, next, err := h.service.ListWebhookEvents(c.Request.Context(), scope, id, status, queryLimit(c), c.Query("cursor"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items, Page: page(next)})
}

func (h *Handler) getEvent(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	eventID, ok := pathID(c, "event_id")
	if !ok {
		return
	}
	out, err := h.service.GetWebhookEvent(c.Request.Context(), scope, id, eventID)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// writeOperation existe para responder com honestidade: nenhuma escrita no provedor está implementada.
func (h *Handler) writeOperation(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Get(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	reason := "Operações de escrita no provedor não estão implementadas."
	for _, capability := range out.Capabilities {
		if capability.Key == provider.CapWriteOperations && capability.Reason != "" {
			reason = capability.Reason
		}
	}
	h.fail(c, &UnavailableError{Detail: reason})
}

func (h *Handler) receiveWebhook(c *gin.Context) {
	id, err := uuid.Parse(c.Param("connection_id"))
	if err != nil {
		httpx.NotFound(c, "Destino de webhook inexistente")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, MaxWebhookBody))
	if err != nil {
		httpx.Fail(c, http.StatusRequestEntityTooLarge, "payload_too_large", "Corpo grande demais",
			"O corpo do webhook excede o limite aceito")
		return
	}
	result, err := h.service.ReceiveWebhook(c.Request.Context(), id, c.Request, body, c.ClientIP())
	if err != nil {
		// 5xx faz o provedor reenviar; nada do erro interno vai na resposta.
		h.logger.Error("recebimento de webhook falhou", slog.String("integracao", id.String()),
			slog.String("request_id", httpx.RequestID(c)), slog.String("erro", err.Error()))
		httpx.Internal(c)
		return
	}
	switch result {
	case WebhookAccepted, WebhookDuplicate:
		c.JSON(http.StatusOK, gin.H{"received": true, "result": result})
	case WebhookRejected:
		httpx.Unauthorized(c, "Assinatura do webhook ausente ou inválida")
	case WebhookThrottled:
		httpx.TooManyRequests(c, "Muitas entregas para esta conexão; tente novamente em instantes")
	case WebhookUnreadable:
		httpx.BadRequest(c, "Evento em formato não reconhecido")
	default:
		httpx.NotFound(c, "Destino de webhook inexistente")
	}
}
