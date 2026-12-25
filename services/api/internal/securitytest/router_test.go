// Package securitytest reúne os testes transversais de segurança da API: autenticação e permissão
// em toda rota, cabeçalhos, CORS, limites de corpo, erros sem detalhe interno e RLS por catálogo.
//
// O roteador é montado aqui do mesmo jeito que em cmd/api/main.go (que não exporta a montagem);
// TestMontagemAcompanhaMain falha quando o main.go passa a registrar algo que este espelho não monta.
package securitytest

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/accounts"
	"github.com/sylux/hermes/services/api/internal/ai"
	"github.com/sylux/hermes/services/api/internal/audits"
	"github.com/sylux/hermes/services/api/internal/contracts"
	"github.com/sylux/hermes/services/api/internal/dashboard"
	"github.com/sylux/hermes/services/api/internal/disputes"
	"github.com/sylux/hermes/services/api/internal/documents"
	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/ingestion"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/ingestion/pdfocr"
	"github.com/sylux/hermes/services/api/internal/integrations"
	"github.com/sylux/hermes/services/api/internal/leakage"
	"github.com/sylux/hermes/services/api/internal/ledger"
	"github.com/sylux/hermes/services/api/internal/legal"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/redisx"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
	"github.com/sylux/hermes/services/api/internal/reconciliation"
	"github.com/sylux/hermes/services/api/internal/reports"
	"github.com/sylux/hermes/services/api/internal/tax"
	"github.com/sylux/hermes/services/api/internal/tenancy"
)

const (
	mainSource = "../../cmd/api/main.go"

	// Origem liberada no espelho; qualquer outra tem de ser recusada pelo CORS.
	allowedOrigin = "https://hermes.teste.local"

	// Teto de arquivo do espelho: pequeno para que o teste de upload acima do limite seja barato.
	storageMaxSize = 64 << 10

	// Rota que só existe no espelho, para exercitar a recuperação de pânico (500).
	panicRoute = "/api/v1/__teste/panico"
)

// Segredos de uso único do espelho. Nenhum valor real de configuração entra nos testes;
// eles servem também de isca: nenhuma resposta pode trazê-los.
type secrets struct {
	jwtSeed       string
	encryptionKey string
}

type harness struct {
	router   *gin.Engine
	database *db.DB
	admin    *pgxpool.Pool
	issuer   *identity.TokenIssuer
	secrets  secrets
	// maxUploadRequest é o teto do corpo de um envio de arquivos à ingestão, como no main.go.
	maxUploadRequest int64
	// globalBodyLimit diz se o main.go já liga httpx.BodyLimit na cadeia global (e o espelho também).
	globalBodyLimit bool
}

// bodyLimitWiring é a linha que liga o teto global de corpo no main.go. Enquanto ela não existir
// lá, o espelho também não a monta: os testes mostram o que a API realmente faz.
const bodyLimitWiring = `router.Use(httpx.BodyLimit(maxJSONBody, int64(ingestion.MaxUploadFiles)*cfg.StorageMaxSize+1<<20))`

// maxJSONBody é o teto proposto para corpo que não é envio de arquivo (o maior corpo JSON legítimo
// hoje é o mapeamento de ingestão e o webhook de integração, ambos limitados a 1 MiB).
const maxJSONBody = 1 << 20

func mainHasBodyLimit(t *testing.T) bool {
	t.Helper()
	source, err := os.ReadFile(mainSource)
	if err != nil {
		t.Fatalf("leitura de %s: %v", mainSource, err)
	}
	return strings.Contains(string(source), "httpx.BodyLimit(")
}

// registrations é, na ordem, o que o espelho registra. É comparado com o main.go.
var registrations = []string{
	"identityHandler.RegisterPublic(v1)",
	"integrationsHandler.RegisterPublic(v1)",
	"legalHandler.RegisterPublic(v1)",
	"legalHandler.RegisterPrivate(private)",
	"identityHandler.RegisterPrivate(private)",
	"clientHandler.Register(private)",
	"accountHandler.Register(private)",
	"ledgerHandler.Register(private)",
	"reportHandler.Register(private)",
	"dashboardHandler.Register(private)",
	"opsHandler.Register(private)",
	"ingestionHandler.Register(private)",
	"documentHandler.Register(private)",
	"contractHandler.Register(private)",
	"taxHandler.Register(private)",
	"reconciliationHandler.Register(private)",
	"integrationsHandler.Register(private)",
	"audits.NewHandler(auditsService).Register(private)",
	"disputes.NewHandler(disputesService).Register(private)",
	"leakage.NewHandler(leakageService).Register(private)",
	"ai.NewHandler(aiService).Register(private)",
}

func randomKey(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("geração de chave de teste falhou: %v", err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	gin.SetMode(gin.TestMode)

	database := dbtest.App(t)
	admin := dbtest.Admin(t)

	redisURL := os.Getenv("HERMES_REDIS_URL")
	if redisURL == "" {
		t.Skip("HERMES_REDIS_URL não definida: teste com Redis ignorado")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cache, err := redisx.Open(ctx, redisURL)
	if err != nil {
		t.Fatalf("Redis de teste indisponível: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sec := secrets{jwtSeed: randomKey(t), encryptionKey: randomKey(t)}

	cipher, err := crypto.NewCipher(sec.encryptionKey)
	if err != nil {
		t.Fatalf("cifra de teste: %v", err)
	}
	issuer, err := identity.NewTokenIssuer(sec.jwtSeed, 15*time.Minute, 5*time.Minute)
	if err != nil {
		t.Fatalf("emissor de token de teste: %v", err)
	}

	// Daqui em diante, a mesma sequência de cmd/api/main.go.
	identityRepo := identity.NewRepository(database.Pool())
	identityService := identity.NewService(identityRepo, issuer, cipher, 24*time.Hour)
	identityHandler := identity.NewHandler(identityService, identity.HandlerOptions{
		RefreshTTL:  24 * time.Hour,
		LoginLimit:  1000,
		LoginWindow: time.Minute,
		RedisClient: cache,
	})
	clientHandler := tenancy.NewHandler(tenancy.NewRepository(database))

	root := t.TempDir()
	store, err := storage.New(root, storageMaxSize)
	if err != nil {
		t.Fatalf("armazenamento temporário: %v", err)
	}
	queue := jobs.NewQueue(database, cache.Raw(), logger)

	settings := ops.NewSettings(database)
	opsHandler := ops.NewHandler(ops.NewRepository(database), settings)
	opsHandler.SetWaker(queue)
	accountHandler := accounts.NewHandler(accounts.NewRepository(database), cipher)
	ledgerHandler := ledger.NewHandler(ledger.NewRepository(database))
	reportService := reports.NewService(reports.NewRepository(database), store, queue)
	reportHandler := reports.NewHandler(reportService)
	dashboardHandler := dashboard.NewHandler(dashboard.NewRepository(database))

	ingestionParser := parsers.New(pdfocr.NewPDF(pdfocr.NewTesseract(pdfocr.TesseractOptions{}), pdfocr.Options{}))
	ingestionService := ingestion.NewService(ingestion.NewRepository(database), store, queue, ingestionParser, settings)
	ingestionHandler := ingestion.NewHandler(ingestionService)
	maxUploadRequest := int64(ingestion.MaxUploadFiles)*storageMaxSize + 1<<20
	ingestionHandler.SetMaxRequestBytes(maxUploadRequest)

	documentStore, err := storage.New(filepath.Join(root, "documents"), storageMaxSize)
	if err != nil {
		t.Fatalf("armazenamento temporário de documentos: %v", err)
	}
	documentService := documents.NewService(
		documents.NewRepository(database, documents.RetentionPolicy{FiscalYears: 5, ContractYears: 10}),
		documentStore, queue, ingestionParser)
	taxService := tax.NewService(tax.NewRepository(database))
	documentHandler := documents.NewHandler(documentService, storageMaxSize)
	contractHandler := contracts.NewHandler(contracts.NewService(database))
	taxHandler := tax.NewHandler(taxService)
	reconciliationService := reconciliation.NewService(reconciliation.NewRepository(database), settings, queue)
	reconciliationHandler := reconciliation.NewHandler(reconciliationService)
	integrationsService := integrations.NewService(database, cipher, queue, integrations.DefaultRegistry(), settings, logger)
	integrationsHandler := integrations.NewHandler(integrationsService, logger)
	auditsService := audits.NewService(database, settings, queue)
	leakageService := leakage.NewService(database, settings, queue)
	disputesService := disputes.NewService(database)
	legalService := legal.NewService(database, 720*time.Hour, logger)
	if err := legalService.EnsureSeeded(context.Background()); err != nil {
		t.Fatalf("semeadura dos documentos legais: %v", err)
	}
	legalHandler := legal.NewHandler(legalService, legal.Options{})

	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatalf("proxies confiáveis: %v", err)
	}
	router.Use(httpx.RequestIDMiddleware(), httpx.Recovery(logger), httpx.Logger(logger), httpx.SecurityHeaders())
	router.Use(cors.New(cors.Config{
		AllowOrigins:     []string{allowedOrigin},
		AllowMethods:     []string{"GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization", "X-Request-Id", "Idempotency-Key"},
		ExposeHeaders:    []string{"X-Request-Id", "X-RateLimit-Remaining"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))
	globalBodyLimit := mainHasBodyLimit(t)
	if globalBodyLimit {
		router.Use(httpx.BodyLimit(maxJSONBody, maxUploadRequest))
	}

	router.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	v1 := router.Group("/api/v1")
	identityHandler.RegisterPublic(v1)
	integrationsHandler.RegisterPublic(v1)
	legalHandler.RegisterPublic(v1)

	private := v1.Group("")
	private.Use(identity.Authenticate(identityService))
	legalHandler.RegisterPrivate(private)
	identityHandler.RegisterPrivate(private)
	clientHandler.Register(private)
	accountHandler.Register(private)
	ledgerHandler.Register(private)
	reportHandler.Register(private)
	dashboardHandler.Register(private)
	opsHandler.Register(private)
	ingestionHandler.Register(private)
	documentHandler.Register(private)
	contractHandler.Register(private)
	taxHandler.Register(private)
	reconciliationHandler.Register(private)
	integrationsHandler.Register(private)
	audits.NewHandler(auditsService).Register(private)
	disputes.NewHandler(disputesService).Register(private)
	leakage.NewHandler(leakageService).Register(private)
	aiService := ai.NewService(database, settings, queue, nil, ai.Options{Documents: documentService, Reconciliation: reconciliationService})
	ai.NewHandler(aiService).Register(private)

	// Só no espelho: um handler que entra em pânico com texto sensível, atrás da autenticação.
	private.GET(strings.TrimPrefix(panicRoute, "/api/v1"), func(c *gin.Context) {
		panic("pq: falha em SELECT * FROM users; chave=" + sec.encryptionKey + " em C:\\hermes\\services\\api\\main.go")
	})

	return &harness{
		router:           router,
		database:         database,
		admin:            admin,
		issuer:           issuer,
		secrets:          sec,
		maxUploadRequest: maxUploadRequest,
		globalBodyLimit:  globalBodyLimit,
	}
}

// token emite um token de acesso para o usuário informado, com o emissor do espelho.
func (h *harness) token(t *testing.T, userID uuid.UUID) string {
	t.Helper()
	token, err := h.issuer.IssueAccess(userID)
	if err != nil {
		t.Fatalf("emissão de token de teste: %v", err)
	}
	return token
}

func (h *harness) do(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h *harness) request(method, path, token string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return h.do(req)
}

var pathParam = regexp.MustCompile(`[:*][^/]+`)

// concretePath troca cada parâmetro de rota por um UUID que não existe.
func concretePath(pattern string) string {
	return pathParam.ReplaceAllStringFunc(pattern, func(string) string { return uuid.NewString() })
}

// apiRoutes devolve as rotas de /api/v1 registradas, exceto a rota de pânico do espelho.
func (h *harness) apiRoutes() []gin.RouteInfo {
	var routes []gin.RouteInfo
	for _, route := range h.router.Routes() {
		if !strings.HasPrefix(route.Path, "/api/v1") || route.Path == panicRoute {
			continue
		}
		routes = append(routes, route)
	}
	return routes
}

var registrationCall = regexp.MustCompile(`(?m)^\s*(\S.*\.Register(?:Public|Private)?\((?:v1|private)\))\s*$`)

// TestMontagemAcompanhaMain compara o que o main.go registra com o que este pacote monta.
// Sem isso, uma rota nova ficaria fora de todos os testes de segurança sem ninguém perceber.
func TestMontagemAcompanhaMain(t *testing.T) {
	source, err := os.ReadFile(mainSource)
	if err != nil {
		t.Fatalf("leitura de %s: %v", mainSource, err)
	}
	text := strings.ReplaceAll(string(source), "\r\n", "\n")

	var found []string
	for _, match := range registrationCall.FindAllStringSubmatch(text, -1) {
		found = append(found, match[1])
	}
	if strings.Join(found, "\n") != strings.Join(registrations, "\n") {
		t.Fatalf("cmd/api/main.go registra handlers diferentes dos montados em securitytest.\n"+
			"main.go:\n  %s\nsecuritytest:\n  %s\n"+
			"Atualize newHarness e a lista registrations para que a rota nova entre nos testes de segurança.",
			strings.Join(found, "\n  "), strings.Join(registrations, "\n  "))
	}

	// A cadeia global e a política de CORS precisam ser as mesmas que os testes exercitam.
	for _, fragment := range []string{
		`router.Use(httpx.RequestIDMiddleware(), httpx.Recovery(logger), httpx.Logger(logger), httpx.SecurityHeaders())`,
		`AllowOrigins:     cfg.CORSOrigins,`,
		`AllowMethods:     []string{"GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS"},`,
		`AllowHeaders:     []string{"Origin", "Content-Type", "Authorization", "X-Request-Id", "Idempotency-Key"},`,
		`AllowCredentials: true,`,
		`private.Use(identity.Authenticate(identityService))`,
		`ingestionHandler.SetMaxRequestBytes(int64(ingestion.MaxUploadFiles)*cfg.StorageMaxSize + 1<<20)`,
		`documents.NewHandler(documentService, cfg.StorageMaxSize)`,
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("cmd/api/main.go não contém mais o trecho espelhado por securitytest: %s", fragment)
		}
	}
	if strings.Contains(text, "httpx.BodyLimit(") && !strings.Contains(text, bodyLimitWiring) {
		t.Errorf("cmd/api/main.go liga httpx.BodyLimit de forma diferente da espelhada por securitytest; esperado: %s", bodyLimitWiring)
	}
	for _, forbidden := range []string{"AllowAllOrigins", "AllowOriginFunc", "AllowWildcard"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("cmd/api/main.go usa %s no CORS: a origem deixa de ser uma lista fechada", forbidden)
		}
	}
}
