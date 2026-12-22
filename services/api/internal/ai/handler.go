package ai

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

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

// Register registra as rotas da camada de IA no grupo privado já autenticado.
//
// Sem provedor configurado, só GET /ai/status responde 200 (com available=false e o motivo); todas
// as demais respondem 503 ai_unavailable. Nenhuma rota chama o provedor: a chamada é sempre uma
// tarefa da fila. Nenhuma rota executa ação financeira: aceitar uma proposta registra a decisão e,
// em duas finalidades, põe o resultado na fila de revisão humana de outro módulo.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("ai.read")
	use := identity.RequirePermission("ai.use")
	review := identity.RequirePermission("ai.review")
	consent := identity.RequirePermission("ai.consent")

	g := r.Group("/ai")
	g.GET("/status", read, h.status)
	g.GET("/consents", read, h.listConsents)
	g.POST("/consents", consent, h.grantConsent)
	g.POST("/consents/:id/revoke", consent, h.revokeConsent)
	g.POST("/analyses", use, h.requestAnalysis)
	g.GET("/analyses", read, h.listRuns)
	g.GET("/analyses/:id", read, h.getRun)
	g.GET("/proposals", read, h.listProposals)
	g.GET("/proposals/:id", read, h.getProposal)
	g.POST("/proposals/:id/accept", review, h.accept)
	g.POST("/proposals/:id/reject", review, h.reject)
	g.GET("/usage", read, h.usage)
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

// queryUUID lê um filtro UUID opcional; ok=false significa que a resposta de erro já foi escrita.
func queryUUID(c *gin.Context, name string) (*uuid.UUID, bool) {
	value := strings.TrimSpace(c.Query(name))
	if value == "" {
		return nil, true
	}
	id, err := uuid.Parse(value)
	if err != nil {
		httpx.Unprocessable(c, "Filtro inválido", httpx.FieldError{Field: name, Code: "invalid_uuid"})
		return nil, false
	}
	return &id, true
}

func queryLimit(c *gin.Context) int {
	limit, _ := strconv.Atoi(c.Query("limit"))
	return limit
}

func fail(c *gin.Context, err error) bool {
	var conflictErr *ConflictError
	var forbidden *ForbiddenError
	var validation *validationError
	switch {
	case err == nil:
		return false
	case errors.Is(err, ErrUnavailable):
		httpx.Fail(c, http.StatusServiceUnavailable, "ai_unavailable", "Serviço indisponível", unavailableDetail)
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, "Registro de IA não encontrado")
	case errors.Is(err, errInvalidCursor):
		httpx.Unprocessable(c, "Cursor inválido", httpx.FieldError{Field: "cursor", Code: "invalid_cursor"})
	case errors.As(err, &validation):
		httpx.Unprocessable(c, "A requisição tem campos inválidos", validation.fields...)
	case errors.As(err, &forbidden):
		httpx.Forbidden(c, forbidden.Detail)
	case errors.As(err, &conflictErr):
		httpx.Fail(c, http.StatusConflict, conflictErr.Code, "Conflito de estado", conflictErr.Detail)
	default:
		_ = c.Error(err)
		httpx.Internal(c)
	}
	return true
}

func (h *Handler) status(c *gin.Context) {
	c.JSON(http.StatusOK, h.service.Status())
}

func (h *Handler) listConsents(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	clientID, ok := queryUUID(c, "client_id")
	if !ok {
		return
	}
	out, err := h.service.ListConsents(c.Request.Context(), scope, clientID)
	if fail(c, err) {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: out, Page: &httpx.Page{}})
}

func (h *Handler) grantConsent(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	var req GrantConsentRequest
	if !decodeBody(c, &req) {
		return
	}
	out, err := h.service.GrantConsent(c.Request.Context(), scope, req, requestInfo(c))
	if fail(c, err) {
		return
	}
	c.JSON(http.StatusCreated, out)
}

func (h *Handler) revokeConsent(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if !decodeBody(c, &req) {
		return
	}
	out, err := h.service.RevokeConsent(c.Request.Context(), scope, id, req.Reason, requestInfo(c))
	if fail(c, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) requestAnalysis(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	var req AnalysisRequest
	if !decodeBody(c, &req) {
		return
	}
	out, err := h.service.RequestAnalysis(c.Request.Context(), scope, req, requestInfo(c))
	if fail(c, err) {
		return
	}
	c.JSON(http.StatusAccepted, out)
}

func (h *Handler) listRuns(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	clientID, ok := queryUUID(c, "client_id")
	if !ok {
		return
	}
	out, page, err := h.service.ListRuns(c.Request.Context(), scope, RunFilter{ClientID: clientID,
		Status: c.Query("status"), Purpose: c.Query("purpose"), Limit: queryLimit(c), Cursor: c.Query("cursor")})
	if fail(c, err) {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: out, Page: page})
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
	out, err := h.service.GetRun(c.Request.Context(), scope, id)
	if fail(c, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) listProposals(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	clientID, ok := queryUUID(c, "client_id")
	if !ok {
		return
	}
	entityID, ok := queryUUID(c, "entity_id")
	if !ok {
		return
	}
	out, page, err := h.service.ListProposals(c.Request.Context(), scope, ProposalFilter{ClientID: clientID,
		Status: c.Query("status"), Purpose: c.Query("purpose"), EntityType: c.Query("entity_type"), EntityID: entityID,
		Limit: queryLimit(c), Cursor: c.Query("cursor")})
	if fail(c, err) {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: out, Page: page})
}

func (h *Handler) getProposal(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	out, err := h.service.GetProposal(c.Request.Context(), scope, id)
	if fail(c, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) accept(c *gin.Context) { h.decide(c, true) }

func (h *Handler) reject(c *gin.Context) { h.decide(c, false) }

func (h *Handler) decide(c *gin.Context, accept bool) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		Justification string `json:"justification"`
	}
	if !decodeBody(c, &req) {
		return
	}
	principal, ok := identity.CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	out, err := h.service.Decide(c.Request.Context(), scope, id, accept, req.Justification, requestInfo(c), principal.Can)
	if fail(c, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) usage(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	clientID, ok := queryUUID(c, "client_id")
	if !ok {
		return
	}
	out, err := h.service.Usage(c.Request.Context(), scope, clientID, c.Query("month"))
	if fail(c, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}
