package reports

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const maxRequestBody = 64 << 10

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// Register registra as rotas no grupo privado já autenticado.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("reports.read")
	export := identity.RequirePermission("reports.export")

	exports := r.Group("/exports")
	exports.POST("", export, h.create)
	exports.GET("/:id", read, h.get)
	exports.GET("/:id/download", export, h.download)

	reports := r.Group("/reports")
	reports.GET("", read, h.list)
	reports.GET("/:id", read, h.get)
	reports.GET("/:id/download", export, h.download)
	reports.DELETE("/:id", export, h.remove)
}

func requestInfo(c *gin.Context) RequestInfo {
	return RequestInfo{RequestID: httpx.RequestID(c), IP: c.ClientIP(), UserAgent: c.Request.UserAgent()}
}

func (h *Handler) create(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBody+1))
	if err != nil || len(raw) > maxRequestBody {
		httpx.BadRequest(c, "Corpo da requisição ilegível ou grande demais")
		return
	}
	var body struct {
		Type    string         `json:"type"`
		Format  string         `json:"format"`
		Filters map[string]any `json:"filters"`
		Notes   string         `json:"notes"`
	}
	// UseNumber: um valor numérico de filtro (min_amount) segue como texto decimal, sem float.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		httpx.BadRequest(c, "JSON inválido")
		return
	}
	report, fields, err := h.service.Create(c.Request.Context(), scope, CreateRequest{
		Type: strings.TrimSpace(body.Type), Format: strings.TrimSpace(body.Format),
		Filters: body.Filters, Notes: body.Notes,
	}, requestInfo(c))
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	if len(fields) > 0 {
		httpx.Unprocessable(c, "O pedido de exportação tem campos inválidos", fields...)
		return
	}
	c.JSON(http.StatusAccepted, report)
}

func (h *Handler) get(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return
	}
	report, err := h.service.Get(c.Request.Context(), scope, id)
	if errors.Is(err, ErrNotFound) {
		httpx.NotFound(c, "Relatório inexistente")
		return
	}
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, report)
}

func (h *Handler) list(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	var fields []httpx.FieldError
	filter := ListFilter{Cursor: c.Query("cursor")}
	pick := func(name string, accepted []string) string {
		value := strings.TrimSpace(c.Query(name))
		if value != "" && !contains(accepted, value) {
			fields = append(fields, httpx.FieldError{Field: name, Code: "invalid_value"})
			return ""
		}
		return value
	}
	filter.Status = pick("status", Statuses)
	filter.ReportType = pick("report_type", Types)
	filter.Format = pick("format", Formats)
	switch strings.TrimSpace(c.Query("mine")) {
	case "", "false":
	case "true":
		filter.Mine = true
	default:
		fields = append(fields, httpx.FieldError{Field: "mine", Code: "invalid_value"})
	}
	if raw := strings.TrimSpace(c.Query("client_id")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			fields = append(fields, httpx.FieldError{Field: "client_id", Code: "invalid_uuid"})
		} else {
			filter.ClientID = &id
		}
	}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 {
			fields = append(fields, httpx.FieldError{Field: "limit", Code: "invalid_value"})
		} else {
			filter.Limit = limit
		}
	}
	if len(fields) > 0 {
		httpx.Unprocessable(c, "Parâmetros de consulta inválidos", fields...)
		return
	}
	reports, page, err := h.service.List(c.Request.Context(), scope, filter)
	if errors.Is(err, errInvalidCursor) {
		httpx.Unprocessable(c, "Cursor inválido", httpx.FieldError{Field: "cursor", Code: "invalid_cursor"})
		return
	}
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: reports, Page: page})
}

func (h *Handler) download(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return
	}
	file, err := h.service.Open(c.Request.Context(), scope, id, requestInfo(c))
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, "Relatório inexistente")
		return
	case errors.Is(err, ErrNotReady):
		httpx.Conflict(c, "O relatório ainda não está pronto para download")
		return
	case errors.Is(err, ErrExpired):
		httpx.Fail(c, http.StatusGone, "expired", "Recurso expirado",
			"O relatório expirou e o arquivo foi removido. Solicite a exportação novamente.")
		return
	case errors.Is(err, ErrFileGone):
		httpx.Fail(c, http.StatusGone, "file_unavailable", "Arquivo indisponível",
			"O arquivo deste relatório não está mais disponível. Solicite a exportação novamente.")
		return
	case err != nil:
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	defer file.Content.Close()

	name := safeFileName(file.Report)
	headers := map[string]string{
		"Content-Disposition":    `attachment; filename="` + name + `"; filename*=UTF-8''` + url.PathEscape(name),
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
	}
	if file.Report.ChecksumSHA256 != nil {
		headers["X-Checksum-SHA256"] = *file.Report.ChecksumSHA256
	}
	c.DataFromReader(http.StatusOK, file.Size, file.ContentType, file.Content, headers)
}

// safeFileName devolve um nome só com ASCII seguro para o cabeçalho Content-Disposition.
func safeFileName(report *Report) string {
	name := "hermes-relatorio-" + report.ID.String()[:8] + "." + report.Format
	if report.FileName != nil {
		name = *report.FileName
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func (h *Handler) remove(c *gin.Context) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return
	}
	err = h.service.Delete(c.Request.Context(), scope, id, requestInfo(c))
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, "Relatório inexistente")
	case errors.Is(err, ErrForbidden):
		httpx.Forbidden(c, "Somente o autor do relatório ou um usuário de escopo irrestrito pode excluí-lo")
	case err != nil:
		_ = c.Error(err)
		httpx.Internal(c)
	default:
		c.Status(http.StatusNoContent)
	}
}
