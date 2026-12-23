package documents

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

var allPermissions = []string{"documents.read", "documents.write", "contracts.validate"}

// newRouter monta as rotas com um principal injetado no lugar do middleware de autenticação.
func newRouter(service *Service, principal *identity.Principal) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(httpx.RequestIDMiddleware())
	router.Use(func(c *gin.Context) {
		if principal != nil {
			c.Set("principal", principal)
		}
		c.Next()
	})
	NewHandler(service, 1<<20).Register(router.Group("/api/v1"))
	return router
}

func principalFor(fx dbtest.Fixture, permissions ...string) *identity.Principal {
	return &identity.Principal{UserID: fx.UserID, FullName: "Analista HTTP", Status: "active",
		Permissions: permissions, ClientIDs: []uuid.UUID{fx.ClientID}}
}

type response struct {
	status int
	header http.Header
	body   map[string]any
	raw    []byte
}

func do(t *testing.T, router *gin.Engine, req *http.Request) response {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	out := response{status: rec.Code, header: rec.Header(), raw: rec.Body.Bytes()}
	if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") && rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out.body); err != nil {
			t.Fatalf("%s %s: resposta não é JSON: %s", req.Method, req.URL.Path, rec.Body.String())
		}
	}
	return out
}

func call(t *testing.T, router *gin.Engine, method, path string, body any) response {
	t.Helper()
	var reader *bytes.Reader
	switch v := body.(type) {
	case nil:
		reader = bytes.NewReader(nil)
	case string:
		reader = bytes.NewReader([]byte(v))
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	return do(t, router, httptest.NewRequest(method, "/api/v1"+path, reader))
}

func multipartRequest(t *testing.T, path string, fields map[string]string, fileName string, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if fileName != "" {
		part, err := writer.CreateFormFile("file", fileName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1"+path, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func fieldCodes(r response) map[string]string {
	out := map[string]string{}
	items, _ := r.body["errors"].([]any)
	for _, item := range items {
		entry, _ := item.(map[string]any)
		field, _ := entry["field"].(string)
		code, _ := entry["code"].(string)
		out[field] = code
	}
	return out
}

func problemCode(r response) string {
	value, _ := r.body["type"].(string)
	return strings.TrimPrefix(value, httpx.ErrorBaseURI)
}

// O contrato HTTP da biblioteca, do envio à validação, com os nomes de campo que a tela consome.
func TestHTTPContract(t *testing.T) {
	e := newEnv(t, nil)
	router := newRouter(e.svc, principalFor(e.fx, allPermissions...))
	data := textPDF(t, contractLines)

	created := do(t, router, multipartRequest(t, "/documents", map[string]string{
		"company_id": e.fx.CompanyID.String(), "doc_type": "contract", "title": "Contrato Alfa",
		"issued_at": "2026-03-01", "financial_account_id": e.fx.AccountID.String(), "notes": "Enviado pelo cliente",
	}, "contrato.pdf", data))
	if created.status != http.StatusCreated {
		t.Fatalf("POST /documents: %d %s", created.status, created.raw)
	}
	for _, key := range []string{"id", "client_id", "client_name", "company_id", "company_name", "doc_type", "title",
		"notes", "issued_at", "reference_date", "financial_account_id", "financial_account_name", "transaction_id",
		"current_version", "retention", "purged_at", "uploaded_by", "created_at", "updated_at", "current", "extraction_counts"} {
		if _, ok := created.body[key]; !ok {
			t.Errorf("documento sem o campo %q", key)
		}
	}
	id, _ := created.body["id"].(string)
	current, _ := created.body["current"].(map[string]any)
	if current["checksum_sha256"] != sum(data) || current["text_status"] != "pending" || current["file_name"] != "contrato.pdf" {
		t.Fatalf("versão corrente: %v", current)
	}
	if _, leaked := current["storage_key"]; leaked {
		t.Error("a chave do armazenamento não pode sair na API")
	}
	if created.body["issued_at"] != "2026-03-01" {
		t.Errorf("data civil: %v", created.body["issued_at"])
	}
	e.drain()

	// Duplicata: 409 com o documento existente.
	dup := do(t, router, multipartRequest(t, "/documents", map[string]string{"company_id": e.fx.CompanyID.String(), "doc_type": "contract"}, "copia.pdf", data))
	if dup.status != http.StatusConflict || problemCode(dup) != "duplicate_document" {
		t.Fatalf("duplicata: %d %s", dup.status, dup.raw)
	}
	if of, _ := dup.body["duplicate_of"].(map[string]any); of["id"] != id {
		t.Errorf("duplicate_of: %v", dup.body["duplicate_of"])
	}

	// Validação do envio.
	bad := do(t, router, multipartRequest(t, "/documents", map[string]string{"company_id": "x", "doc_type": "contract", "issued_at": "01/03/2026"}, "a.pdf", data))
	if codes := fieldCodes(bad); bad.status != http.StatusUnprocessableEntity || codes["company_id"] != "invalid_uuid" || codes["issued_at"] != "invalid_date" {
		t.Errorf("campos inválidos: %d %v", bad.status, codes)
	}
	noType := do(t, router, multipartRequest(t, "/documents", map[string]string{"company_id": e.fx.CompanyID.String(), "doc_type": "contrato"}, "b.txt", []byte("conteúdo b")))
	if noType.status != http.StatusUnprocessableEntity || fieldCodes(noType)["doc_type"] != "invalid_value" {
		t.Errorf("tipo desconhecido: %d %s", noType.status, noType.raw)
	}
	noFile := do(t, router, multipartRequest(t, "/documents", map[string]string{"company_id": e.fx.CompanyID.String(), "doc_type": "other"}, "", nil))
	if noFile.status != http.StatusUnprocessableEntity || fieldCodes(noFile)["file"] != "required" {
		t.Errorf("sem arquivo: %d %s", noFile.status, noFile.raw)
	}
	noOwner := do(t, router, multipartRequest(t, "/documents", map[string]string{"doc_type": "other"}, "c.txt", []byte("conteúdo c")))
	if noOwner.status != http.StatusUnprocessableEntity || fieldCodes(noOwner)["client_id"] != "required" {
		t.Errorf("sem cliente: %d %s", noOwner.status, noOwner.raw)
	}
	tooBig := do(t, router, multipartRequest(t, "/documents", map[string]string{"company_id": e.fx.CompanyID.String(), "doc_type": "other"},
		"grande.bin", bytes.Repeat([]byte("a"), 3<<20)))
	if tooBig.status != http.StatusRequestEntityTooLarge {
		t.Errorf("arquivo grande demais: %d", tooBig.status)
	}

	// Lista e detalhe.
	list := call(t, router, "GET", "/documents?doc_type=contract&q=alfa&limit=10", nil)
	items, _ := list.body["data"].([]any)
	page, _ := list.body["page"].(map[string]any)
	if list.status != http.StatusOK || len(items) != 1 || page["has_more"] != false {
		t.Fatalf("GET /documents: %d %s", list.status, list.raw)
	}
	empty := call(t, router, "GET", "/documents?doc_type=invoice", nil)
	if data, ok := empty.body["data"].([]any); !ok || len(data) != 0 {
		t.Errorf("lista vazia deve ser [], não null: %s", empty.raw)
	}
	if r := call(t, router, "GET", "/documents?doc_type=xpto&limit=0&client_id=1", nil); r.status != http.StatusUnprocessableEntity || len(fieldCodes(r)) != 3 {
		t.Errorf("filtros inválidos: %d %s", r.status, r.raw)
	}
	detail := call(t, router, "GET", "/documents/"+id, nil)
	versions, _ := detail.body["versions"].([]any)
	if detail.status != http.StatusOK || len(versions) != 1 {
		t.Fatalf("GET /documents/{id}: %d %s", detail.status, detail.raw)
	}
	counts, _ := detail.body["extraction_counts"].(map[string]any)
	if counts["suggested"].(float64) < 5 {
		t.Errorf("contagem de sugestões: %v", counts)
	}

	// Download por streaming: bytes idênticos, sempre anexo, com checksum.
	download := call(t, router, "GET", "/documents/"+id+"/download", nil)
	if download.status != http.StatusOK || !bytes.Equal(download.raw, data) {
		t.Fatalf("download: %d (%d bytes)", download.status, len(download.raw))
	}
	if download.header.Get("X-Checksum-SHA256") != sum(data) || !strings.HasPrefix(download.header.Get("Content-Disposition"), "attachment;") ||
		download.header.Get("X-Content-Type-Options") != "nosniff" || download.header.Get("Cache-Control") != "no-store" {
		t.Errorf("cabeçalhos do download: %v", download.header)
	}
	if r := call(t, router, "GET", "/documents/"+id+"/download?version=9", nil); r.status != http.StatusNotFound {
		t.Errorf("versão inexistente: %d", r.status)
	}

	// Nova versão e lista de versões.
	second := textPDF(t, append(append([]string{}, contractLines...), "Cláusula 11. Nova tarifa de R$ 0,45."))
	added := do(t, router, multipartRequest(t, "/documents/"+id+"/versions", map[string]string{"note": "Versão assinada"}, "contrato-assinado.pdf", second))
	if added.status != http.StatusCreated || added.body["current_version"].(float64) != 2 {
		t.Fatalf("POST versions: %d %s", added.status, added.raw)
	}
	e.drain()
	listed := call(t, router, "GET", "/documents/"+id+"/versions", nil)
	if all, _ := listed.body["data"].([]any); len(all) != 2 {
		t.Fatalf("GET versions: %s", listed.raw)
	}
	if r := call(t, router, "GET", "/documents/"+id+"/download?version=1", nil); !bytes.Equal(r.raw, data) || r.header.Get("X-Document-Version") != "1" {
		t.Error("a versão 1 deveria continuar disponível e idêntica")
	}

	// Texto por página e extrações.
	pages := call(t, router, "GET", "/documents/"+id+"/pages?version=1", nil)
	pageItems, _ := pages.body["pages"].([]any)
	if pages.status != http.StatusOK || len(pageItems) != 1 {
		t.Fatalf("GET pages: %d %s", pages.status, pages.raw)
	}
	for _, key := range []string{"page_number", "text", "from_ocr", "ocr_confidence"} {
		if _, ok := pageItems[0].(map[string]any)[key]; !ok {
			t.Errorf("página sem o campo %q", key)
		}
	}
	extractions := call(t, router, "GET", "/documents/"+id+"/extractions?version=1&status=suggested&kind=percentage", nil)
	found, _ := extractions.body["data"].([]any)
	if extractions.status != http.StatusOK || len(found) != 1 {
		t.Fatalf("GET extractions: %d %s", extractions.status, extractions.raw)
	}
	extraction := found[0].(map[string]any)
	for _, key := range []string{"id", "document_id", "document_version_id", "version", "page_number", "char_start", "char_end",
		"excerpt", "matched_text", "excerpt_located", "kind", "value_amount", "value_currency", "value_rate", "value_quantity",
		"value_date", "unit", "extraction_method", "extractor_version", "confidence", "from_ocr", "status", "reviewed_by",
		"reviewed_at", "review_note", "ocr_confirmed", "created_at", "in_use"} {
		if _, ok := extraction[key]; !ok {
			t.Errorf("extração sem o campo %q", key)
		}
	}
	if extraction["value_rate"] != "2.49000000" || extraction["matched_text"] != "2,49%" {
		t.Errorf("percentual trafega como string decimal: %v", extraction)
	}
	if r := call(t, router, "GET", "/documents/"+id+"/extractions?status=aprovada", nil); r.status != http.StatusUnprocessableEntity {
		t.Errorf("estado inválido: %d", r.status)
	}

	// Validação humana.
	path := "/documents/" + id + "/extractions/" + extraction["id"].(string) + "/validate"
	if r := call(t, router, "POST", path, map[string]any{"decision": "aprovar"}); r.status != http.StatusUnprocessableEntity || fieldCodes(r)["decision"] != "invalid_value" {
		t.Errorf("decisão inválida: %d %s", r.status, r.raw)
	}
	confirmed := call(t, router, "POST", path, map[string]any{"decision": "confirm", "note": "Conferido"})
	reviewer, _ := confirmed.body["reviewed_by"].(map[string]any)
	if confirmed.status != http.StatusOK || confirmed.body["status"] != "confirmed" || reviewer["id"] != e.fx.UserID.String() {
		t.Fatalf("confirmação: %d %s", confirmed.status, confirmed.raw)
	}
	if r := call(t, router, "POST", path, map[string]any{"decision": "confirm"}); r.status != http.StatusConflict || problemCode(r) != "extraction_already_reviewed" {
		t.Errorf("confirmar duas vezes: %d %s", r.status, r.raw)
	}

	// Extração manual e edição de metadados.
	manual := call(t, router, "POST", "/documents/"+id+"/extractions", map[string]any{"version": 1, "page_number": 1,
		"excerpt": "aviso prévio de 30 dias", "kind": "termination", "unit": "days", "value_quantity": 30})
	if manual.status != http.StatusCreated || manual.body["extraction_method"] != "manual" || manual.body["excerpt_located"] != true {
		t.Fatalf("extração manual: %d %s", manual.status, manual.raw)
	}
	wrong := call(t, router, "POST", "/documents/"+id+"/extractions", map[string]any{"version": 1, "page_number": 1,
		"excerpt": "aviso prévio de 30 dias", "kind": "penalty", "unit": "percent", "value_rate": "abc"})
	if wrong.status != http.StatusUnprocessableEntity || fieldCodes(wrong)["value_rate"] != "invalid_decimal" {
		t.Errorf("percentual inválido: %d %s", wrong.status, wrong.raw)
	}
	patched := call(t, router, "PATCH", "/documents/"+id, map[string]any{"title": "Contrato Alfa assinado", "reference_date": "2026-03-01",
		"financial_account_id": nil})
	if patched.status != http.StatusOK || patched.body["title"] != "Contrato Alfa assinado" || patched.body["financial_account_id"] != nil ||
		patched.body["reference_date"] != "2026-03-01" || patched.body["issued_at"] != "2026-03-01" {
		t.Fatalf("PATCH: %d %s", patched.status, patched.raw)
	}
	if r := call(t, router, "PATCH", "/documents/"+id, map[string]any{"title": " "}); r.status != http.StatusUnprocessableEntity {
		t.Errorf("título vazio: %d", r.status)
	}
	reprocessed := call(t, router, "POST", "/documents/"+id+"/reprocess?version=1", nil)
	if reprocessed.status != http.StatusAccepted || reprocessed.body["queued"] != false {
		t.Errorf("reprocessamento: %d %s", reprocessed.status, reprocessed.raw)
	}

	if r := call(t, router, "GET", "/documents/não-é-uuid", nil); r.status != http.StatusBadRequest {
		t.Errorf("identificador inválido: %d", r.status)
	}
	if r := call(t, router, "GET", "/documents/"+uuid.NewString(), nil); r.status != http.StatusNotFound {
		t.Errorf("documento inexistente: %d", r.status)
	}
}

// Permissões: cada rota exige a sua, e recurso de outro cliente responde 404, nunca 403.
func TestHTTPPermissionsAndScope(t *testing.T) {
	e := newEnv(t, nil)
	other := e.fixture()
	doc := e.create(e.fx, "contract", "contrato.pdf", textPDF(t, contractLines))
	e.drain()
	extraction := e.extractions(e.fx, doc.ID)[0]
	base := "/documents/" + doc.ID.String()
	validatePath := base + "/extractions/" + extraction.ID.String() + "/validate"

	anonymous := newRouter(e.svc, nil)
	if r := call(t, anonymous, "GET", "/documents", nil); r.status != http.StatusUnauthorized {
		t.Errorf("sem autenticação: %d", r.status)
	}

	reader := newRouter(e.svc, principalFor(e.fx, "documents.read"))
	if r := call(t, reader, "GET", base, nil); r.status != http.StatusOK {
		t.Errorf("leitura com documents.read: %d", r.status)
	}
	if r := call(t, reader, "GET", base+"/download", nil); r.status != http.StatusOK {
		t.Errorf("download com documents.read: %d", r.status)
	}
	for name, req := range map[string]*http.Request{
		"envio":       multipartRequest(t, "/documents", map[string]string{"company_id": e.fx.CompanyID.String(), "doc_type": "other"}, "a.txt", []byte("a")),
		"nova versão": multipartRequest(t, base+"/versions", nil, "b.txt", []byte("b")),
		"edição":      httptest.NewRequest("PATCH", "/api/v1"+base, strings.NewReader(`{"title":"x"}`)),
		"reprocessar": httptest.NewRequest("POST", "/api/v1"+base+"/reprocess", nil),
		"extração":    httptest.NewRequest("POST", "/api/v1"+base+"/extractions", strings.NewReader(`{}`)),
		"validar":     httptest.NewRequest("POST", "/api/v1"+validatePath, strings.NewReader(`{"decision":"confirm"}`)),
	} {
		if r := do(t, reader, req); r.status != http.StatusForbidden {
			t.Errorf("%s só com documents.read deveria ser 403, veio %d", name, r.status)
		}
	}

	// Quem envia documentos não valida extração: validar é de quem tem contracts.validate.
	writer := newRouter(e.svc, principalFor(e.fx, "documents.read", "documents.write"))
	if r := call(t, writer, "POST", validatePath, map[string]any{"decision": "confirm"}); r.status != http.StatusForbidden {
		t.Errorf("validar sem contracts.validate: %d", r.status)
	}
	if got := e.extractions(e.fx, doc.ID)[0].Status; got != ExtractionSuggested {
		t.Errorf("a extração não pode ter mudado: %s", got)
	}
	noRead := newRouter(e.svc, principalFor(e.fx, "contracts.validate"))
	if r := call(t, noRead, "GET", base, nil); r.status != http.StatusForbidden {
		t.Errorf("leitura sem documents.read: %d", r.status)
	}

	// Outro cliente, com todas as permissões: 404 em tudo, e a lista não vaza.
	stranger := newRouter(e.svc, principalFor(other, allPermissions...))
	for _, path := range []string{base, base + "/download", base + "/pages", base + "/extractions", base + "/versions"} {
		if r := call(t, stranger, "GET", path, nil); r.status != http.StatusNotFound {
			t.Errorf("GET %s por outro cliente deveria ser 404, veio %d", path, r.status)
		}
	}
	if r := call(t, stranger, "POST", validatePath, map[string]any{"decision": "confirm"}); r.status != http.StatusNotFound {
		t.Errorf("validar extração de outro cliente: %d", r.status)
	}
	if r := do(t, stranger, multipartRequest(t, base+"/versions", nil, "c.txt", []byte("c"))); r.status != http.StatusNotFound {
		t.Errorf("nova versão em documento de outro cliente: %d", r.status)
	}
	list := call(t, stranger, "GET", "/documents", nil)
	if items, _ := list.body["data"].([]any); len(items) != 0 {
		t.Errorf("a lista de outro cliente vazou %d documento(s)", len(items))
	}
	// client_id na query não amplia o escopo.
	leak := call(t, stranger, "GET", "/documents?client_id="+e.fx.ClientID.String(), nil)
	if items, _ := leak.body["data"].([]any); len(items) != 0 {
		t.Errorf("filtrar por client_id alheio não pode devolver nada: %d", len(items))
	}
}
