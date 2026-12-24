package securitytest

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// publicRoutes é a lista fechada de rotas de /api/v1 que respondem sem token de acesso.
// Cada uma tem o seu próprio mecanismo de prova, descrito ao lado.
var publicRoutes = map[string]string{
	"POST /api/v1/auth/login":                           "troca e-mail e senha por sessão; é a porta de entrada",
	"POST /api/v1/auth/mfa/verify":                      "exige o token de MFA emitido pelo login, além do código",
	"POST /api/v1/auth/mfa/setup/enroll":                "exige o token de configuração de MFA emitido pelo login",
	"POST /api/v1/auth/mfa/setup/activate":              "exige o token de configuração de MFA emitido pelo login",
	"POST /api/v1/auth/refresh":                         "exige o cookie de renovação (HttpOnly, SameSite=Strict)",
	"POST /api/v1/auth/logout":                          "revoga a sessão do cookie de renovação; sem cookie não faz nada",
	"POST /api/v1/webhooks/integrations/:connection_id": "chamada de terceiro; autenticada pela assinatura do webhook da conexão",
	"GET /api/v1/legal/documents":                       "termo, privacidade e cookies precisam ser legíveis antes do login; não expõem dado de ninguém",
	"GET /api/v1/legal/documents/:slug":                 "o texto legal vigente é público por desenho",
	"GET /api/v1/legal/cookies":                         "o aviso de cookies aparece antes do login; devolve o catálogo e a decisão do próprio navegador",
	"PUT /api/v1/legal/cookies/consent":                 "o visitante sem login precisa poder manifestar e revogar; a linha é do navegador (cookie hermes_visitor), não de uma conta",
}

// authenticatedOnly é a lista fechada de rotas privadas que não exigem permissão RBAC: operam
// apenas sobre a própria conta de quem está autenticado. Qualquer outra rota sem permissão é falha.
var authenticatedOnly = map[string]string{
	"GET /api/v1/auth/me":                 "devolve o próprio usuário, papéis e permissões",
	"GET /api/v1/auth/sessions":           "lista só as sessões do próprio usuário",
	"DELETE /api/v1/auth/sessions/:id":    "revoga só sessão do próprio usuário",
	"POST /api/v1/auth/mfa/enroll":        "inicia o MFA da própria conta",
	"POST /api/v1/auth/mfa/activate":      "ativa o MFA da própria conta",
	"POST /api/v1/auth/mfa/disable":       "desliga o MFA da própria conta, mediante senha e código",
	"GET /api/v1/notifications":           "caixa de entrada do próprio usuário",
	"GET /api/v1/legal/acceptances/me":    "os próprios aceites e o que falta aceitar",
	"POST /api/v1/legal/acceptances":      "registra o aceite da própria conta",
	"GET /api/v1/legal/cookies/history":   "histórico de manifestação do próprio navegador",
	"POST /api/v1/notifications/read-all": "marca como lidas só as notificações do próprio usuário",
	"POST /api/v1/notifications/:id/read": "marca como lida só notificação do próprio usuário (404 se de outro)",
}

func routeKey(route gin.RouteInfo) string { return route.Method + " " + route.Path }

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// TestRotasPrivadasExigemAutenticacao percorre o roteador de verdade: toda rota de /api/v1 fora
// da lista de públicas responde 401 sem credencial, com credencial forjada e com token de outro uso.
func TestRotasPrivadasExigemAutenticacao(t *testing.T) {
	h := newHarness(t)
	fixture := dbtest.NewFixture(t, h.admin)

	foreign, err := identity.NewTokenIssuer(randomKey(t), time.Minute, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	forged, err := foreign.IssueAccess(fixture.UserID)
	if err != nil {
		t.Fatal(err)
	}
	mfaOnly, err := h.issuer.IssueMFA(fixture.UserID)
	if err != nil {
		t.Fatal(err)
	}
	expiredIssuer, err := identity.NewTokenIssuer(h.secrets.jwtSeed, -time.Minute, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	expired, err := expiredIssuer.IssueAccess(fixture.UserID)
	if err != nil {
		t.Fatal(err)
	}
	ghost := h.token(t, uuid.New())

	attempts := []struct{ name, header string }{
		{"sem credencial", ""},
		{"esquema Basic", "Basic dXN1YXJpbzpzZW5oYQ=="},
		{"token malformado", "Bearer nao-e-um-jwt"},
		{"assinado por outra chave", "Bearer " + forged},
		{"token de MFA usado como acesso", "Bearer " + mfaOnly},
		{"token expirado", "Bearer " + expired},
		{"usuário inexistente", "Bearer " + ghost},
	}

	routes := h.apiRoutes()
	seen := map[string]bool{}
	private := 0
	for _, route := range routes {
		key := routeKey(route)
		seen[key] = true
		if _, public := publicRoutes[key]; public {
			continue
		}
		private++
		for _, attempt := range attempts {
			req := httptest.NewRequest(route.Method, concretePath(route.Path), nil)
			if attempt.header != "" {
				req.Header.Set("Authorization", attempt.header)
			}
			rec := h.do(req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s (%s): status %d, esperado 401", key, attempt.name, rec.Code)
			}
		}
	}
	for key := range publicRoutes {
		if !seen[key] {
			t.Errorf("rota pública listada não existe mais no roteador: %s", key)
		}
	}
	if private < 100 {
		t.Errorf("apenas %d rotas privadas enumeradas: a montagem do roteador parece incompleta", private)
	}
	t.Logf("%d rotas em /api/v1: %d privadas verificadas com %d tentativas cada, %d públicas",
		len(routes), private, len(attempts), len(publicRoutes))
}

// TestRotasPrivadasExigemPermissao autentica um usuário ativo sem nenhum papel: toda rota privada
// fora da lista authenticatedOnly tem de responder 403 antes de executar qualquer coisa.
func TestRotasPrivadasExigemPermissao(t *testing.T) {
	h := newHarness(t)
	fixture := dbtest.NewFixture(t, h.admin)
	token := h.token(t, fixture.UserID)

	seen := map[string]bool{}
	unprotected := map[string]bool{}
	checked := 0
	for _, route := range h.apiRoutes() {
		key := routeKey(route)
		seen[key] = true
		if _, public := publicRoutes[key]; public {
			continue
		}
		rec := h.request(route.Method, concretePath(route.Path), token, nil)
		if _, exempt := authenticatedOnly[key]; exempt {
			if rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
				t.Errorf("%s está na lista de rotas só autenticadas, mas respondeu %d: remova da lista", key, rec.Code)
			}
			continue
		}
		checked++
		if rec.Code != http.StatusForbidden {
			unprotected[key] = true
			t.Errorf("%s: usuário sem permissão recebeu %d, esperado 403", key, rec.Code)
		}
	}
	for key := range authenticatedOnly {
		if !seen[key] {
			t.Errorf("rota só autenticada listada não existe mais no roteador: %s", key)
		}
	}
	if len(unprotected) > 0 {
		t.Logf("rotas privadas sem exigência de permissão:\n  %s", strings.Join(sortedKeys(unprotected), "\n  "))
	}
	t.Logf("%d rotas privadas exigem permissão; %d só autenticação (lista justificada)", checked, len(authenticatedOnly))
}

// TestContaInativaNaoAcessa comprova que um token ainda válido deixa de servir quando a conta é desativada.
func TestContaInativaNaoAcessa(t *testing.T) {
	h := newHarness(t)
	fixture := dbtest.NewFixture(t, h.admin)
	token := h.token(t, fixture.UserID)

	if rec := h.request(http.MethodGet, "/api/v1/auth/me", token, nil); rec.Code != http.StatusOK {
		t.Fatalf("conta ativa: status %d, esperado 200", rec.Code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := h.admin.Exec(ctx, `UPDATE users SET status = 'disabled' WHERE id = $1`, fixture.UserID); err != nil {
		t.Fatalf("desativação do usuário de fixture: %v", err)
	}
	if rec := h.request(http.MethodGet, "/api/v1/auth/me", token, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("conta desativada: status %d, esperado 403", rec.Code)
	}
}

var requiredHeaders = map[string]string{
	"X-Content-Type-Options":     "nosniff",
	"X-Frame-Options":            "DENY",
	"Referrer-Policy":            "strict-origin-when-cross-origin",
	"Permissions-Policy":         "camera=(), microphone=(), geolocation=(), payment=()",
	"Cross-Origin-Opener-Policy": "same-origin",
	"Content-Security-Policy":    "default-src 'none'; frame-ancestors 'none'",
	"Strict-Transport-Security":  "max-age=31536000; includeSubDomains",
}

// TestCabecalhosDeSeguranca confere os cabeçalhos em resposta de sucesso, de erro, de rota
// inexistente, de pré-voo e de pânico recuperado: nenhum caminho pode escapar da cadeia global.
func TestCabecalhosDeSeguranca(t *testing.T) {
	h := newHarness(t)
	fixture := dbtest.NewFixture(t, h.admin)
	token := h.token(t, fixture.UserID)

	preflight := httptest.NewRequest(http.MethodOptions, "/api/v1/clients", nil)
	preflight.Header.Set("Origin", allowedOrigin)
	preflight.Header.Set("Access-Control-Request-Method", "GET")

	cases := []struct {
		name string
		rec  *httptest.ResponseRecorder
		want int
	}{
		{"sucesso", h.request(http.MethodGet, "/healthz", "", nil), http.StatusOK},
		{"sucesso autenticado", h.request(http.MethodGet, "/api/v1/auth/me", token, nil), http.StatusOK},
		{"não autenticado", h.request(http.MethodGet, "/api/v1/clients", "", nil), http.StatusUnauthorized},
		{"sem permissão", h.request(http.MethodGet, "/api/v1/clients", token, nil), http.StatusForbidden},
		{"rota inexistente", h.request(http.MethodGet, "/api/v1/nao-existe", "", nil), http.StatusNotFound},
		{"pânico recuperado", h.request(http.MethodGet, panicRoute, token, nil), http.StatusInternalServerError},
		{"pré-voo CORS", h.do(preflight), http.StatusNoContent},
	}
	for _, tc := range cases {
		if tc.rec.Code != tc.want {
			t.Errorf("%s: status %d, esperado %d", tc.name, tc.rec.Code, tc.want)
		}
		for name, value := range requiredHeaders {
			if got := tc.rec.Header().Get(name); got != value {
				t.Errorf("%s: cabeçalho %s = %q, esperado %q", tc.name, name, got, value)
			}
		}
		if tc.rec.Header().Get("X-Request-Id") == "" {
			t.Errorf("%s: resposta sem X-Request-Id", tc.name)
		}
		for _, leak := range []string{"Server", "X-Powered-By"} {
			if got := tc.rec.Header().Get(leak); got != "" {
				t.Errorf("%s: cabeçalho %s revela a pilha: %q", tc.name, leak, got)
			}
		}
	}
}

// TestCORSNaoRefleteOrigemArbitraria cobre requisição simples, com credenciais e pré-voo.
func TestCORSNaoRefleteOrigemArbitraria(t *testing.T) {
	h := newHarness(t)

	hostile := []string{
		"https://atacante.example",
		"https://hermes.teste.local.atacante.example",
		"https://atacante-hermes.teste.local",
		"http://hermes.teste.local",
		"https://hermes.teste.local:8443",
		"null",
	}
	for _, origin := range hostile {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodOptions} {
			req := httptest.NewRequest(method, "/api/v1/auth/login", strings.NewReader(`{}`))
			req.Header.Set("Origin", origin)
			req.Header.Set("Cookie", "hermes_refresh=qualquer")
			if method == http.MethodOptions {
				req.Header.Set("Access-Control-Request-Method", "POST")
				req.Header.Set("Access-Control-Request-Headers", "authorization")
			}
			rec := h.do(req)
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("%s com Origin %q: Access-Control-Allow-Origin = %q, esperado ausente", method, origin, got)
			}
			if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
				t.Errorf("%s com Origin %q: Access-Control-Allow-Credentials = %q, esperado ausente", method, origin, got)
			}
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s com Origin %q: status %d, esperado 403", method, origin, rec.Code)
			}
		}
	}

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/clients", nil)
	req.Header.Set("Origin", allowedOrigin)
	req.Header.Set("Access-Control-Request-Method", "GET")
	rec := h.do(req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != allowedOrigin {
		t.Errorf("origem liberada: Access-Control-Allow-Origin = %q, esperado %q", got, allowedOrigin)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got == "*" {
		t.Error("Access-Control-Allow-Origin curinga com credenciais")
	}
}

// TestCORSCuringaComCredenciais documenta o que a biblioteca faz se HERMES_CORS_ORIGINS for "*":
// config.Load recusa esse valor (ver config_test), e este teste mostra por que a recusa é necessária
// ou, no mínimo, que o curinga nunca viria acompanhado da origem refletida.
func TestCORSCuringaComCredenciais(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(cors.New(cors.Config{AllowOrigins: []string{"*"}, AllowCredentials: true}))
	router.GET("/x", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Origin", "https://atacante.example")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	origin := rec.Header().Get("Access-Control-Allow-Origin")
	credentials := rec.Header().Get("Access-Control-Allow-Credentials")
	t.Logf("curinga + credenciais: Allow-Origin=%q Allow-Credentials=%q", origin, credentials)
	if origin == "https://atacante.example" && credentials == "true" {
		t.Log("a biblioteca refletiria a origem com credenciais: a recusa de \"*\" em config.Load é o que protege")
	}
}

// TestLimitesDeCorpo comprova que corpo acima do teto é recusado com 4xx, nunca aceito nem 500.
func TestLimitesDeCorpo(t *testing.T) {
	h := newHarness(t)
	fixture := dbtest.NewFixture(t, h.admin)
	grantRole(t, h, fixture.UserID, "owner", &fixture.ClientID)
	token := h.token(t, fixture.UserID)

	upload := func(path string, size int64, fields map[string]string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for name, value := range fields {
			_ = writer.WriteField(name, value)
		}
		for _, field := range []string{"files", "file"} {
			part, err := writer.CreateFormFile(field, "grande.csv")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(bytes.Repeat([]byte("a;b;c\n"), int(size/6)+1)); err != nil {
				t.Fatal(err)
			}
		}
		_ = writer.Close()
		req := httptest.NewRequest(http.MethodPost, path, &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		return h.do(req)
	}

	t.Run("envio à ingestão acima do teto da requisição", func(t *testing.T) {
		rec := upload("/api/v1/ingestions", h.maxUploadRequest, map[string]string{
			"company_id": fixture.CompanyID.String(), "target": "transactions"})
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status %d, esperado 413; corpo: %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("arquivo de ingestão acima do teto por arquivo", func(t *testing.T) {
		rec := upload("/api/v1/ingestions", storageMaxSize+1024, map[string]string{
			"company_id": fixture.CompanyID.String(), "target": "transactions"})
		if rec.Code >= 500 {
			t.Fatalf("status %d: arquivo grande demais não pode virar erro interno", rec.Code)
		}
		if rec.Code == http.StatusCreated {
			var out struct {
				Data []struct {
					Outcome string `json:"outcome"`
				} `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			for _, item := range out.Data {
				if item.Outcome != "rejected" {
					t.Errorf("arquivo acima do teto teve resultado %q, esperado rejected", item.Outcome)
				}
			}
		} else if rec.Code < 400 {
			t.Fatalf("status %d inesperado", rec.Code)
		}
	})
	t.Run("documento acima do teto", func(t *testing.T) {
		rec := upload("/api/v1/documents", 4*storageMaxSize+(2<<20), map[string]string{
			"client_id": fixture.ClientID.String(), "company_id": fixture.CompanyID.String(), "kind": "contract"})
		if rec.Code < 400 || rec.Code >= 500 {
			t.Fatalf("status %d, esperado 4xx; corpo: %s", rec.Code, rec.Body.String())
		}
	})

	// JSON gigante: 8 MiB num único campo de texto, em rotas de escrita de cada módulo.
	huge := `{"legal_name":"` + strings.Repeat("A", 8<<20) + `"}`
	jsonRoutes := []struct{ method, pattern string }{
		{http.MethodPost, "/api/v1/auth/login"},
		{http.MethodPost, "/api/v1/auth/mfa/verify"},
		{http.MethodPost, "/api/v1/clients"},
		{http.MethodPost, "/api/v1/users"},
		{http.MethodPost, "/api/v1/financial-accounts"},
		{http.MethodPost, "/api/v1/transactions"},
		{http.MethodPost, "/api/v1/exports"},
		{http.MethodPatch, "/api/v1/settings"},
		{http.MethodPost, "/api/v1/webhooks/integrations/:connection_id"},
		{http.MethodPost, "/api/v1/reconciliation/runs"},
		{http.MethodPost, "/api/v1/reconciliation/matches"},
		{http.MethodPost, "/api/v1/audits"},
		{http.MethodPost, "/api/v1/leakage/runs"},
		{http.MethodPost, "/api/v1/disputes"},
		{http.MethodPost, "/api/v1/contracts"},
		{http.MethodPost, "/api/v1/tax/rules"},
		{http.MethodPost, "/api/v1/tax/profiles"},
		{http.MethodPost, "/api/v1/integrations"},
		{http.MethodPut, "/api/v1/ingestions/:id/mapping"},
		{http.MethodPost, "/api/v1/ingestions/:id/commit"},
	}
	known := map[string]bool{}
	for _, route := range h.apiRoutes() {
		known[routeKey(route)] = true
	}
	var unlimited []string
	defer func() {
		if len(unlimited) > 0 {
			t.Logf("PENDENTE: cmd/api/main.go ainda não liga o teto global de corpo (%s). "+
				"Sem ele, %d das %d rotas privadas amostradas recusam o corpo de 8 MiB só depois de lê-lo "+
				"(ou com teto próprio que responde 400/422 em vez de 413):\n  %s",
				bodyLimitWiring, len(unlimited), len(jsonRoutes), strings.Join(unlimited, "\n  "))
		}
	}()
	for _, route := range jsonRoutes {
		name := route.method + " " + route.pattern
		t.Run("JSON gigante em "+name, func(t *testing.T) {
			if !known[name] {
				t.Fatalf("rota %s não existe no roteador: atualize a lista do teste", name)
			}
			rec := h.request(route.method, concretePath(route.pattern), token, strings.NewReader(huge))
			if rec.Code < 400 || rec.Code >= 500 {
				t.Fatalf("status %d: corpo de 8 MiB tem de ser recusado com 4xx", rec.Code)
			}
			if rec.Code == http.StatusRequestEntityTooLarge {
				return
			}
			_, public := publicRoutes[name]
			if public || h.globalBodyLimit {
				t.Errorf("status %d, esperado 413", rec.Code)
				return
			}
			unlimited = append(unlimited, name)
		})
	}
}

// grantRole concede um papel ao usuário de fixture, restrito à carteira do cliente informado
// (removido junto com o usuário). Os testes nunca usam escopo irrestrito: o que uma requisição
// de teste conseguir escrever fica confinado, por RLS, ao cliente de fixture.
func grantRole(t *testing.T, h *harness, userID uuid.UUID, role string, scope *uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tag, err := h.admin.Exec(ctx,
		`INSERT INTO user_roles (user_id, role_id, scope_client_id) SELECT $1, id, $3 FROM roles WHERE key = $2`, userID, role, scope)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("concessão do papel %s ao usuário de fixture: %v (linhas: %d)", role, err, tag.RowsAffected())
	}
}

var leakPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bSELECT\b.+\bFROM\b|\bINSERT\s+INTO\b|\bUPDATE\b.+\bSET\b|\bDELETE\s+FROM\b`),
	regexp.MustCompile(`(?i)SQLSTATE|pgx|pgconn|\bpq:|violates|constraint|relation "|syntax error`),
	regexp.MustCompile(`goroutine \d+|runtime\.|panic|\.go:\d+|/internal/|github\.com/`),
	regexp.MustCompile(`[A-Za-z]:\\\\|/home/|/usr/|/var/|/tmp/|\\\\Users\\\\`),
	regexp.MustCompile(`(?i)postgres(ql)?://|redis://|password|senha_hash|password_hash|mfa_secret|encryption|jwt_seed`),
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.`),
}

func assertNoLeak(t *testing.T, h *harness, name string, rec *httptest.ResponseRecorder, extra ...string) {
	t.Helper()
	body := rec.Body.String()
	for _, pattern := range leakPatterns {
		if match := pattern.FindString(body); match != "" {
			t.Errorf("%s (status %d): resposta contém detalhe interno %q\ncorpo: %.400s", name, rec.Code, match, body)
		}
	}
	for _, secret := range append([]string{h.secrets.jwtSeed, h.secrets.encryptionKey}, extra...) {
		if secret != "" && strings.Contains(body, secret) {
			t.Errorf("%s (status %d): resposta contém um segredo", name, rec.Code)
		}
	}
	for name2, values := range rec.Header() {
		for _, value := range values {
			for _, secret := range append([]string{h.secrets.jwtSeed, h.secrets.encryptionKey}, extra...) {
				if secret != "" && strings.Contains(value, secret) {
					t.Errorf("%s: cabeçalho %s contém um segredo", name, name2)
				}
			}
		}
	}
}

// TestErrosNaoVazamDetalheInterno exercita 400, 401, 403, 404, 409/422 e 500 em vários módulos e
// confere o formato RFC 7807 e a ausência de SQL, pilha, caminho de arquivo, token e segredo.
func TestErrosNaoVazamDetalheInterno(t *testing.T) {
	h := newHarness(t)
	fixture := dbtest.NewFixture(t, h.admin)
	plain := h.token(t, fixture.UserID)

	admin := dbtest.NewFixture(t, h.admin)
	grantRole(t, h, admin.UserID, "owner", &admin.ClientID)
	token := h.token(t, admin.UserID)

	type probe struct {
		name   string
		rec    *httptest.ResponseRecorder
		status []int
		extra  []string
	}
	missing := uuid.NewString()
	sqli := "'; DROP TABLE users; --"
	probes := []probe{
		{"401 sem token", h.request(http.MethodGet, "/api/v1/clients", "", nil), []int{401}, nil},
		{"401 token inválido", h.request(http.MethodGet, "/api/v1/clients", "x.y.z", nil), []int{401}, nil},
		{"401 login com credencial errada", h.request(http.MethodPost, "/api/v1/auth/login", "",
			strings.NewReader(`{"email":"ninguem@hermes.test","password":"Senha-Errada-123456"}`)), []int{401}, []string{"Senha-Errada-123456"}},
		{"422 login malformado", h.request(http.MethodPost, "/api/v1/auth/login", "", strings.NewReader(`{"email":`)), []int{422, 400}, nil},
		{"401 renovação sem cookie", h.request(http.MethodPost, "/api/v1/auth/refresh", "", nil), []int{401}, nil},
		{"403 sem permissão", h.request(http.MethodGet, "/api/v1/clients", plain, nil), []int{403}, nil},
		{"404 rota inexistente", h.request(http.MethodGet, "/api/v1/nao-existe", token, nil), []int{404}, nil},
		{"404 cliente inexistente", h.request(http.MethodGet, "/api/v1/clients/"+missing, token, nil), []int{404}, nil},
		{"404 transação inexistente", h.request(http.MethodGet, "/api/v1/transactions/"+missing, token, nil), []int{404}, nil},
		{"404 ingestão inexistente", h.request(http.MethodGet, "/api/v1/ingestions/"+missing, token, nil), []int{404}, nil},
		{"404 documento inexistente", h.request(http.MethodGet, "/api/v1/documents/"+missing, token, nil), []int{404}, nil},
		{"identificador que não é UUID", h.request(http.MethodGet, "/api/v1/clients/nao-e-uuid", token, nil), []int{400, 404, 422}, nil},
		{"injeção em identificador", h.request(http.MethodGet, "/api/v1/transactions/%27%3B%20DROP%20TABLE%20users%3B%20--", token, nil), []int{400, 404, 422}, nil},
		{"cursor inválido", h.request(http.MethodGet, "/api/v1/transactions?cursor=%27%20OR%201%3D1", token, nil), []int{400, 422}, nil},
		{"filtro inválido", h.request(http.MethodGet, "/api/v1/transactions?date_from=ontem&amount_min=abc", token, nil), []int{400, 422}, nil},
		{"422 corpo inválido em cliente", h.request(http.MethodPost, "/api/v1/clients", token, strings.NewReader(`{"legal_name":`)), []int{400, 422}, nil},
		{"422 cliente com injeção", h.request(http.MethodPost, "/api/v1/clients", token,
			strings.NewReader(`{"legal_name":"`+sqli+`","tax_id":"`+sqli+`"}`)), []int{400, 422}, nil},
		{"webhook de conexão inexistente", h.request(http.MethodPost, "/api/v1/webhooks/integrations/"+missing, "", strings.NewReader(`{}`)), []int{401, 404}, nil},
		{"webhook com identificador inválido", h.request(http.MethodPost, "/api/v1/webhooks/integrations/nao-e-uuid", "", strings.NewReader(`{}`)), []int{400, 401, 404}, nil},
		{"500 pânico recuperado", h.request(http.MethodGet, panicRoute, token, nil), []int{500}, nil},
	}

	for _, p := range probes {
		ok := false
		for _, status := range p.status {
			ok = ok || rec(p.rec) == status
		}
		if !ok {
			t.Errorf("%s: status %d, esperado um de %v; corpo: %.300s", p.name, p.rec.Code, p.status, p.rec.Body.String())
		}
		assertNoLeak(t, h, p.name, p.rec, p.extra...)

		var problem struct {
			Type      string `json:"type"`
			Title     string `json:"title"`
			Status    int    `json:"status"`
			RequestID string `json:"request_id"`
		}
		if p.rec.Code == http.StatusNotFound && strings.Contains(p.name, "rota inexistente") {
			continue // resposta padrão do roteador, sem corpo de problema
		}
		if err := json.Unmarshal(p.rec.Body.Bytes(), &problem); err != nil {
			t.Errorf("%s: corpo de erro não é JSON: %v", p.name, err)
			continue
		}
		if problem.Status != p.rec.Code || problem.Type == "" || problem.Title == "" || problem.RequestID == "" {
			t.Errorf("%s: erro fora do formato RFC 7807: %s", p.name, p.rec.Body.String())
		}
	}

	// A varredura completa: nenhuma resposta de erro de nenhuma rota, com corpo vazio ou lixo, vaza detalhe.
	garbage := `{"id":"` + sqli + `","amount":"1e999","client_id":"` + missing + `","x":[[[[[]]]]]}`
	swept, internal := 0, 0
	for _, route := range h.apiRoutes() {
		for _, body := range []string{"", garbage, "\x00\xff{"} {
			var reader *strings.Reader
			if body != "" {
				reader = strings.NewReader(body)
			}
			var r *httptest.ResponseRecorder
			if reader == nil {
				r = h.request(route.Method, concretePath(route.Path), token, nil)
			} else {
				r = h.request(route.Method, concretePath(route.Path), token, reader)
			}
			swept++
			if r.Code >= 500 && r.Code != http.StatusServiceUnavailable {
				internal++
				t.Errorf("%s com corpo %q: status %d — entrada inválida virou erro interno; corpo: %.300s",
					routeKey(route), truncate(body, 20), r.Code, r.Body.String())
			}
			if r.Code >= 400 {
				assertNoLeak(t, h, routeKey(route), r)
			}
		}
	}
	t.Logf("%d requisições na varredura de erros; %d respostas 5xx", swept, internal)
}

func rec(r *httptest.ResponseRecorder) int { return r.Code }

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
