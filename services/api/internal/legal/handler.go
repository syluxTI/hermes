package legal

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

type Options struct {
	CookieDomain string
	CookieSecure bool
}

type Handler struct {
	service *Service
	opts    Options
}

func NewHandler(service *Service, opts Options) *Handler {
	return &Handler{service: service, opts: opts}
}

func (h *Handler) RegisterPublic(r gin.IRouter) {
	group := r.Group("/legal")
	group.GET("/documents", h.listCurrent)
	group.GET("/documents/:slug", h.getDocument)
	group.GET("/cookies", h.cookieState)
	group.PUT("/cookies/consent", h.recordConsent)
}

func (h *Handler) RegisterPrivate(r gin.IRouter) {
	group := r.Group("/legal")
	group.GET("/acceptances/me", h.myAcceptances)
	group.POST("/acceptances", h.accept)
	group.GET("/cookies/history", h.consentHistory)
	group.GET("/documents/:slug/history", identity.RequirePermission("legal.read"), h.history)
	group.POST("/documents", identity.RequirePermission("legal.publish"), h.publish)
}

func kindFromSlug(slug string) (Kind, bool) {
	for _, k := range Kinds() {
		if k.Slug() == strings.ToLower(strings.TrimSpace(slug)) {
			return k, true
		}
	}
	return "", false
}

func (h *Handler) listCurrent(c *gin.Context) {
	documents, err := h.service.CurrentAll(c.Request.Context())
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	for i := range documents {
		documents[i].Body = ""
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: documents})
}

func (h *Handler) getDocument(c *gin.Context) {
	kind, ok := kindFromSlug(c.Param("slug"))
	if !ok {
		httpx.NotFound(c, "Documento legal não encontrado")
		return
	}
	document, err := h.service.Current(c.Request.Context(), kind)
	switch {
	case errors.Is(err, ErrNoDocument):
		httpx.NotFound(c, "Não há versão vigente de "+kind.Label())
		return
	case err != nil:
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, document)
}

func (h *Handler) history(c *gin.Context) {
	kind, ok := kindFromSlug(c.Param("slug"))
	if !ok {
		httpx.NotFound(c, "Documento legal não encontrado")
		return
	}
	documents, err := h.service.History(c.Request.Context(), kind)
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: documents})
}

type publishRequest struct {
	Kind          string `json:"kind"`
	Version       string `json:"version"`
	Title         string `json:"title"`
	Summary       string `json:"summary"`
	Body          string `json:"body"`
	EffectiveFrom string `json:"effective_from"`
	NoAcceptance  bool   `json:"no_acceptance"`
}

func (h *Handler) publish(c *gin.Context) {
	principal, ok := identity.CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		httpx.BadRequest(c, "Corpo da requisição inválido ou maior que 1 MB")
		return
	}
	var req publishRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		httpx.BadRequest(c, "Corpo da requisição não é JSON válido")
		return
	}
	kind, err := ParseKind(req.Kind)
	if err != nil {
		httpx.Unprocessable(c, "Tipo de documento desconhecido",
			httpx.FieldError{Field: "kind", Code: "unknown_kind"})
		return
	}
	in := PublishInput{
		Kind: kind, Version: req.Version, Title: req.Title, Summary: req.Summary,
		Body: req.Body, Requires: !req.NoAcceptance,
	}
	if trimmed := strings.TrimSpace(req.EffectiveFrom); trimmed != "" {
		parsed, err := time.Parse(time.RFC3339, trimmed)
		if err != nil {
			httpx.Unprocessable(c, "Vigência inválida",
				httpx.FieldError{Field: "effective_from", Code: "invalid_date"})
			return
		}
		in.EffectiveFrom = parsed
	}
	document, err := h.service.Publish(c.Request.Context(), identity.ScopeOf(principal),
		principal.UserID, in, ops.RequestEntry(c))
	if err != nil {
		if strings.Contains(err.Error(), "legal_documents_version_unique") {
			httpx.Conflict(c, "Já existe uma versão com este número para este documento")
			return
		}
		if strings.Contains(err.Error(), "legal_documents_version_check") {
			httpx.Unprocessable(c, "Número de versão inválido",
				httpx.FieldError{Field: "version", Code: "invalid_version"})
			return
		}
		if strings.Contains(err.Error(), "pelo menos 200 caracteres") {
			httpx.Unprocessable(c, "Corpo do documento muito curto",
				httpx.FieldError{Field: "body", Code: "too_short"})
			return
		}
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusCreated, document)
}

func (h *Handler) myAcceptances(c *gin.Context) {
	principal, ok := identity.CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	pending, err := h.service.Pending(c.Request.Context(), principal.UserID)
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	accepted, err := h.service.Acceptances(c.Request.Context(), principal.UserID)
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"pending": pending, "accepted": accepted})
}

type acceptRequest struct {
	Kind          string `json:"kind"`
	Version       string `json:"version"`
	ContentSHA256 string `json:"content_sha256"`
	Context       string `json:"context"`
}

func (h *Handler) accept(c *gin.Context) {
	principal, ok := identity.CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	var req acceptRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.BadRequest(c, "Corpo da requisição não é JSON válido")
		return
	}
	kind, err := ParseKind(req.Kind)
	if err != nil {
		httpx.Unprocessable(c, "Tipo de documento desconhecido",
			httpx.FieldError{Field: "kind", Code: "unknown_kind"})
		return
	}
	acceptance, err := h.service.Accept(c.Request.Context(), identity.ScopeOf(principal), principal.UserID,
		AcceptInput{Kind: kind, Version: req.Version, ContentSHA256: req.ContentSHA256, Context: req.Context},
		ops.RequestEntry(c))
	switch {
	case errors.Is(err, ErrNoDocument):
		httpx.NotFound(c, "Não há versão vigente de "+kind.Label())
	case errors.Is(err, ErrStaleVersion):
		httpx.Conflict(c, "Esta não é mais a versão vigente. Recarregue o documento e leia a versão atual antes de aceitar")
	case errors.Is(err, ErrContentMismatch):
		httpx.Conflict(c, "O texto aceito não corresponde ao texto vigente. Recarregue o documento antes de aceitar")
	case err != nil:
		_ = c.Error(err)
		httpx.Internal(c)
	default:
		c.JSON(http.StatusCreated, acceptance)
	}
}

func (h *Handler) visitorID(c *gin.Context) *uuid.UUID {
	raw, err := c.Cookie(VisitorCookieName)
	if err != nil {
		return nil
	}
	parsed, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil
	}
	return &parsed
}

func (h *Handler) setVisitorCookie(c *gin.Context, id uuid.UUID) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(VisitorCookieName, id.String(), int(VisitorCookieTTL.Seconds()), "/",
		h.opts.CookieDomain, h.opts.CookieSecure, true)
}

func (h *Handler) setConsentCookie(c *gin.Context, consent CookieConsent) {
	value := consent.Decision + ":" + consent.PolicyVersion
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(ConsentCookieName, value, int(VisitorCookieTTL.Seconds()), "/",
		h.opts.CookieDomain, h.opts.CookieSecure, false)
}

func (h *Handler) cookieState(c *gin.Context) {
	state, err := h.service.CookieState(c.Request.Context(), h.visitorID(c))
	switch {
	case errors.Is(err, ErrNoDocument):
		httpx.NotFound(c, "Não há versão vigente da Política de Cookies")
		return
	case err != nil:
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, state)
}

type consentRequest struct {
	Decision    string `json:"decision"`
	Preferences bool   `json:"preferences"`
}

func (h *Handler) recordConsent(c *gin.Context) {
	var req consentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.BadRequest(c, "Corpo da requisição não é JSON válido")
		return
	}
	visitor := h.visitorID(c)
	if visitor == nil {
		generated := uuid.New()
		visitor = &generated
	}
	in := ConsentInput{VisitorID: *visitor, Decision: strings.TrimSpace(req.Decision), Preferences: req.Preferences}
	trail := ops.RequestEntry(c)
	if principal, ok := identity.CurrentPrincipal(c); ok {
		id := principal.UserID
		in.UserID = &id
	}
	consent, err := h.service.RecordCookieConsent(c.Request.Context(), in, trail)
	switch {
	case errors.Is(err, ErrInvalidDecision):
		httpx.Unprocessable(c, "Decisão de cookies inválida",
			httpx.FieldError{Field: "decision", Code: "invalid_decision"})
	case errors.Is(err, ErrNoDocument):
		httpx.NotFound(c, "Não há versão vigente da Política de Cookies")
	case err != nil:
		_ = c.Error(err)
		httpx.Internal(c)
	default:
		h.setVisitorCookie(c, consent.VisitorID)
		h.setConsentCookie(c, consent)
		c.JSON(http.StatusOK, consent)
	}
}

func (h *Handler) consentHistory(c *gin.Context) {
	visitor := h.visitorID(c)
	if visitor == nil {
		c.JSON(http.StatusOK, httpx.Collection{Data: []CookieConsent{}})
		return
	}
	history, err := h.service.ConsentHistory(c.Request.Context(), *visitor)
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: history})
}

func RequireAcceptance(service *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		if strings.HasPrefix(c.FullPath(), "/api/v1/legal/") {
			c.Next()
			return
		}
		principal, ok := identity.CurrentPrincipal(c)
		if !ok {
			c.Next()
			return
		}
		pending, err := service.HasPending(c.Request.Context(), principal.UserID)
		if err != nil {
			_ = c.Error(err)
			httpx.Internal(c)
			c.Abort()
			return
		}
		if pending {
			httpx.Fail(c, http.StatusForbidden, "legal_acceptance_required",
				"Aceite pendente",
				"Há versão nova dos documentos legais aguardando o seu aceite. "+
					"Nenhuma alteração é aceita até que você leia e aceite a versão vigente.")
			c.Abort()
			return
		}
		c.Next()
	}
}
