package ingestion

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/ingestion/entity"
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const maxIdempotencyLength = 200

func requireTargetPermission(c *gin.Context, target model.Target) error {
	descriptor, ok := entity.For(target)
	if !ok {
		return nil
	}
	principal, found := identity.CurrentPrincipal(c)
	if !found || !principal.Can(descriptor.Permission()) {
		return &PermissionError{Permission: descriptor.Permission(),
			Detail: "Importar para " + strings.ToLower(descriptor.Label()) + " exige a permissão " +
				descriptor.Permission() + ", a mesma que a criação pela tela"}
	}
	return nil
}

// Handler expõe o pipeline em /ingestions.
type Handler struct {
	service         *Service
	maxRequestBytes int64
}

func NewHandler(service *Service) *Handler {
	// Teto do corpo do upload: 20 arquivos no limite padrão de 64 MiB, mais os campos do formulário.
	return &Handler{service: service, maxRequestBytes: MaxUploadFiles*(64<<20) + 1<<20}
}

// SetMaxRequestBytes ajusta o teto do corpo de uma requisição de upload (todos os arquivos somados).
func (h *Handler) SetMaxRequestBytes(n int64) {
	if n > 0 {
		h.maxRequestBytes = n
	}
}

// Register registra as rotas no grupo privado, já autenticado.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("ingestion.read")
	write := identity.RequirePermission("ingestion.import")
	commit := identity.RequirePermission("ingestion.commit")

	g := r.Group("/ingestions")
	g.POST("", write, h.upload)
	g.GET("", read, h.list)
	g.GET("/:id", read, h.get)
	g.GET("/:id/preview", read, h.preview)
	g.PUT("/:id/mapping", write, h.saveMapping)
	g.POST("/:id/validate", write, h.validate)
	g.GET("/:id/staging", read, h.staging)
	g.POST("/:id/commit", commit, h.commit)
	g.POST("/:id/reprocess", write, h.reprocess)
	g.DELETE("/:id", write, h.discard)
}

type issueError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// problem é o erro RFC 7807 do httpx com a mensagem de cada campo, que a tela de mapeamento exibe.
type problem struct {
	Type      string       `json:"type"`
	Title     string       `json:"title"`
	Status    int          `json:"status"`
	Detail    string       `json:"detail,omitempty"`
	RequestID string       `json:"request_id,omitempty"`
	Errors    []issueError `json:"errors,omitempty"`
}

func (h *Handler) fail(c *gin.Context, err error) {
	var state *StateError
	var validation *ValidationError
	var permission *PermissionError
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, "Importação, empresa ou conta inexistente ou fora da sua carteira")
	case errors.As(err, &state):
		httpx.Conflict(c, state.Detail)
	case errors.Is(err, ErrForbiddenScope):
		httpx.Forbidden(c, "Importar clientes exige acesso irrestrito à carteira, como a criação pela tela")
	case errors.As(err, &permission):
		httpx.Forbidden(c, permission.Detail)
	case errors.As(err, &validation):
		out := problem{
			Type: httpx.ErrorBaseURI + validation.Code, Title: "Validação falhou",
			Status: http.StatusUnprocessableEntity, Detail: validation.Detail, RequestID: httpx.RequestID(c),
		}
		for _, issue := range validation.Issues {
			out.Errors = append(out.Errors, issueError{Field: string(issue.Field), Code: issue.Code, Message: issue.Message})
		}
		c.AbortWithStatusJSON(http.StatusUnprocessableEntity, out)
	default:
		slog.Default().Error("requisição de ingestão falhou",
			slog.String("request_id", httpx.RequestID(c)), slog.String("erro", err.Error()))
		httpx.Internal(c)
	}
}

func (h *Handler) scope(c *gin.Context) (db.Scope, bool) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
	}
	return scope, ok
}

func (h *Handler) target(c *gin.Context) (db.Scope, uuid.UUID, bool) {
	scope, ok := h.scope(c)
	if !ok {
		return scope, uuid.Nil, false
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.NotFound(c, "Importação inexistente ou fora da sua carteira")
		return scope, uuid.Nil, false
	}
	return scope, id, true
}

func idempotencyKey(c *gin.Context, required bool) (string, bool) {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" && required {
		c.AbortWithStatusJSON(http.StatusUnprocessableEntity, problem{
			Type: httpx.ErrorBaseURI + "validation_failed", Title: "Validação falhou",
			Status: http.StatusUnprocessableEntity, Detail: "O cabeçalho Idempotency-Key é obrigatório",
			RequestID: httpx.RequestID(c), Errors: []issueError{{Field: "Idempotency-Key", Code: "required"}},
		})
		return "", false
	}
	if len(key) > maxIdempotencyLength {
		c.AbortWithStatusJSON(http.StatusUnprocessableEntity, problem{
			Type: httpx.ErrorBaseURI + "validation_failed", Title: "Validação falhou",
			Status: http.StatusUnprocessableEntity, Detail: "Idempotency-Key deve ter no máximo 200 caracteres",
			RequestID: httpx.RequestID(c), Errors: []issueError{{Field: "Idempotency-Key", Code: "too_long"}},
		})
		return "", false
	}
	return key, true
}

func (h *Handler) upload(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	key, ok := idempotencyKey(c, false)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, h.maxRequestBytes)
	form, err := c.MultipartForm()
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpx.Fail(c, http.StatusRequestEntityTooLarge, "payload_too_large", "Requisição grande demais",
				"O envio excede o tamanho máximo aceito em uma requisição")
			return
		}
		httpx.BadRequest(c, "Envie os arquivos como multipart/form-data, no campo files")
		return
	}
	defer func() { _ = form.RemoveAll() }()

	value := func(name string) string {
		if values := form.Value[name]; len(values) > 0 {
			return strings.TrimSpace(values[0])
		}
		return ""
	}
	in := UploadInput{Target: model.Target(value("target")), IdempotencyKey: key}
	if err := requireTargetPermission(c, in.Target); err != nil {
		h.fail(c, err)
		return
	}
	if in.CompanyID, err = uuid.Parse(value("company_id")); err != nil {
		h.fail(c, invalid("Informe a empresa de destino (company_id)", "company_id", "required"))
		return
	}
	if raw := value("financial_account_id"); raw != "" {
		accountID, err := uuid.Parse(raw)
		if err != nil {
			h.fail(c, invalid("Conta financeira inválida", "financial_account_id", "invalid_value"))
			return
		}
		in.FinancialAccountID = &accountID
	}
	headers := append(append([]*multipart.FileHeader{}, form.File["files"]...), form.File["files[]"]...)
	for _, header := range headers {
		header := header
		in.Files = append(in.Files, UploadFile{
			Name: header.Filename, MimeType: header.Header.Get("Content-Type"), Size: header.Size,
			Open: func() (io.ReadCloser, error) { return header.Open() },
		})
	}
	results, err := h.service.Upload(c.Request.Context(), scope, ops.RequestEntry(c), in)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, httpx.Collection{Data: results})
}

func (h *Handler) list(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	f := ListFilter{
		Status: strings.TrimSpace(c.Query("status")), Target: strings.TrimSpace(c.Query("target")),
		Query: c.Query("q"), Cursor: c.Query("cursor"),
	}
	if f.Status != "" && !validStatuses[f.Status] {
		h.fail(c, invalid("Estado de importação desconhecido", "status", "invalid_value"))
		return
	}
	if f.Target != "" && !validTarget(model.Target(f.Target)) {
		h.fail(c, invalid("Destino de importação desconhecido", "target", "invalid_value"))
		return
	}
	for name, dest := range map[string]**uuid.UUID{"client_id": &f.ClientID, "company_id": &f.CompanyID} {
		if raw := strings.TrimSpace(c.Query(name)); raw != "" {
			id, err := uuid.Parse(raw)
			if err != nil {
				h.fail(c, invalid("Identificador inválido em "+name, model.Field(name), "invalid_value"))
				return
			}
			*dest = &id
		}
	}
	var valid bool
	if f.Limit, valid = limitParam(c); !valid {
		h.fail(c, invalid("O limite deve ser um número entre 1 e 200", "limit", "invalid_value"))
		return
	}
	items, page, err := h.service.List(c.Request.Context(), scope, f)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items, Page: page})
}

func limitParam(c *gin.Context) (int, bool) {
	raw := strings.TrimSpace(c.Query("limit"))
	if raw == "" {
		return 0, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

func (h *Handler) get(c *gin.Context) {
	scope, id, ok := h.target(c)
	if !ok {
		return
	}
	item, err := h.service.Get(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, item)
}

func (h *Handler) preview(c *gin.Context) {
	scope, id, ok := h.target(c)
	if !ok {
		return
	}
	out, err := h.service.Preview(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) saveMapping(c *gin.Context) {
	scope, id, ok := h.target(c)
	if !ok {
		return
	}
	current, err := h.service.Get(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	if err := requireTargetPermission(c, current.Target); err != nil {
		h.fail(c, err)
		return
	}
	var mapping model.Mapping
	if err := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)).Decode(&mapping); err != nil {
		httpx.BadRequest(c, "Corpo inválido: envie o mapeamento de colunas em JSON")
		return
	}
	item, err := h.service.SaveMapping(c.Request.Context(), scope, ops.RequestEntry(c), id, mapping)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, item)
}

func (h *Handler) validate(c *gin.Context) {
	scope, id, ok := h.target(c)
	if !ok {
		return
	}
	current, err := h.service.Get(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	if err := requireTargetPermission(c, current.Target); err != nil {
		h.fail(c, err)
		return
	}
	item, err := h.service.RequestValidation(c.Request.Context(), scope, ops.RequestEntry(c), id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, item)
}

type stagingList struct {
	Data    []StagingRecord `json:"data"`
	Page    *httpx.Page     `json:"page"`
	Summary *StagingSummary `json:"summary"`
}

func (h *Handler) staging(c *gin.Context) {
	scope, id, ok := h.target(c)
	if !ok {
		return
	}
	status := strings.TrimSpace(c.Query("validation_status"))
	if status != "" && !validRowStatuses[status] {
		h.fail(c, invalid("Situação de validação desconhecida", "validation_status", "invalid_value"))
		return
	}
	limit, valid := limitParam(c)
	if !valid {
		h.fail(c, invalid("O limite deve ser um número entre 1 e 200", "limit", "invalid_value"))
		return
	}
	items, page, summary, err := h.service.Staging(c.Request.Context(), scope, id, status, limit, c.Query("cursor"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, stagingList{Data: items, Page: page, Summary: summary})
}

func (h *Handler) commit(c *gin.Context) {
	scope, id, ok := h.target(c)
	if !ok {
		return
	}
	key, ok := idempotencyKey(c, true)
	if !ok {
		return
	}
	current, err := h.service.Get(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	if err := requireTargetPermission(c, current.Target); err != nil {
		h.fail(c, err)
		return
	}
	var body struct {
		ConfirmOCR      bool  `json:"confirm_ocr"`
		IncludeWarnings *bool `json:"include_warnings"`
	}
	err = json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<16)).Decode(&body)
	if err != nil && !errors.Is(err, io.EOF) {
		httpx.BadRequest(c, "Corpo inválido: envie confirm_ocr e include_warnings em JSON")
		return
	}
	in := CommitInput{ConfirmOCR: body.ConfirmOCR, IncludeWarnings: true, IdempotencyKey: key}
	if body.IncludeWarnings != nil {
		in.IncludeWarnings = *body.IncludeWarnings
	}
	result, err := h.service.Commit(c.Request.Context(), scope, ops.RequestEntry(c), id, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *Handler) reprocess(c *gin.Context) {
	scope, id, ok := h.target(c)
	if !ok {
		return
	}
	item, err := h.service.Reprocess(c.Request.Context(), scope, ops.RequestEntry(c), id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, item)
}

func (h *Handler) discard(c *gin.Context) {
	scope, id, ok := h.target(c)
	if !ok {
		return
	}
	if err := h.service.Discard(c.Request.Context(), scope, ops.RequestEntry(c), id); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
