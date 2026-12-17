package httpx

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

const ErrorBaseURI = "https://hermes.sylux.com/errors/"

type FieldError struct {
	Field string `json:"field"`
	Code  string `json:"code"`
}

type Problem struct {
	Type      string       `json:"type"`
	Title     string       `json:"title"`
	Status    int          `json:"status"`
	Detail    string       `json:"detail,omitempty"`
	RequestID string       `json:"request_id,omitempty"`
	Errors    []FieldError `json:"errors,omitempty"`
}

type Page struct {
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

type Collection struct {
	Data any   `json:"data"`
	Page *Page `json:"page,omitempty"`
}

func Fail(c *gin.Context, status int, code, title, detail string, fields ...FieldError) {
	problem := Problem{
		Type:      ErrorBaseURI + code,
		Title:     title,
		Status:    status,
		Detail:    detail,
		RequestID: RequestID(c),
		Errors:    fields,
	}
	c.AbortWithStatusJSON(status, problem)
}

func BadRequest(c *gin.Context, detail string) {
	Fail(c, http.StatusBadRequest, "bad_request", "Requisição malformada", detail)
}

func Unauthorized(c *gin.Context, detail string) {
	Fail(c, http.StatusUnauthorized, "unauthorized", "Não autenticado", detail)
}

func Forbidden(c *gin.Context, detail string) {
	Fail(c, http.StatusForbidden, "forbidden", "Sem permissão", detail)
}

func NotFound(c *gin.Context, detail string) {
	Fail(c, http.StatusNotFound, "not_found", "Recurso inexistente", detail)
}

func Conflict(c *gin.Context, detail string) {
	Fail(c, http.StatusConflict, "conflict", "Conflito de estado", detail)
}

func Unprocessable(c *gin.Context, detail string, fields ...FieldError) {
	Fail(c, http.StatusUnprocessableEntity, "validation_failed", "Validação falhou", detail, fields...)
}

func TooManyRequests(c *gin.Context, detail string) {
	Fail(c, http.StatusTooManyRequests, "rate_limited", "Limite de requisições excedido", detail)
}

func Internal(c *gin.Context) {
	Fail(c, http.StatusInternalServerError, "internal_error", "Erro interno", "A requisição não pôde ser concluída")
}

func Unavailable(c *gin.Context, detail string) {
	Fail(c, http.StatusServiceUnavailable, "dependency_unavailable", "Dependência indisponível", detail)
}

func RequestID(c *gin.Context) string {
	if v, ok := c.Get("request_id"); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
