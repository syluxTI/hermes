package dashboard

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

type Handler struct {
	repo *Repository
	now  func() time.Time
}

func NewHandler(repo *Repository) *Handler {
	return &Handler{repo: repo, now: time.Now}
}

// Register registra as rotas no grupo privado já autenticado. O dashboard resume transações:
// exige a mesma permissão de leitura da listagem.
func (h *Handler) Register(r gin.IRouter) {
	dashboard := r.Group("/dashboard", identity.RequirePermission("transactions.read"))
	dashboard.GET("/summary", h.summary)
	dashboard.GET("/charts/:chart_key", h.chart)
	dashboard.GET("/filters", h.filters)
}

// request lê o escopo do token e os filtros da query string — os mesmos da listagem de transações.
func (h *Handler) request(c *gin.Context) (db.Scope, txfilter.Filter, bool) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return scope, txfilter.Filter{}, false
	}
	filter, errs := txfilter.FromQuery(c.Request.URL.Query())
	if len(errs) > 0 {
		fields := make([]httpx.FieldError, 0, len(errs))
		for _, e := range errs {
			fields = append(fields, httpx.FieldError{Field: e.Field, Code: e.Code})
		}
		httpx.Unprocessable(c, "Filtros inválidos", fields...)
		return scope, filter, false
	}
	return scope, filter, true
}

func (h *Handler) summary(c *gin.Context) {
	scope, filter, ok := h.request(c)
	if !ok {
		return
	}
	summary, err := h.repo.Summary(c.Request.Context(), scope, filter, h.now())
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, summary)
}

func (h *Handler) chart(c *gin.Context) {
	scope, filter, ok := h.request(c)
	if !ok {
		return
	}
	granularity := strings.TrimSpace(c.Query("granularity"))
	if granularity != "" && !containsString(granularities, granularity) {
		httpx.Unprocessable(c, "Granularidade inválida: use day, week ou month",
			httpx.FieldError{Field: "granularity", Code: "invalid_value"})
		return
	}
	chart, err := h.repo.Chart(c.Request.Context(), scope, c.Param("chart_key"), filter, granularity, h.now())
	switch {
	case errors.Is(err, errUnknownChart):
		httpx.NotFound(c, "Gráfico inexistente")
	case errors.Is(err, errTooManyPoints):
		httpx.Unprocessable(c, "O período é longo demais para esta granularidade: reduza o período ou use uma granularidade maior",
			httpx.FieldError{Field: "granularity", Code: "too_many_points"})
	case err != nil:
		_ = c.Error(err)
		httpx.Internal(c)
	default:
		c.JSON(http.StatusOK, chart)
	}
}

func (h *Handler) filters(c *gin.Context) {
	scope, filter, ok := h.request(c)
	if !ok {
		return
	}
	options, err := h.repo.Filters(c.Request.Context(), scope, filter)
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, options)
}
