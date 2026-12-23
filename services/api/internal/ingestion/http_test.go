package ingestion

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
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

var allPermissions = []string{"ingestion.read", "ingestion.import", "ingestion.commit"}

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
	NewHandler(service).Register(router.Group("/api/v1"))
	return router
}

func principalFor(fx dbtest.Fixture, permissions ...string) *identity.Principal {
	return &identity.Principal{UserID: fx.UserID, FullName: "Analista HTTP", Status: "active",
		Permissions: permissions, ClientIDs: []uuid.UUID{fx.ClientID}}
}

type response struct {
	status int
	body   map[string]any
	raw    string
}

func do(t *testing.T, router *gin.Engine, req *http.Request) response {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	out := response{status: rec.Code, raw: rec.Body.String()}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out.body); err != nil {
			t.Fatalf("%s %s: resposta não é JSON: %s", req.Method, req.URL.Path, out.raw)
		}
	}
	return out
}

func call(t *testing.T, router *gin.Engine, method, path string, body any, headers map[string]string) response {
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
	req := httptest.NewRequest(method, "/api/v1"+path, reader)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	return do(t, router, req)
}

func uploadRequest(t *testing.T, fields map[string]string, files map[string][]byte, order []string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range order {
		part, err := writer.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(files[name]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/ingestions", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func keysOf(m map[string]any) map[string]bool {
	out := map[string]bool{}
	for key := range m {
		out[key] = true
	}
	return out
}

// O contrato HTTP do §9, do upload ao commit, com os nomes de campo que a tela consome.
func TestHTTPContract(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	router := newRouter(e.svc, principalFor(fx, allPermissions...))

	empty := call(t, router, "GET", "/ingestions", nil, nil)
	if empty.status != 200 || !strings.Contains(empty.raw, `"data":[]`) {
		t.Fatalf("listagem vazia deve trazer data [] e não null: %d %s", empty.status, empty.raw)
	}

	fields := map[string]string{"company_id": fx.CompanyID.String(), "target": "transactions"}
	files := map[string][]byte{"vendas.csv": []byte(decimalCSV()), "foto.bin": {0, 1, 2, 3, 0xff, 0, 0, 0x80}}
	req := uploadRequest(t, fields, files, []string{"vendas.csv", "foto.bin"})
	req.Header.Set("Idempotency-Key", "upload-1")
	uploaded := do(t, router, req)
	if uploaded.status != 201 {
		t.Fatalf("upload: %d %s", uploaded.status, uploaded.raw)
	}
	results := uploaded.body["data"].([]any)
	if len(results) != 2 {
		t.Fatalf("um resultado por arquivo, na ordem enviada: %s", uploaded.raw)
	}
	first, second := results[0].(map[string]any), results[1].(map[string]any)
	if first["outcome"] != "accepted" || first["file_name"] != "vendas.csv" || first["duplicate_of"] != nil || first["reason"] != nil {
		t.Fatalf("primeiro resultado: %v", first)
	}
	if second["outcome"] != "rejected" || second["ingestion"] != nil || second["reason"] == nil || second["code"] != "unsupported_format" {
		t.Fatalf("segundo resultado: %v", second)
	}
	ingestion := first["ingestion"].(map[string]any)
	id := ingestion["id"].(string)
	for _, key := range []string{"id", "client_id", "company_id", "financial_account_id", "target", "file_name", "file_size",
		"mime_type", "checksum_sha256", "detected_format", "status", "row_count", "valid_count", "warning_count",
		"error_count", "duplicate_count", "promoted_count", "ocr_applied", "ocr_confidence", "ocr_confirmed_at",
		"failure_reason", "attempt", "reprocessed_from_id", "uploaded_by", "imported_at", "created_at", "updated_at", "warnings"} {
		if !keysOf(ingestion)[key] {
			t.Fatalf("campo %s ausente na ingestão: %s", key, uploaded.raw)
		}
	}
	if ingestion["status"] != "uploaded" || ingestion["financial_account_id"] != nil || ingestion["ocr_confidence"] != nil ||
		ingestion["uploaded_by"].(map[string]any)["id"] != fx.UserID.String() {
		t.Fatalf("ingestão criada: %v", ingestion)
	}

	// Repetir o upload com a mesma chave devolve a mesma ingestão; sem a chave é arquivo duplicado.
	req = uploadRequest(t, fields, files, []string{"vendas.csv"})
	req.Header.Set("Idempotency-Key", "upload-1")
	replay := do(t, router, req).body["data"].([]any)[0].(map[string]any)
	if replay["outcome"] != "accepted" || replay["ingestion"].(map[string]any)["id"] != id {
		t.Fatalf("repetição do upload com a mesma chave: %v", replay)
	}
	duplicate := do(t, router, uploadRequest(t, fields, files, []string{"vendas.csv"})).body["data"].([]any)[0].(map[string]any)
	if duplicate["outcome"] != "duplicate_file" || duplicate["duplicate_of"].(map[string]any)["id"] != id || duplicate["ingestion"] != nil {
		t.Fatalf("upload repetido: %v", duplicate)
	}

	// Validações do upload.
	bad := do(t, router, uploadRequest(t, map[string]string{"company_id": fx.CompanyID.String(), "target": "bank_statement"}, files, []string{"vendas.csv"}))
	if bad.status != 422 || !strings.Contains(bad.raw, "financial_account_id") {
		t.Fatalf("extrato sem conta: %d %s", bad.status, bad.raw)
	}
	missing := do(t, router, uploadRequest(t, map[string]string{"company_id": uuid.NewString(), "target": "transactions"}, files, []string{"vendas.csv"}))
	if missing.status != 404 {
		t.Fatalf("empresa inexistente: %d %s", missing.status, missing.raw)
	}
	none := do(t, router, uploadRequest(t, fields, files, nil))
	if none.status != 422 {
		t.Fatalf("upload sem arquivo: %d %s", none.status, none.raw)
	}

	if early := call(t, router, "GET", "/ingestions/"+id+"/preview", nil, nil); early.status != 409 {
		t.Fatalf("prévia antes da leitura: %d %s", early.status, early.raw)
	}
	e.mustDrain()

	preview := call(t, router, "GET", "/ingestions/"+id+"/preview", nil, nil)
	if preview.status != 200 {
		t.Fatalf("prévia: %d %s", preview.status, preview.raw)
	}
	for _, key := range []string{"ingestion", "tables", "statements", "suggestion", "mapping", "fields", "amount_modes"} {
		if !keysOf(preview.body)[key] {
			t.Fatalf("campo %s ausente na prévia", key)
		}
	}
	table := preview.body["tables"].([]any)[0].(map[string]any)
	for _, key := range []string{"index", "name", "page", "header_row", "column_count", "total_rows", "headers", "rows"} {
		if !keysOf(table)[key] {
			t.Fatalf("campo %s ausente na tabela da prévia: %v", key, table)
		}
	}
	row := table["rows"].([]any)[1].(map[string]any)
	if row["row_number"] != float64(2) || len(row["cells"].([]any)) != 5 {
		t.Fatalf("linha da prévia: %v", row)
	}
	field := preview.body["fields"].([]any)[0].(map[string]any)
	if field["key"] != "occurred_at" || field["label"] == "" || field["required"] != true {
		t.Fatalf("campo canônico da prévia: %v", field)
	}
	mode := preview.body["amount_modes"].([]any)[0].(map[string]any)
	if mode["key"] != "signed" || mode["label"] == "" || preview.body["mapping"] != nil || !strings.Contains(preview.raw, `"statements":[]`) {
		t.Fatalf("modos de valor ou mapeamento da prévia: %v", mode)
	}

	if early := call(t, router, "POST", "/ingestions/"+id+"/validate", nil, nil); early.status != 409 {
		t.Fatalf("validação sem mapeamento: %d %s", early.status, early.raw)
	}
	broken := call(t, router, "PUT", "/ingestions/"+id+"/mapping", map[string]any{
		"table": 0, "header_row": 0, "amount_mode": "signed", "columns": map[string]int{"description": 1}}, nil)
	if broken.status != 422 {
		t.Fatalf("mapeamento incompleto: %d %s", broken.status, broken.raw)
	}
	issues := broken.body["errors"].([]any)
	if len(issues) < 2 || issues[0].(map[string]any)["message"] == nil || issues[0].(map[string]any)["code"] == nil {
		t.Fatalf("os erros do mapeamento devem vir por campo, com mensagem: %s", broken.raw)
	}
	saved := call(t, router, "PUT", "/ingestions/"+id+"/mapping", txMapping, nil)
	if saved.status != 200 || saved.body["status"] != "awaiting_mapping" {
		t.Fatalf("mapeamento: %d %s", saved.status, saved.raw)
	}
	validating := call(t, router, "POST", "/ingestions/"+id+"/validate", nil, nil)
	if validating.status != 202 || validating.body["status"] != "validating" {
		t.Fatalf("validação: %d %s", validating.status, validating.raw)
	}
	e.mustDrain()

	staging := call(t, router, "GET", "/ingestions/"+id+"/staging?limit=4", nil, nil)
	if staging.status != 200 {
		t.Fatalf("staging: %d %s", staging.status, staging.raw)
	}
	summary := staging.body["summary"].(map[string]any)
	if summary["valid"] != float64(14) || summary["invalid"] != float64(1) || summary["total"] != float64(15) ||
		summary["warning"] != float64(0) || summary["duplicate"] != float64(0) || summary["pending"] != float64(0) {
		t.Fatalf("resumo do staging: %v", summary)
	}
	page := staging.body["page"].(map[string]any)
	items := staging.body["data"].([]any)
	if len(items) != 4 || page["has_more"] != true || page["next_cursor"] == "" {
		t.Fatalf("paginação do staging: %d %v", len(items), page)
	}
	record := items[0].(map[string]any)
	for _, key := range []string{"id", "row_number", "table_index", "raw", "normalized", "validation_status", "issues", "duplicate_of", "promoted"} {
		if !keysOf(record)[key] {
			t.Fatalf("campo %s ausente na linha de staging: %v", key, record)
		}
	}
	if record["raw"].(map[string]any)["cells"] == nil || record["normalized"].(map[string]any)["amount"] != "0.000001" ||
		record["validation_status"] != "valid" || len(record["issues"].([]any)) != 0 {
		t.Fatalf("linha de staging: %v", record)
	}
	next := call(t, router, "GET", "/ingestions/"+id+"/staging?limit=200&cursor="+page["next_cursor"].(string), nil, nil)
	if len(next.body["data"].([]any)) != 11 || next.body["page"].(map[string]any)["has_more"] != false {
		t.Fatalf("segunda página do staging: %s", next.raw)
	}
	invalidOnly := call(t, router, "GET", "/ingestions/"+id+"/staging?validation_status=invalid", nil, nil)
	issue := invalidOnly.body["data"].([]any)[0].(map[string]any)["issues"].([]any)[0].(map[string]any)
	if issue["code"] != model.CodeTooManyDecimals || issue["severity"] != "error" || issue["message"] == "" || issue["field"] == nil {
		t.Fatalf("problema de validação: %v", issue)
	}
	if bad := call(t, router, "GET", "/ingestions/"+id+"/staging?validation_status=x", nil, nil); bad.status != 422 {
		t.Fatalf("filtro inválido: %d", bad.status)
	}

	if noKey := call(t, router, "POST", "/ingestions/"+id+"/commit", map[string]any{}, nil); noKey.status != 422 {
		t.Fatalf("commit sem Idempotency-Key: %d %s", noKey.status, noKey.raw)
	}
	committed := call(t, router, "POST", "/ingestions/"+id+"/commit", nil, map[string]string{"Idempotency-Key": "commit-1"})
	if committed.status != 200 || committed.body["promoted"] != float64(14) || committed.body["skipped_invalid"] != float64(1) ||
		committed.body["skipped_duplicates"] != float64(0) || committed.body["skipped_warnings"] != float64(0) ||
		committed.body["ingestion"].(map[string]any)["status"] != "imported" || !keysOf(committed.body)["bank_statement_id"] {
		t.Fatalf("commit: %d %s", committed.status, committed.raw)
	}
	again := call(t, router, "POST", "/ingestions/"+id+"/commit", nil, map[string]string{"Idempotency-Key": "commit-1"})
	if again.status != 200 || again.body["promoted"] != float64(14) {
		t.Fatalf("repetição do commit: %d %s", again.status, again.raw)
	}
	if other := call(t, router, "POST", "/ingestions/"+id+"/commit", nil, map[string]string{"Idempotency-Key": "commit-2"}); other.status != 409 {
		t.Fatalf("commit de ingestão importada com outra chave: %d", other.status)
	}
	if gone := call(t, router, "DELETE", "/ingestions/"+id, nil, nil); gone.status != 409 {
		t.Fatalf("descarte de ingestão importada: %d", gone.status)
	}
	promoted := call(t, router, "GET", "/ingestions/"+id+"/staging?validation_status=valid&limit=1", nil, nil)
	pointer := promoted.body["data"].([]any)[0].(map[string]any)["promoted"].(map[string]any)
	if pointer["kind"] != "transaction" || pointer["id"] == nil {
		t.Fatalf("ponteiro do registro promovido: %v", pointer)
	}

	reprocessed := call(t, router, "POST", "/ingestions/"+id+"/reprocess", nil, nil)
	if reprocessed.status != 202 || reprocessed.body["reprocessed_from_id"] != id || reprocessed.body["id"] == id {
		t.Fatalf("reprocessamento: %d %s", reprocessed.status, reprocessed.raw)
	}
	newID := reprocessed.body["id"].(string)
	if discarded := call(t, router, "DELETE", "/ingestions/"+newID, nil, nil); discarded.status != 204 {
		t.Fatalf("descarte: %d %s", discarded.status, discarded.raw)
	}
	e.mustDrain()

	list := call(t, router, "GET", "/ingestions?status=imported&target=transactions&q=vendas&company_id="+fx.CompanyID.String()+"&client_id="+fx.ClientID.String(), nil, nil)
	if list.status != 200 || len(list.body["data"].([]any)) != 1 || list.body["page"].(map[string]any)["has_more"] != false {
		t.Fatalf("listagem filtrada: %d %s", list.status, list.raw)
	}
	paged := call(t, router, "GET", "/ingestions?limit=1", nil, nil)
	cursor, _ := paged.body["page"].(map[string]any)["next_cursor"].(string)
	if len(paged.body["data"].([]any)) != 1 || cursor == "" {
		t.Fatalf("paginação da listagem: %s", paged.raw)
	}
	rest := call(t, router, "GET", "/ingestions?limit=1&cursor="+cursor, nil, nil)
	if len(rest.body["data"].([]any)) != 1 || rest.body["data"].([]any)[0].(map[string]any)["id"] == paged.body["data"].([]any)[0].(map[string]any)["id"] {
		t.Fatalf("segunda página da listagem: %s", rest.raw)
	}
	if bad := call(t, router, "GET", "/ingestions?status=nada", nil, nil); bad.status != 422 {
		t.Fatalf("filtro de estado inválido: %d", bad.status)
	}
	if detail := call(t, router, "GET", "/ingestions/"+id, nil, nil); detail.status != 200 || detail.body["promoted_count"] != float64(14) {
		t.Fatalf("detalhe: %d %s", detail.status, detail.raw)
	}
}

func TestHTTPPermissionsAndScope(t *testing.T) {
	e := newEnv(t, nil)
	fx := e.fx
	other := e.fixture()
	ing := e.accepted(fx, model.TargetBankStatement, "extrato.ofx", ofxFile("12", "", baseEntries...))
	e.mustDrain()
	path := "/ingestions/" + ing.ID.String()

	if r := call(t, newRouter(e.svc, nil), "GET", "/ingestions", nil, nil); r.status != 401 {
		t.Fatalf("sem principal: %d", r.status)
	}
	if r := call(t, newRouter(e.svc, principalFor(fx)), "GET", "/ingestions", nil, nil); r.status != 403 {
		t.Fatalf("sem permissão de leitura: %d", r.status)
	}
	reader := newRouter(e.svc, principalFor(fx, "ingestion.read"))
	if r := call(t, reader, "GET", path, nil, nil); r.status != 200 {
		t.Fatalf("leitura: %d", r.status)
	}
	for _, attempt := range [][2]string{{"POST", path + "/commit"}, {"POST", path + "/validate"}, {"PUT", path + "/mapping"},
		{"POST", path + "/reprocess"}, {"DELETE", path}, {"POST", "/ingestions"}} {
		if r := call(t, reader, attempt[0], attempt[1], nil, map[string]string{"Idempotency-Key": "k"}); r.status != 403 {
			t.Fatalf("%s %s só com leitura: %d", attempt[0], attempt[1], r.status)
		}
	}
	importer := newRouter(e.svc, principalFor(fx, "ingestion.read", "ingestion.import"))
	if r := call(t, importer, "POST", path+"/commit", nil, map[string]string{"Idempotency-Key": "k"}); r.status != 403 {
		t.Fatalf("commit sem ingestion.commit: %d", r.status)
	}

	// Usuário de outra carteira: 404 em tudo, e a ingestão não aparece na lista dele.
	stranger := newRouter(e.svc, principalFor(other, allPermissions...))
	for _, attempt := range [][2]string{{"GET", path}, {"GET", path + "/preview"}, {"GET", path + "/staging"},
		{"POST", path + "/validate"}, {"POST", path + "/commit"}, {"POST", path + "/reprocess"}, {"DELETE", path}} {
		if r := call(t, stranger, attempt[0], attempt[1], nil, map[string]string{"Idempotency-Key": "k"}); r.status != 404 {
			t.Fatalf("%s %s de outra carteira: %d %s", attempt[0], attempt[1], r.status, r.raw)
		}
	}
	if r := call(t, stranger, "PUT", path+"/mapping", txMapping, nil); r.status != 404 {
		t.Fatalf("mapeamento de outra carteira: %d", r.status)
	}
	if r := call(t, stranger, "GET", "/ingestions?client_id="+fx.ClientID.String(), nil, nil); r.status != 200 || len(r.body["data"].([]any)) != 0 {
		t.Fatalf("listagem de outra carteira: %d %s", r.status, r.raw)
	}
	upload := uploadRequest(t, map[string]string{"company_id": fx.CompanyID.String(), "target": "transactions"},
		map[string][]byte{"a.csv": []byte(decimalCSV())}, []string{"a.csv"})
	if r := do(t, stranger, upload); r.status != 404 {
		t.Fatalf("upload para empresa de outra carteira: %d %s", r.status, r.raw)
	}
	e.expectStatus(fx, ing.ID, StatusStaged)
	e.expectCoreEmpty(fx.ClientID)
	e.expectCoreEmpty(other.ClientID)

	// BR-014 pela API: 422 com o código ocr_unconfirmed.
	if _, err := e.admin.Exec(ctxT(t), `UPDATE ingestions SET ocr_applied = true, ocr_confidence = 0.99 WHERE id = $1`, ing.ID); err != nil {
		t.Fatal(err)
	}
	owner := newRouter(e.svc, principalFor(fx, allPermissions...))
	refused := call(t, owner, "POST", path+"/commit", map[string]any{"confirm_ocr": false}, map[string]string{"Idempotency-Key": "ocr-1"})
	if refused.status != 422 || !strings.HasSuffix(refused.body["type"].(string), "/ocr_unconfirmed") {
		t.Fatalf("commit de OCR sem confirmação: %d %s", refused.status, refused.raw)
	}
	e.expectCoreEmpty(fx.ClientID)
	confirmed := call(t, owner, "POST", path+"/commit", map[string]any{"confirm_ocr": true}, map[string]string{"Idempotency-Key": "ocr-2"})
	if confirmed.status != 200 || confirmed.body["ingestion"].(map[string]any)["ocr_confirmed_at"] == nil ||
		confirmed.body["ingestion"].(map[string]any)["ocr_confidence"] != "0.9900" || confirmed.body["bank_statement_id"] == nil {
		t.Fatalf("commit de OCR confirmado: %d %s", confirmed.status, confirmed.raw)
	}
}
