package identity

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/platform/logx"
)

const principalKey = "principal"

func Authenticate(service *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			httpx.Unauthorized(c, "Token de acesso ausente")
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
		userID, err := service.tokens.Parse(token, purposeAccess)
		if err != nil {
			httpx.Unauthorized(c, "Token de acesso inválido ou expirado")
			return
		}
		principal, err := service.Principal(c.Request.Context(), userID)
		if err != nil {
			httpx.Unauthorized(c, "Usuário não encontrado")
			return
		}
		if principal.Status != "active" {
			httpx.Forbidden(c, "Conta inativa")
			return
		}
		c.Set(principalKey, principal)
		c.Request = c.Request.WithContext(logx.WithUserID(c.Request.Context(), principal.UserID.String()))
		c.Next()
	}
}

func RequirePermission(permission string) gin.HandlerFunc {
	return func(c *gin.Context) {
		principal, ok := CurrentPrincipal(c)
		if !ok {
			httpx.Unauthorized(c, "Não autenticado")
			return
		}
		if !principal.Can(permission) {
			httpx.Forbidden(c, "Permissão necessária: "+permission)
			return
		}
		c.Next()
	}
}

func CurrentPrincipal(c *gin.Context) (*Principal, bool) {
	value, exists := c.Get(principalKey)
	if !exists {
		return nil, false
	}
	principal, ok := value.(*Principal)
	return principal, ok
}

func ScopeOf(principal *Principal) db.Scope {
	userID := principal.UserID
	if principal.Unscoped {
		return db.UnrestrictedScope(&userID)
	}
	ids := make([]uuid.UUID, len(principal.ClientIDs))
	copy(ids, principal.ClientIDs)
	return db.Scope{UserID: &userID, ClientIDs: ids}
}

func ScopeFrom(c *gin.Context) (db.Scope, bool) {
	principal, ok := CurrentPrincipal(c)
	if !ok {
		return db.Scope{}, false
	}
	return ScopeOf(principal), true
}
