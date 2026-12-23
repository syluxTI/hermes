package reports

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

var allPermissions = []string{"reports.read", "reports.export"}

// router monta as rotas com um principal fixo, no lugar do middleware de autenticação.
func (e *env) router(principal *identity.Principal) http.Handler {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/api/v1", func(c *gin.Context) {
		c.Set("request_id", "req-teste")
		c.Set("principal", principal)
	})
	NewHandler(e.service).Register(group)
	return engine
}

func restricted(userID uuid.UUID, permissions []string, clients ...uuid.UUID) *identity.Principal {
	return &identity.Principal{UserID: userID, Status: "active", Permissions: permissions, ClientIDs: clients}
}

func call(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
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
	req.Header.Set("User-Agent", "teste-hermes")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("resposta ilegível (%d): %s", rec.Code, rec.Body.String())
	}
	return out
}

func TestHTTPExportLifecycle(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	outsider := dbtest.NewFixture(t, e.admin)
	colleague := e.newUser("Colega da carteira")
	e.seedTx(fx, txSeed{Gross: "150.000000", Description: "Venda"})
	ctx := ctxT(t)

	author := e.router(restricted(fx.UserID, allPermissions, fx.ClientID))
	sameWallet := e.router(restricted(colleague, allPermissions, fx.ClientID))
	otherWallet := e.router(restricted(outsider.UserID, allPermissions, outsider.ClientID))
	readOnly := e.router(restricted(fx.UserID, []string{"reports.read"}, fx.ClientID))

	// Sem a permissão de exportar não se cria nem se baixa.
	if rec := call(t, readOnly, http.MethodPost, "/exports", map[string]any{"type": "transactions", "format": "csv"}); rec.Code != http.StatusForbidden {
		t.Fatalf("criação sem reports.export = %d", rec.Code)
	}

	// Validação: 422 com os campos.
	rec := call(t, author, http.MethodPost, "/exports", map[string]any{"type": "transactions", "format": "csv",
		"filters": map[string]any{"date_from": "ontem", "categoria": "x"}})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("pedido inválido = %d %s", rec.Code, rec.Body.String())
	}
	problem := decode[struct {
		Errors []struct{ Field, Code string } `json:"errors"`
	}](t, rec)
	if len(problem.Errors) != 2 {
		t.Fatalf("esperados dois erros de campo: %+v", problem.Errors)
	}
	if rec := call(t, author, http.MethodPost, "/exports", "{não é json"); rec.Code != http.StatusBadRequest {
		t.Fatalf("JSON inválido = %d", rec.Code)
	}

	rec = call(t, author, http.MethodPost, "/exports", `{"type":"transactions","format":"csv",
		"filters":{"client_id":"`+fx.ClientID.String()+`","min_amount":100.5,"direction":["inflow"]},"notes":"Fechamento"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("criação = %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"storage_key", "scope_client_ids", "scope_all"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("a resposta expõe %s: %s", forbidden, body)
		}
	}
	created := decode[Report](t, rec)
	if created.Status != StatusQueued || created.Filters["min_amount"] != "100.5" {
		t.Fatalf("relatório criado incorreto: %s", body)
	}
	path := "/exports/" + created.ID.String()

	// Ainda não está pronto: 409.
	if rec := call(t, author, http.MethodGet, path+"/download", nil); rec.Code != http.StatusConflict {
		t.Fatalf("download antes de pronto = %d", rec.Code)
	}

	if err := e.service.Generate(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	ready := decode[Report](t, call(t, author, http.MethodGet, path, nil))
	if ready.Status != StatusReady || !ready.DownloadAvailable || ready.RowCount == nil || *ready.RowCount != 1 {
		t.Fatalf("relatório deveria estar pronto com uma linha: %+v", ready)
	}
	if alias := call(t, author, http.MethodGet, "/reports/"+created.ID.String(), nil); alias.Code != http.StatusOK {
		t.Fatalf("GET /reports/{id} = %d", alias.Code)
	}

	// Download: cabeçalhos, conteúdo íntegro e registro de acesso.
	rec = call(t, author, http.MethodGet, path+"/download", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("download = %d %s", rec.Code, rec.Body.String())
	}
	sum := sha256.Sum256(rec.Body.Bytes())
	headers := rec.Header()
	if headers.Get("X-Checksum-SHA256") != hex.EncodeToString(sum[:]) || headers.Get("X-Checksum-SHA256") != *ready.ChecksumSHA256 {
		t.Fatalf("checksum do cabeçalho não confere com o conteúdo")
	}
	if headers.Get("Content-Type") != "text/csv; charset=utf-8" || headers.Get("Cache-Control") != "no-store" {
		t.Fatalf("cabeçalhos incorretos: %v", headers)
	}
	if headers.Get("Content-Length") != jsonInt(*ready.FileSize) || int64(rec.Body.Len()) != *ready.FileSize {
		t.Fatalf("Content-Length = %q; arquivo tem %d bytes", headers.Get("Content-Length"), *ready.FileSize)
	}
	disposition := headers.Get("Content-Disposition")
	if !strings.HasPrefix(disposition, `attachment; filename="hermes-transacoes-`) ||
		!strings.Contains(disposition, `.csv"; filename*=UTF-8''hermes-transacoes-`) {
		t.Fatalf("Content-Disposition = %q", disposition)
	}
	for _, r := range disposition {
		if r > 126 || r < 32 {
			t.Fatalf("Content-Disposition com caractere fora de ASCII: %q", disposition)
		}
	}
	if _, rows := parseCSV(t, rec.Body.Bytes()); len(rows) != 1 {
		t.Fatalf("arquivo baixado com %d linhas", len(rows))
	}
	var downloads int
	var requestID, agent *string
	err := e.admin.QueryRow(ctx, `
		SELECT count(*), max(request_id), max(user_agent) FROM activity_logs
		WHERE action = 'reports.downloaded' AND entity_id = $1 AND actor_user_id = $2 AND client_id = $3`,
		created.ID.String(), fx.UserID, fx.ClientID).Scan(&downloads, &requestID, &agent)
	if err != nil || downloads != 1 || deref(requestID) != "req-teste" || deref(agent) != "teste-hermes" {
		t.Fatalf("acesso à exportação não foi auditado: n=%d req=%v agente=%v err=%v", downloads, requestID, agent, err)
	}

	// Usuário de outra carteira: 404 em tudo, sem confirmar a existência, e nenhum acesso registrado.
	for _, probe := range []struct{ method, path string }{
		{http.MethodGet, path}, {http.MethodGet, path + "/download"}, {http.MethodGet, "/reports/" + created.ID.String()},
		{http.MethodDelete, "/reports/" + created.ID.String()},
	} {
		if rec := call(t, otherWallet, probe.method, probe.path, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s por outra carteira = %d", probe.method, probe.path, rec.Code)
		}
	}
	listed := decode[struct{ Data []Report }](t, call(t, otherWallet, http.MethodGet, "/reports", nil))
	for _, item := range listed.Data {
		if item.ID == created.ID {
			t.Fatalf("relatório de outra carteira apareceu no histórico")
		}
	}

	// Colega da mesma carteira vê e baixa (o relatório é do cliente), mas não exclui.
	if rec := call(t, sameWallet, http.MethodGet, path+"/download", nil); rec.Code != http.StatusOK {
		t.Fatalf("download por colega da carteira = %d", rec.Code)
	}
	if rec := call(t, sameWallet, http.MethodDelete, "/reports/"+created.ID.String(), nil); rec.Code != http.StatusForbidden {
		t.Fatalf("exclusão por quem não é o autor = %d", rec.Code)
	}

	// O autor exclui: 204, arquivo removido, download passa a 410.
	key := *e.reload(created.ID).storageKey
	if rec := call(t, author, http.MethodDelete, "/reports/"+created.ID.String(), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("exclusão pelo autor = %d %s", rec.Code, rec.Body.String())
	}
	if e.storage.exists(key) {
		t.Fatalf("arquivo do relatório excluído continua no storage")
	}
	if rec := call(t, author, http.MethodGet, path+"/download", nil); rec.Code != http.StatusGone {
		t.Fatalf("download de relatório excluído = %d", rec.Code)
	}
	if gone := decode[Report](t, call(t, author, http.MethodGet, path, nil)); gone.Status != StatusExpired || gone.DownloadAvailable {
		t.Fatalf("relatório excluído deveria constar como expirado: %+v", gone)
	}
	if rec := call(t, author, http.MethodDelete, "/reports/"+created.ID.String(), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("exclusão repetida deveria ser idempotente: %d", rec.Code)
	}
	// Gerar depois da exclusão não ressuscita o relatório.
	if err := e.service.Generate(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if e.reload(created.ID).Status != StatusExpired {
		t.Fatalf("relatório excluído foi regenerado")
	}
}

func jsonInt(value int64) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestHTTPReportHistory(t *testing.T) {
	e := newEnv(t)
	fx := dbtest.NewFixture(t, e.admin)
	colleague := e.newUser("Colega")
	ctx := ctxT(t)
	author := e.router(restricted(fx.UserID, allPermissions, fx.ClientID))

	scoped := map[string]any{"client_id": fx.ClientID.String()}
	var mine []uuid.UUID
	for i := 0; i < 3; i++ {
		report, _, err := e.service.Create(ctx, fx.Scope(), CreateRequest{Type: TypeTransactions, Format: FormatCSV, Filters: scoped}, RequestInfo{})
		if err != nil {
			t.Fatal(err)
		}
		mine = append(mine, report.ID)
	}
	colleagueScope := fx.Scope()
	colleagueScope.UserID = &colleague
	theirs, _, err := e.service.Create(ctx, colleagueScope, CreateRequest{Type: TypeFinancialMovements, Format: FormatXLSX, Filters: scoped}, RequestInfo{})
	if err != nil {
		t.Fatal(err)
	}
	// Relatório do colega sem filtro de cliente: só ele (ou um irrestrito) enxerga.
	private, _, err := e.service.Create(ctx, colleagueScope, CreateRequest{Type: TypeTransactions, Format: FormatCSV}, RequestInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.service.Generate(ctx, mine[0]); err != nil {
		t.Fatal(err)
	}

	type listing struct {
		Data []Report `json:"data"`
		Page struct {
			NextCursor string `json:"next_cursor"`
			HasMore    bool   `json:"has_more"`
		} `json:"page"`
	}
	ids := func(l listing) []uuid.UUID {
		out := make([]uuid.UUID, 0, len(l.Data))
		for _, item := range l.Data {
			out = append(out, item.ID)
		}
		return out
	}
	has := func(list []uuid.UUID, id uuid.UUID) bool {
		for _, item := range list {
			if item == id {
				return true
			}
		}
		return false
	}

	all := ids(decode[listing](t, call(t, author, http.MethodGet, "/reports?client_id="+fx.ClientID.String(), nil)))
	if len(all) != 4 || !has(all, theirs.ID) || all[0] != theirs.ID || all[3] != mine[0] {
		t.Fatalf("histórico do cliente deveria ter 4 relatórios, do mais recente ao mais antigo: %v", all)
	}
	everything := ids(decode[listing](t, call(t, author, http.MethodGet, "/reports?limit=200", nil)))
	if has(everything, private.ID) {
		t.Fatalf("relatório particular de outro usuário apareceu no histórico")
	}
	if rec := call(t, author, http.MethodGet, "/reports/"+private.ID.String(), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("relatório particular de outro usuário = %d", rec.Code)
	}

	onlyMine := ids(decode[listing](t, call(t, author, http.MethodGet, "/reports?mine=true", nil)))
	if len(onlyMine) != 3 || has(onlyMine, theirs.ID) {
		t.Fatalf("mine=true deveria trazer só os 3 do usuário: %v", onlyMine)
	}
	ready := ids(decode[listing](t, call(t, author, http.MethodGet, "/reports?mine=true&status=ready", nil)))
	if len(ready) != 1 || ready[0] != mine[0] {
		t.Fatalf("status=ready = %v", ready)
	}
	byType := ids(decode[listing](t, call(t, author, http.MethodGet,
		"/reports?report_type=financial_movements&format=xlsx&client_id="+fx.ClientID.String(), nil)))
	if len(byType) != 1 || byType[0] != theirs.ID {
		t.Fatalf("filtro por tipo e formato = %v", byType)
	}

	// Paginação por cursor: páginas disjuntas, na mesma ordem, sem repetir nem pular.
	var paged []uuid.UUID
	cursor := ""
	for page := 0; page < 5; page++ {
		l := decode[listing](t, call(t, author, http.MethodGet, "/reports?mine=true&limit=2&cursor="+cursor, nil))
		paged = append(paged, ids(l)...)
		if !l.Page.HasMore {
			break
		}
		cursor = l.Page.NextCursor
	}
	if len(paged) != 3 || paged[0] != onlyMine[0] || paged[1] != onlyMine[1] || paged[2] != onlyMine[2] {
		t.Fatalf("paginação = %v; esperado %v", paged, onlyMine)
	}

	empty := call(t, e.router(restricted(e.newUser("Sem relatórios"), allPermissions)), http.MethodGet, "/reports", nil)
	if !strings.Contains(empty.Body.String(), `"data":[]`) {
		t.Fatalf("histórico vazio deveria devolver data: [] e não null: %s", empty.Body.String())
	}
	for _, query := range []string{"status=pronto", "format=doc", "mine=sim", "client_id=x", "limit=0", "cursor=%25%25"} {
		if rec := call(t, author, http.MethodGet, "/reports?"+query, nil); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("consulta inválida %q = %d", query, rec.Code)
		}
	}
	_ = context.Background
}
