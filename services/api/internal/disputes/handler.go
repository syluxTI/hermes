package disputes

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

const maxRequestBody = 128 << 10

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// Register registra as rotas de contestação no grupo privado já autenticado.
//
// Não há rota que envie nada: POST /disputes/:id/submit registra um envio feito por uma pessoa.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("disputes.read")
	prepare := identity.RequirePermission("disputes.prepare")
	authorize := identity.RequirePermission("disputes.authorize")

	g := r.Group("/disputes")
	g.POST("", prepare, h.create)
	g.GET("", read, h.list)
	g.GET("/:id", read, h.get)
	g.PATCH("/:id", prepare, h.update)
	g.POST("/:id/review", prepare, h.sendToReview)
	g.POST("/:id/request-authorization", prepare, h.requestAuthorization)
	g.POST("/:id/authorize", authorize, h.authorize)
	g.POST("/:id/refuse-authorization", authorize, h.refuseAuthorization)
	g.POST("/:id/submit", prepare, h.submit)
	g.POST("/:id/events", prepare, h.addEvent)
	g.POST("/:id/recovery", prepare, h.recordRecovery)
	g.POST("/:id/recoveries/:recovery_id/reverse", authorize, h.reverseRecovery)
	g.POST("/:id/close", prepare, h.close)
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

func fail(c *gin.Context, fields []httpx.FieldError, err error) bool {
	var conflictErr *ConflictError
	var ruleErr *RuleError
	var forbidden *ForbiddenError
	switch {
	case len(fields) > 0:
		httpx.Unprocessable(c, "A requisição tem campos inválidos", fields...)
	case err == nil:
		return false
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, "Contestação não encontrada")
	case errors.Is(err, errInvalidCursor):
		httpx.Unprocessable(c, "Cursor inválido", httpx.FieldError{Field: "cursor", Code: "invalid_cursor"})
	case errors.As(err, &forbidden):
		httpx.Fail(c, http.StatusForbidden, forbidden.Code, "Sem permissão", forbidden.Detail)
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

func (h *Handler) create(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	var req CreateRequest
	if !decodeBody(c, &req, false) {
		return
	}
	out, fields, err := h.service.Create(c.Request.Context(), scope, req, requestInfo(c))
	if fail(c, fields, err) {
		return
	}
	c.JSON(http.StatusCreated, out)
}

func (h *Handler) list(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	var fields []httpx.FieldError
	parse := func(name string) *uuid.UUID {
		raw := strings.TrimSpace(c.Query(name))
		if raw == "" {
			return nil
		}
		id, err := uuid.Parse(raw)
		if err != nil {
			fields = append(fields, httpx.FieldError{Field: name, Code: "invalid_uuid"})
			return nil
		}
		return &id
	}
	f := Filter{ClientID: parse("client_id"), AuditID: parse("audit_id"), CompanyID: parse("company_id"),
		Currency: strings.ToUpper(strings.TrimSpace(c.Query("currency"))), Cursor: strings.TrimSpace(c.Query("cursor"))}
	if f.Currency != "" && len(f.Currency) != 3 {
		fields = append(fields, httpx.FieldError{Field: "currency", Code: "invalid_value"})
	}
	day := func(name string) *string {
		raw := strings.TrimSpace(c.Query(name))
		if raw == "" {
			return nil
		}
		if _, err := time.Parse(time.DateOnly, raw); err != nil {
			fields = append(fields, httpx.FieldError{Field: name, Code: "invalid_date"})
			return nil
		}
		return &raw
	}
	f.SentFrom, f.SentTo = day("sent_from"), day("sent_to")
	f.RecoveredFrom, f.RecoveredTo = day("recovered_from"), day("recovered_to")
	switch strings.TrimSpace(c.Query("has_recovery")) {
	case "":
	case "true":
		yes := true
		f.HasRecovery = &yes
	case "false":
		no := false
		f.HasRecovery = &no
	default:
		fields = append(fields, httpx.FieldError{Field: "has_recovery", Code: "invalid_value"})
	}
	for _, raw := range c.QueryArray("status") {
		for _, part := range strings.Split(raw, ",") {
			value := strings.TrimSpace(part)
			if value == "" {
				continue
			}
			if !oneOf(value, Statuses) {
				fields = append(fields, httpx.FieldError{Field: "status", Code: "invalid_value"})
				continue
			}
			f.Statuses = append(f.Statuses, value)
		}
	}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			fields = append(fields, httpx.FieldError{Field: "limit", Code: "invalid_value"})
		}
		f.Limit = n
	}
	if len(fields) > 0 {
		httpx.Unprocessable(c, "Parâmetros de consulta inválidos", fields...)
		return
	}
	list, page, err := h.service.List(c.Request.Context(), scope, f)
	if fail(c, nil, err) {
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: list, Page: page})
}

func (h *Handler) get(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Get(c.Request.Context(), scope, id)
	if fail(c, nil, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) update(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req UpdateRequest
	if !decodeBody(c, &req, false) {
		return
	}
	out, fields, err := h.service.Update(c.Request.Context(), scope, id, req, requestInfo(c))
	if fail(c, fields, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}

// noted atende as ações que recebem só uma nota ou um motivo.
func (h *Handler) noted(c *gin.Context, do func(scope db.Scope, id uuid.UUID, req NoteRequest) (*Detail, error)) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req NoteRequest
	if !decodeBody(c, &req, true) {
		return
	}
	out, err := do(scope, id, req)
	if fail(c, nil, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) sendToReview(c *gin.Context) {
	h.noted(c, func(scope db.Scope, id uuid.UUID, req NoteRequest) (*Detail, error) {
		return h.service.SendToReview(c.Request.Context(), scope, id, req.Note, requestInfo(c))
	})
}

func (h *Handler) requestAuthorization(c *gin.Context) {
	h.noted(c, func(scope db.Scope, id uuid.UUID, req NoteRequest) (*Detail, error) {
		return h.service.RequestAuthorization(c.Request.Context(), scope, id, req.Note, requestInfo(c))
	})
}

func (h *Handler) authorize(c *gin.Context) {
	h.noted(c, func(scope db.Scope, id uuid.UUID, req NoteRequest) (*Detail, error) {
		mfa := false
		if principal, ok := identity.CurrentPrincipal(c); ok {
			mfa = principal.MFAEnabled
		}
		return h.service.Authorize(c.Request.Context(), scope, id, req.Note, mfa, requestInfo(c))
	})
}

func (h *Handler) refuseAuthorization(c *gin.Context) {
	h.noted(c, func(scope db.Scope, id uuid.UUID, req NoteRequest) (*Detail, error) {
		return h.service.RefuseAuthorization(c.Request.Context(), scope, id, req.Reason, requestInfo(c))
	})
}

func (h *Handler) submit(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req SubmitRequest
	if !decodeBody(c, &req, false) {
		return
	}
	out, fields, err := h.service.Submit(c.Request.Context(), scope, id, req, requestInfo(c))
	if fail(c, fields, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) addEvent(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req EventRequest
	if !decodeBody(c, &req, false) {
		return
	}
	out, fields, err := h.service.AddEvent(c.Request.Context(), scope, id, req, requestInfo(c))
	if fail(c, fields, err) {
		return
	}
	c.JSON(http.StatusCreated, out)
}

func (h *Handler) recordRecovery(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req RecoveryRequest
	if !decodeBody(c, &req, false) {
		return
	}
	out, fields, err := h.service.RecordRecovery(c.Request.Context(), scope, id, req, c.GetHeader("Idempotency-Key"), requestInfo(c))
	if fail(c, fields, err) {
		return
	}
	c.JSON(http.StatusCreated, out)
}

func (h *Handler) reverseRecovery(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	recoveryID, ok := pathID(c, "recovery_id")
	if !ok {
		return
	}
	var req NoteRequest
	if !decodeBody(c, &req, true) {
		return
	}
	out, err := h.service.ReverseRecovery(c.Request.Context(), scope, id, recoveryID, req.Reason, requestInfo(c))
	if fail(c, nil, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) close(c *gin.Context) {
	scope, ok := scopeOf(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req CloseRequest
	if !decodeBody(c, &req, false) {
		return
	}
	out, err := h.service.Close(c.Request.Context(), scope, id, req, requestInfo(c))
	if fail(c, nil, err) {
		return
	}
	c.JSON(http.StatusOK, out)
}
