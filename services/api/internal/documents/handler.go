package documents

import (
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const (
	maxJSONBody = 64 << 10
	// multipartOverhead é a folga, além do tamanho máximo do arquivo, para os campos do formulário.
	multipartOverhead = 1 << 20
)

type Handler struct {
	service         *Service
	maxRequestBytes int64
}

// NewHandler cria o handler. maxUploadBytes é o tamanho máximo de arquivo (HERMES_STORAGE_MAX_UPLOAD_MB).
func NewHandler(service *Service, maxUploadBytes int64) *Handler {
	if maxUploadBytes <= 0 {
		maxUploadBytes = 64 << 20
	}
	return &Handler{service: service, maxRequestBytes: maxUploadBytes + multipartOverhead}
}

// Register registra as rotas no grupo privado já autenticado.
func (h *Handler) Register(r gin.IRouter) {
	read := identity.RequirePermission("documents.read")
	write := identity.RequirePermission("documents.write")
	validate := identity.RequirePermission("contracts.validate")

	g := r.Group("/documents")
	g.GET("", read, h.list)
	g.POST("", write, h.create)
	g.GET("/:id", read, h.get)
	g.PATCH("/:id", write, h.update)
	g.GET("/:id/versions", read, h.versions)
	g.POST("/:id/versions", write, h.addVersion)
	g.GET("/:id/download", read, h.download)
	g.GET("/:id/pages", read, h.pages)
	g.POST("/:id/reprocess", write, h.reprocess)
	g.GET("/:id/extractions", read, h.extractions)
	g.POST("/:id/extractions", write, h.createExtraction)
	g.POST("/:id/extractions/:extractionId/validate", validate, h.reviewExtraction)
}

func (h *Handler) scope(c *gin.Context) (db.Scope, bool) {
	scope, ok := identity.ScopeFrom(c)
	if !ok {
		httpx.Unauthorized(c, "Não autenticado")
	}
	return scope, ok
}

func pathUUID(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		httpx.BadRequest(c, "Identificador inválido")
		return uuid.Nil, false
	}
	return id, true
}

// fail traduz os erros do serviço para respostas RFC 7807.
func (h *Handler) fail(c *gin.Context, err error) {
	var validation *ValidationError
	var duplicate *DuplicateError
	var conflictErr *ConflictError
	switch {
	case errors.As(err, &validation):
		httpx.Unprocessable(c, validation.Detail, validation.Fields...)
	case errors.As(err, &duplicate):
		detail := "Este arquivo já está na biblioteca do cliente: \"" + duplicate.Title + "\", versão " +
			strconv.Itoa(duplicate.Version) + ". O original não foi duplicado."
		if duplicate.SameDocument {
			detail = "O arquivo enviado é idêntico à versão " + strconv.Itoa(duplicate.Version) +
				" deste documento. Nenhuma versão nova foi criada."
		}
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{
			"type": httpx.ErrorBaseURI + "duplicate_document", "title": "Documento já enviado",
			"status": http.StatusConflict, "detail": detail, "request_id": httpx.RequestID(c),
			"duplicate_of": gin.H{"id": duplicate.DocumentID, "title": duplicate.Title, "version": duplicate.Version},
		})
	case errors.As(err, &conflictErr):
		httpx.Fail(c, http.StatusConflict, conflictErr.Code, "Conflito de estado", conflictErr.Detail)
	case errors.Is(err, ErrNotFound):
		httpx.NotFound(c, "Documento inexistente")
	case errors.Is(err, ErrPurged):
		httpx.Fail(c, http.StatusGone, "content_purged", "Conteúdo expurgado",
			"O conteúdo deste documento foi expurgado ao fim do prazo de retenção. Restam os metadados e a trilha.")
	case errors.Is(err, ErrFileGone):
		httpx.Fail(c, http.StatusGone, "file_unavailable", "Arquivo indisponível",
			"O original deste documento não está disponível no armazenamento.")
	case errors.Is(err, ErrTooLarge):
		httpx.Fail(c, http.StatusRequestEntityTooLarge, "payload_too_large", "Arquivo grande demais",
			"O arquivo excede o tamanho máximo aceito")
	case errors.Is(err, errInvalidCursor):
		httpx.Unprocessable(c, "Cursor inválido", httpx.FieldError{Field: "cursor", Code: "invalid_cursor"})
	default:
		_ = c.Error(err)
		httpx.Internal(c)
	}
}

func parseDate(raw string) (*time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, true
	}
	at, err := time.Parse(time.DateOnly, raw)
	if err != nil {
		return nil, false
	}
	return &at, true
}

func parseOptionalUUID(raw string) (*uuid.UUID, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, true
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return nil, false
	}
	return &id, true
}

// multipartForm lê o formulário e devolve o arquivo do campo file; responde o erro quando falha.
func (h *Handler) multipartForm(c *gin.Context) (*multipart.Form, *multipart.FileHeader, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, h.maxRequestBytes)
	form, err := c.MultipartForm()
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			h.fail(c, ErrTooLarge)
			return nil, nil, false
		}
		httpx.BadRequest(c, "Envie o documento como multipart/form-data, no campo file")
		return nil, nil, false
	}
	files := form.File["file"]
	if len(files) != 1 {
		_ = form.RemoveAll()
		h.fail(c, invalid("Envie exatamente um arquivo no campo file", "file", "required"))
		return nil, nil, false
	}
	return form, files[0], true
}

func formValue(form *multipart.Form, name string) string {
	if values := form.Value[name]; len(values) > 0 {
		return strings.TrimSpace(values[0])
	}
	return ""
}

func (h *Handler) create(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	form, header, ok := h.multipartForm(c)
	if !ok {
		return
	}
	defer func() { _ = form.RemoveAll() }()

	m := Metadata{DocType: formValue(form, "doc_type"), Title: formValue(form, "title")}
	if notes := formValue(form, "notes"); notes != "" {
		m.Notes = &notes
	}
	var fields []httpx.FieldError
	bad := func(field, code string) { fields = append(fields, httpx.FieldError{Field: field, Code: code}) }
	for name, dest := range map[string]**uuid.UUID{"client_id": &m.ClientID, "company_id": &m.CompanyID,
		"financial_account_id": &m.FinancialAccountID, "transaction_id": &m.TransactionID} {
		if *dest, ok = parseOptionalUUID(formValue(form, name)); !ok {
			bad(name, "invalid_uuid")
		}
	}
	for name, dest := range map[string]**time.Time{"issued_at": &m.IssuedAt, "reference_date": &m.ReferenceDate} {
		if *dest, ok = parseDate(formValue(form, name)); !ok {
			bad(name, "invalid_date")
		}
	}
	if len(fields) > 0 {
		httpx.Unprocessable(c, "Os dados do documento têm campos inválidos", fields...)
		return
	}
	file, err := header.Open()
	if err != nil {
		httpx.BadRequest(c, "Arquivo ilegível")
		return
	}
	defer file.Close()
	doc, err := h.service.Create(c.Request.Context(), scope, ops.RequestEntry(c), m,
		Upload{Name: header.Filename, MimeType: header.Header.Get("Content-Type"), Content: file})
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, doc)
}

func (h *Handler) addVersion(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	form, header, ok := h.multipartForm(c)
	if !ok {
		return
	}
	defer func() { _ = form.RemoveAll() }()
	var note *string
	if value := formValue(form, "note"); value != "" {
		note = &value
	}
	file, err := header.Open()
	if err != nil {
		httpx.BadRequest(c, "Arquivo ilegível")
		return
	}
	defer file.Close()
	doc, err := h.service.AddVersion(c.Request.Context(), scope, ops.RequestEntry(c), id, note,
		Upload{Name: header.Filename, MimeType: header.Header.Get("Content-Type"), Content: file})
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, doc)
}

func (h *Handler) list(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	f := ListFilter{DocType: strings.TrimSpace(c.Query("doc_type")), TextStatus: strings.TrimSpace(c.Query("text_status")),
		Query: c.Query("q"), Retention: strings.TrimSpace(c.Query("retention")), Cursor: strings.TrimSpace(c.Query("cursor"))}
	var fields []httpx.FieldError
	bad := func(field, code string) { fields = append(fields, httpx.FieldError{Field: field, Code: code}) }
	if f.DocType != "" && !contains(DocTypes, f.DocType) {
		bad("doc_type", "invalid_value")
	}
	if f.TextStatus != "" && !contains([]string{TextPending, TextProcessing, TextReady, TextFailed, TextUnsupported, TextPurged}, f.TextStatus) {
		bad("text_status", "invalid_value")
	}
	if f.Retention != "" && f.Retention != "expired" && f.Retention != "purged" {
		bad("retention", "invalid_value")
	}
	for name, dest := range map[string]**uuid.UUID{"client_id": &f.ClientID, "company_id": &f.CompanyID,
		"contract_id": &f.ContractID, "financial_account_id": &f.FinancialAccountID, "transaction_id": &f.TransactionID} {
		if *dest, ok = parseOptionalUUID(c.Query(name)); !ok {
			bad(name, "invalid_uuid")
		}
	}
	for name, dest := range map[string]*bool{"in_text": &f.InText, "pending_extractions": &f.PendingExtractions} {
		switch strings.TrimSpace(c.Query(name)) {
		case "", "false":
		case "true":
			*dest = true
		default:
			bad(name, "invalid_value")
		}
	}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 {
			bad("limit", "invalid_value")
		} else {
			f.Limit = limit
		}
	}
	if len(fields) > 0 {
		httpx.Unprocessable(c, "Parâmetros de consulta inválidos", fields...)
		return
	}
	docs, next, err := h.service.List(c.Request.Context(), scope, f)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: docs, Page: &httpx.Page{NextCursor: next, HasMore: next != ""}})
}

func (h *Handler) get(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	doc, err := h.service.Get(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, doc)
}

func (h *Handler) versions(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	doc, err := h.service.Get(c.Request.Context(), scope, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: doc.Versions})
}

// readJSON decodifica o corpo em dest; responde o erro quando falha. Números ficam como texto decimal.
func readJSON(c *gin.Context, dest any) bool {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxJSONBody+1))
	if err != nil || len(raw) > maxJSONBody {
		httpx.BadRequest(c, "Corpo da requisição ilegível ou grande demais")
		return false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		raw = []byte("{}")
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(dest); err != nil {
		httpx.BadRequest(c, "JSON inválido")
		return false
	}
	return true
}

// optional distingue campo ausente de campo enviado como null em um PATCH.
type optional[T any] struct {
	Set   bool
	Value *T
}

func (o *optional[T]) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = nil
		return nil
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	o.Value = &value
	return nil
}

func (h *Handler) update(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var body struct {
		Title              optional[string] `json:"title"`
		DocType            optional[string] `json:"doc_type"`
		Notes              optional[string] `json:"notes"`
		IssuedAt           optional[string] `json:"issued_at"`
		ReferenceDate      optional[string] `json:"reference_date"`
		CompanyID          optional[string] `json:"company_id"`
		FinancialAccountID optional[string] `json:"financial_account_id"`
		TransactionID      optional[string] `json:"transaction_id"`
	}
	if !readJSON(c, &body) {
		return
	}
	doc, err := h.service.Update(c.Request.Context(), scope, ops.RequestEntry(c), id, func(m *Metadata) error {
		if body.Title.Set {
			if body.Title.Value == nil || strings.TrimSpace(*body.Title.Value) == "" {
				return invalid("O título não pode ficar vazio", "title", "required")
			}
			m.Title = *body.Title.Value
		}
		if body.DocType.Set {
			if body.DocType.Value == nil {
				return invalid("Tipo de documento obrigatório", "doc_type", "required")
			}
			m.DocType = strings.TrimSpace(*body.DocType.Value)
		}
		if body.Notes.Set {
			m.Notes = body.Notes.Value
		}
		for _, item := range []struct {
			field string
			in    optional[string]
			dest  **time.Time
		}{{"issued_at", body.IssuedAt, &m.IssuedAt}, {"reference_date", body.ReferenceDate, &m.ReferenceDate}} {
			if !item.in.Set {
				continue
			}
			if item.in.Value == nil {
				*item.dest = nil
				continue
			}
			at, ok := parseDate(*item.in.Value)
			if !ok {
				return invalid("Data inválida: use AAAA-MM-DD", item.field, "invalid_date")
			}
			*item.dest = at
		}
		for _, item := range []struct {
			field string
			in    optional[string]
			dest  **uuid.UUID
		}{{"company_id", body.CompanyID, &m.CompanyID}, {"financial_account_id", body.FinancialAccountID, &m.FinancialAccountID},
			{"transaction_id", body.TransactionID, &m.TransactionID}} {
			if !item.in.Set {
				continue
			}
			if item.in.Value == nil {
				*item.dest = nil
				continue
			}
			parsedID, ok := parseOptionalUUID(*item.in.Value)
			if !ok {
				return invalid("Identificador inválido", item.field, "invalid_uuid")
			}
			*item.dest = parsedID
		}
		return nil
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, doc)
}

func versionParam(c *gin.Context) (int, bool) {
	raw := strings.TrimSpace(c.Query("version"))
	if raw == "" {
		return 0, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		httpx.Unprocessable(c, "version deve ser um inteiro positivo", httpx.FieldError{Field: "version", Code: "invalid_value"})
		return 0, false
	}
	return n, true
}

// safeFileName devolve um nome só com ASCII seguro para o cabeçalho Content-Disposition.
func safeFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "documento"
	}
	return b.String()
}

// download envia o original por streaming, sempre como anexo: o conteúdo é de terceiros e nunca é
// interpretado pelo navegador na origem da aplicação.
func (h *Handler) download(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	version, ok := versionParam(c)
	if !ok {
		return
	}
	file, err := h.service.Open(c.Request.Context(), scope, ops.RequestEntry(c), id, version)
	if err != nil {
		h.fail(c, err)
		return
	}
	defer file.Content.Close()
	headers := map[string]string{
		"Content-Disposition": `attachment; filename="` + safeFileName(file.Version.FileName) +
			`"; filename*=UTF-8''` + url.PathEscape(file.Version.FileName),
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
		"X-Checksum-SHA256":      file.Version.ChecksumSHA256,
		"X-Document-Version":     strconv.Itoa(file.Version.Version),
	}
	c.DataFromReader(http.StatusOK, file.Size, file.Version.MimeType, file.Content, headers)
}

func (h *Handler) pages(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	version, ok := versionParam(c)
	if !ok {
		return
	}
	out, err := h.service.Pages(c.Request.Context(), scope, id, version)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) reprocess(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	version, ok := versionParam(c)
	if !ok {
		return
	}
	out, err := h.service.Reprocess(c.Request.Context(), scope, ops.RequestEntry(c), id, version)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, out)
}

func (h *Handler) extractions(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	version, ok := versionParam(c)
	if !ok {
		return
	}
	f := ExtractionFilter{Version: version, Status: strings.TrimSpace(c.Query("status")), Kind: strings.TrimSpace(c.Query("kind"))}
	if f.Status != "" && !contains([]string{ExtractionSuggested, ExtractionConfirmed, ExtractionRejected}, f.Status) {
		httpx.Unprocessable(c, "Estado de extração desconhecido", httpx.FieldError{Field: "status", Code: "invalid_value"})
		return
	}
	if f.Kind != "" && !contains(Kinds, f.Kind) {
		httpx.Unprocessable(c, "Tipo de extração desconhecido", httpx.FieldError{Field: "kind", Code: "invalid_value"})
		return
	}
	out, err := h.service.Extractions(c.Request.Context(), scope, id, f)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: out})
}

// decimalField lê um decimal enviado como string ou número JSON, sem passar por ponto flutuante.
func decimalField(raw json.RawMessage) (*decimal.Decimal, bool) {
	text := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if text == "" || text == "null" {
		return nil, true
	}
	value, err := decimal.NewFromString(text)
	if err != nil {
		return nil, false
	}
	return &value, true
}

func (h *Handler) createExtraction(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var body struct {
		Version       int             `json:"version"`
		PageNumber    *int            `json:"page_number"`
		Excerpt       string          `json:"excerpt"`
		MatchedText   string          `json:"matched_text"`
		Kind          string          `json:"kind"`
		Unit          string          `json:"unit"`
		ValueAmount   json.RawMessage `json:"value_amount"`
		ValueCurrency string          `json:"value_currency"`
		ValueRate     json.RawMessage `json:"value_rate"`
		ValueQuantity *int            `json:"value_quantity"`
		ValueDate     string          `json:"value_date"`
	}
	if !readJSON(c, &body) {
		return
	}
	in := ManualExtraction{Version: body.Version, PageNumber: body.PageNumber, Excerpt: body.Excerpt,
		MatchedText: body.MatchedText, Kind: strings.TrimSpace(body.Kind), Unit: strings.TrimSpace(body.Unit),
		Currency: body.ValueCurrency, Quantity: body.ValueQuantity}
	if in.Version < 0 {
		h.fail(c, invalid("version deve ser um inteiro positivo", "version", "invalid_value"))
		return
	}
	if in.Amount, ok = decimalField(body.ValueAmount); !ok {
		h.fail(c, invalid("Valor inválido: use decimal com ponto", "value_amount", "invalid_decimal"))
		return
	}
	if in.Rate, ok = decimalField(body.ValueRate); !ok {
		h.fail(c, invalid("Percentual inválido: use decimal com ponto", "value_rate", "invalid_decimal"))
		return
	}
	if in.Date, ok = parseDate(body.ValueDate); !ok {
		h.fail(c, invalid("Data inválida: use AAAA-MM-DD", "value_date", "invalid_date"))
		return
	}
	out, err := h.service.CreateExtraction(c.Request.Context(), scope, ops.RequestEntry(c), id, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, out)
}

func (h *Handler) reviewExtraction(c *gin.Context) {
	scope, ok := h.scope(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	extractionID, ok := pathUUID(c, "extractionId")
	if !ok {
		return
	}
	var body struct {
		Decision   string `json:"decision"`
		Note       string `json:"note"`
		ConfirmOCR bool   `json:"confirm_ocr"`
	}
	if !readJSON(c, &body) {
		return
	}
	out, err := h.service.ReviewExtraction(c.Request.Context(), scope, ops.RequestEntry(c), id, extractionID,
		Review{Decision: strings.TrimSpace(body.Decision), Note: body.Note, ConfirmOCR: body.ConfirmOCR})
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
