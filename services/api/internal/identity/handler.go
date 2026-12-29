package identity

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/platform/redisx"
)

const refreshCookieName = "hermes_refresh"

type HandlerOptions struct {
	CookieDomain   string
	CookieSecure   bool
	RefreshTTL     time.Duration
	LoginLimit     int
	LoginWindow    time.Duration
	RedisClient    *redisx.Client
	AllowEnroll    bool
	PasswordMinLen int
}

type Handler struct {
	service *Service
	opts    HandlerOptions
	mailer  Mailer
}

type Mailer interface {
	Enqueue(ctx context.Context, scope db.Scope, req notify.Request) error
}

func NewHandler(service *Service, opts HandlerOptions) *Handler {
	if opts.PasswordMinLen == 0 {
		opts.PasswordMinLen = 12
	}
	return &Handler{service: service, opts: opts}
}

func (h *Handler) SetMailer(m Mailer) { h.mailer = m }

// maxAuthBody é o teto do corpo das rotas públicas de autenticação: são alcançáveis sem credencial
// e recebem só e-mail, senha, token e código.
const maxAuthBody = 16 << 10

func (h *Handler) RegisterPublic(r gin.IRouter) {
	auth := r.Group("/auth")
	auth.Use(httpx.BodyLimit(maxAuthBody, maxAuthBody))
	auth.POST("/login", h.login)
	auth.POST("/mfa/verify", h.rateLimit("mfa"), h.verifyMFA)
	auth.POST("/mfa/setup/enroll", h.rateLimit("mfa"), h.setupEnroll)
	auth.POST("/mfa/setup/activate", h.rateLimit("mfa"), h.setupActivate)
	auth.POST("/refresh", h.refresh)
	auth.POST("/logout", h.logout)
}

func (h *Handler) RegisterPrivate(r gin.IRouter) {
	auth := r.Group("/auth")
	auth.GET("/me", h.me)
	auth.GET("/sessions", h.listSessions)
	auth.DELETE("/sessions/:id", h.revokeSession)
	auth.POST("/mfa/enroll", h.enrollMFA)
	auth.POST("/mfa/activate", h.activateMFA)
	auth.POST("/mfa/disable", h.disableMFA)

	r.GET("/permissions", RequirePermission("users.read"), h.permissions)
	r.GET("/roles", RequirePermission("users.read"), h.roles)

	users := r.Group("/users")
	users.GET("", RequirePermission("users.read"), h.listUsers)
	users.POST("", RequirePermission("users.manage"), h.createUser)
	users.POST("/:id/roles", RequirePermission("users.manage"), h.grantRole)
	users.DELETE("/:id/roles/:role", RequirePermission("users.manage"), h.revokeRole)
	users.POST("/:id/status", RequirePermission("users.manage"), h.setStatus)
}

func (h *Handler) meta(c *gin.Context) RequestMeta {
	ip := c.ClientIP()
	ua := c.Request.UserAgent()
	requestID := httpx.RequestID(c)
	return RequestMeta{IP: &ip, UserAgent: &ua, RequestID: &requestID}
}

func (h *Handler) rateLimit(bucket string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if h.opts.RedisClient == nil || h.opts.LoginLimit <= 0 {
			c.Next()
			return
		}
		key := "ratelimit:" + bucket + ":" + c.ClientIP()
		count, err := h.opts.RedisClient.Incr(c.Request.Context(), key, h.opts.LoginWindow)
		if err != nil {
			c.Next()
			return
		}
		if int(count) > h.opts.LoginLimit {
			httpx.TooManyRequests(c, "Tente novamente mais tarde")
			return
		}
		c.Next()
	}
}

func (h *Handler) setRefreshCookie(c *gin.Context, token string) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(refreshCookieName, token, int(h.opts.RefreshTTL.Seconds()), "/api/v1/auth",
		h.opts.CookieDomain, h.opts.CookieSecure, true)
}

func (h *Handler) clearRefreshCookie(c *gin.Context) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(refreshCookieName, "", -1, "/api/v1/auth", h.opts.CookieDomain, h.opts.CookieSecure, true)
}

type loginRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

func (h *Handler) login(c *gin.Context) {
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Unprocessable(c, "E-mail e senha são obrigatórios")
		return
	}
	result, err := h.service.Login(c.Request.Context(), req.Email, req.Password, h.meta(c))
	if err != nil {
		h.authError(c, err)
		return
	}
	h.respondLogin(c, result)
}

type mfaRequest struct {
	MFAToken string `json:"mfa_token" binding:"required"`
	Code     string `json:"code" binding:"required"`
}

func (h *Handler) verifyMFA(c *gin.Context) {
	var req mfaRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Unprocessable(c, "Token e código são obrigatórios")
		return
	}
	result, err := h.service.VerifyMFA(c.Request.Context(), req.MFAToken, req.Code, h.meta(c))
	if err != nil {
		h.authError(c, err)
		return
	}
	h.respondLogin(c, result)
}

func (h *Handler) refresh(c *gin.Context) {
	token := h.refreshTokenFrom(c)
	if token == "" {
		httpx.Unauthorized(c, "Refresh token ausente")
		return
	}
	result, err := h.service.Refresh(c.Request.Context(), token, h.meta(c))
	if err != nil {
		h.clearRefreshCookie(c)
		h.authError(c, err)
		return
	}
	h.respondLogin(c, result)
}

func (h *Handler) logout(c *gin.Context) {
	token := h.refreshTokenFrom(c)
	if token != "" {
		_ = h.service.Logout(c.Request.Context(), token, h.meta(c))
	}
	h.clearRefreshCookie(c)
	c.Status(http.StatusNoContent)
}

func (h *Handler) refreshTokenFrom(c *gin.Context) string {
	if cookie, err := c.Cookie(refreshCookieName); err == nil && cookie != "" {
		return cookie
	}
	var body struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := c.ShouldBindJSON(&body); err == nil {
		return strings.TrimSpace(body.RefreshToken)
	}
	return ""
}

func (h *Handler) setupEnroll(c *gin.Context) {
	var req struct {
		SetupToken string `json:"setup_token" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Unprocessable(c, "setup_token é obrigatório")
		return
	}
	result, err := h.service.EnrollWithSetupToken(c.Request.Context(), req.SetupToken)
	if err != nil {
		h.authError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *Handler) setupActivate(c *gin.Context) {
	var req struct {
		SetupToken string `json:"setup_token" binding:"required"`
		Code       string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Unprocessable(c, "setup_token e code são obrigatórios")
		return
	}
	result, err := h.service.ActivateWithSetupToken(c.Request.Context(), req.SetupToken, req.Code, h.meta(c))
	if err != nil {
		h.authError(c, err)
		return
	}
	h.respondLogin(c, result)
}

func (h *Handler) respondLogin(c *gin.Context, result *LoginResult) {
	if result.MFASetupRequired {
		c.JSON(http.StatusOK, gin.H{"mfa_setup_required": true, "setup_token": result.SetupToken})
		return
	}
	if result.MFARequired {
		c.JSON(http.StatusOK, gin.H{"mfa_required": true, "mfa_token": result.MFAToken})
		return
	}
	h.setRefreshCookie(c, result.RefreshToken)
	c.JSON(http.StatusOK, gin.H{
		"access_token": result.AccessToken,
		"token_type":   result.TokenType,
		"expires_in":   result.ExpiresIn,
	})
}

func (h *Handler) authError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrInvalidCredentials), errors.Is(err, ErrInvalidMFACode):
		httpx.Unauthorized(c, "Credenciais inválidas")
	case errors.Is(err, ErrAccountInactive):
		httpx.Forbidden(c, "Conta inativa")
	case errors.Is(err, ErrMFARequired):
		httpx.Forbidden(c, "Este papel exige MFA configurado")
	case errors.Is(err, ErrSessionReuse):
		httpx.Unauthorized(c, "Sessão revogada por segurança")
	default:
		httpx.Internal(c)
	}
}

func (h *Handler) me(c *gin.Context) {
	principal, ok := CurrentPrincipal(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	c.JSON(http.StatusOK, principal)
}

func (h *Handler) listSessions(c *gin.Context) {
	principal, _ := CurrentPrincipal(c)
	sessions, err := h.service.ListSessions(c.Request.Context(), principal.UserID)
	if err != nil {
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: sessions})
}

func (h *Handler) revokeSession(c *gin.Context) {
	principal, _ := CurrentPrincipal(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return
	}
	if err := h.service.RevokeSession(c.Request.Context(), principal.UserID, id); err != nil {
		httpx.NotFound(c, "Sessão inexistente")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) enrollMFA(c *gin.Context) {
	principal, _ := CurrentPrincipal(c)
	result, err := h.service.EnrollMFA(c.Request.Context(), principal.UserID, principal.Email)
	if err != nil {
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *Handler) activateMFA(c *gin.Context) {
	principal, _ := CurrentPrincipal(c)
	var req struct {
		Code string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Unprocessable(c, "Código é obrigatório")
		return
	}
	if err := h.service.ActivateMFA(c.Request.Context(), principal.UserID, req.Code, h.meta(c)); err != nil {
		h.authError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) disableMFA(c *gin.Context) {
	principal, _ := CurrentPrincipal(c)
	var req struct {
		Password string `json:"password" binding:"required"`
		Code     string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Unprocessable(c, "Senha e código são obrigatórios")
		return
	}
	if err := h.service.DisableMFA(c.Request.Context(), principal.UserID, req.Password, req.Code, h.meta(c)); err != nil {
		h.authError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) permissions(c *gin.Context) {
	items, err := h.service.Repository().Permissions(c.Request.Context())
	if err != nil {
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items})
}

func (h *Handler) roles(c *gin.Context) {
	items, err := h.service.Repository().Roles(c.Request.Context())
	if err != nil {
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items})
}

func (h *Handler) listUsers(c *gin.Context) {
	users, err := h.service.Repository().ListUsers(c.Request.Context(), 200)
	if err != nil {
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: users})
}

func (h *Handler) createUser(c *gin.Context) {
	var req struct {
		Email    string `json:"email" binding:"required,email"`
		FullName string `json:"full_name" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Unprocessable(c, "E-mail, nome e senha são obrigatórios")
		return
	}
	if len(req.Password) < h.opts.PasswordMinLen {
		httpx.Unprocessable(c, "A senha deve ter ao menos 12 caracteres",
			httpx.FieldError{Field: "password", Code: "too_short"})
		return
	}
	hash, err := crypto.HashPassword(req.Password)
	if err != nil {
		httpx.Internal(c)
		return
	}
	user, err := h.service.Repository().CreateUser(c.Request.Context(), req.Email, req.FullName, hash, "active")
	if err != nil {
		httpx.Conflict(c, "E-mail já cadastrado")
		return
	}
	actor, _ := CurrentPrincipal(c)
	meta := h.meta(c)
	_ = h.service.Repository().LogActivity(c.Request.Context(), &actor.UserID, "user", "users.created",
		"user", user.ID.String(), meta.IP, meta.UserAgent, meta.RequestID)
	h.sendWelcome(c, user, actor)
	c.JSON(http.StatusCreated, user)
}

func (h *Handler) grantRole(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return
	}
	var req struct {
		RoleKey       string `json:"role_key" binding:"required"`
		ScopeClientID string `json:"scope_client_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Unprocessable(c, "role_key é obrigatório")
		return
	}
	var scope *uuid.UUID
	if strings.TrimSpace(req.ScopeClientID) != "" {
		parsed, err := uuid.Parse(req.ScopeClientID)
		if err != nil {
			httpx.Unprocessable(c, "scope_client_id inválido")
			return
		}
		scope = &parsed
	}
	actor, _ := CurrentPrincipal(c)
	if err := h.service.Repository().GrantRole(c.Request.Context(), userID, req.RoleKey, scope, &actor.UserID); err != nil {
		httpx.Unprocessable(c, "Papel inexistente ou usuário inválido")
		return
	}
	meta := h.meta(c)
	_ = h.service.Repository().LogActivity(c.Request.Context(), &actor.UserID, "user", "users.role_granted",
		"user", userID.String(), meta.IP, meta.UserAgent, meta.RequestID)
	h.notifyRoleChange(c, userID, actor, "Papel concedido", req.RoleKey)
	c.Status(http.StatusNoContent)
}

func (h *Handler) revokeRole(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return
	}
	var scope *uuid.UUID
	if raw := strings.TrimSpace(c.Query("scope_client_id")); raw != "" {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			httpx.Unprocessable(c, "scope_client_id inválido")
			return
		}
		scope = &parsed
	}
	if err := h.service.Repository().RevokeRole(c.Request.Context(), userID, c.Param("role"), scope); err != nil {
		httpx.Internal(c)
		return
	}
	actor, _ := CurrentPrincipal(c)
	meta := h.meta(c)
	_ = h.service.Repository().LogActivity(c.Request.Context(), &actor.UserID, "user", "users.role_revoked",
		"user", userID.String(), meta.IP, meta.UserAgent, meta.RequestID)
	h.notifyRoleChange(c, userID, actor, "Papel revogado", c.Param("role"))
	c.Status(http.StatusNoContent)
}

func (h *Handler) setStatus(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return
	}
	var req struct {
		Status string `json:"status" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Unprocessable(c, "status é obrigatório")
		return
	}
	allowed := map[string]bool{"active": true, "invited": true, "suspended": true, "disabled": true}
	if !allowed[req.Status] {
		httpx.Unprocessable(c, "status inválido")
		return
	}
	if err := h.service.Repository().SetStatus(c.Request.Context(), userID, req.Status); err != nil {
		httpx.Internal(c)
		return
	}
	actor, _ := CurrentPrincipal(c)
	meta := h.meta(c)
	_ = h.service.Repository().LogActivity(c.Request.Context(), &actor.UserID, "user", "users.status_changed",
		"user", userID.String(), meta.IP, meta.UserAgent, meta.RequestID)
	c.Status(http.StatusNoContent)
}

func (h *Handler) sendWelcome(c *gin.Context, user *User, actor *Principal) {
	if h.mailer == nil {
		return
	}
	if actor == nil {
		return
	}
	actorName := strings.TrimSpace(actor.FullName)
	if actorName == "" {
		actorName = "quem administra a instância"
	}
	req := notify.Request{
		Template:   "account.welcome",
		To:         notify.Recipient{Name: user.FullName, Email: user.Email},
		UserID:     &user.ID,
		EntityType: "user",
		EntityID:   user.ID.String(),
		Vars: map[string]string{
			"first_name": firstName(user.FullName),
			"actor":      actorName,
		},
		Facts: []notify.Fact{
			{Label: "Conta", Value: user.Email, Mono: true},
			{Label: "Criada por", Value: actorName},
			{Label: "Criada em", Value: user.CreatedAt.Format("02/01/2006 15:04")},
		},
		ActionPath: "/entrar",
	}
	if err := h.mailer.Enqueue(c.Request.Context(), db.UnrestrictedScope(&actor.UserID), req); err != nil {
		slog.Default().Warn("boas-vindas não enfileiradas",
			slog.String("usuario", user.ID.String()), slog.String("erro", err.Error()))
	}
}

func firstName(full string) string {
	full = strings.TrimSpace(full)
	if full == "" {
		return "você"
	}
	if i := strings.IndexByte(full, ' '); i > 0 {
		return full[:i]
	}
	return full
}

// notifyRoleChange avisa a própria pessoa que o alcance da conta dela mudou. É aviso de segurança:
// vai mesmo para quem dispensou os demais e-mails.
func (h *Handler) notifyRoleChange(c *gin.Context, userID uuid.UUID, actor *Principal, what, role string) {
	if h.mailer == nil || actor == nil {
		return
	}
	user, err := h.service.Repository().UserByID(c.Request.Context(), userID)
	if err != nil || user == nil {
		return
	}
	actorName := strings.TrimSpace(actor.FullName)
	if actorName == "" {
		actorName = "quem administra a instância"
	}
	req := notify.Request{
		Template:   "account.role_changed",
		To:         notify.Recipient{Name: user.FullName, Email: user.Email},
		UserID:     &userID,
		EntityType: "user",
		EntityID:   userID.String(),
		Vars:       map[string]string{"actor": actorName},
		Facts: []notify.Fact{
			{Label: "Mudança", Value: what},
			{Label: "Papel", Value: role},
			{Label: "Quando", Value: time.Now().Format("02/01/2006 15:04")},
		},
		ActionPath:     "/visao-geral",
		IdempotencyKey: "account.role_changed:" + userID.String() + ":" + role + ":" + what + ":" + time.Now().UTC().Format("20060102150405.000"),
	}
	if err := h.mailer.Enqueue(c.Request.Context(), db.UnrestrictedScope(&actor.UserID), req); err != nil {
		slog.Default().Warn("aviso de mudança de papel não enfileirado", slog.String("erro", err.Error()))
	}
}
