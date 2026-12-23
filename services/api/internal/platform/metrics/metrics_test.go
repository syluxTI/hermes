package metrics

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/housekeeping"
)

const testToken = "token-de-teste-com-mais-de-32-caracteres-0001"

func render(t *testing.T, reg *Registry) string {
	t.Helper()
	var b strings.Builder
	if err := reg.Write(context.Background(), &b); err != nil {
		t.Fatalf("escrita das métricas falhou: %v", err)
	}
	return b.String()
}

func mustContain(t *testing.T, body string, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(body, line+"\n") {
			t.Errorf("linha ausente: %s\n--- saída ---\n%s", line, body)
		}
	}
}

// lineFormat é a gramática de uma linha de amostra do formato de texto 0.0.4.
var lineFormat = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*(\{([a-zA-Z_][a-zA-Z0-9_]*="(\\.|[^"\\])*",?)*\})? (-?[0-9.e+-]+|\+Inf|-Inf|NaN)$`)

func assertExposition(t *testing.T, body string) {
	t.Helper()
	typed := map[string]bool{}
	for _, line := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "# TYPE "):
			parts := strings.Fields(line)
			if typed[parts[2]] {
				t.Errorf("família %s declarada duas vezes", parts[2])
			}
			typed[parts[2]] = true
		case strings.HasPrefix(line, "# HELP "):
		case !lineFormat.MatchString(line):
			t.Errorf("linha fora do formato Prometheus: %q", line)
		}
	}
}

func TestCounterHistogramAndFormat(t *testing.T) {
	reg := NewRegistry()
	c := reg.Counter("hermes_teste_total", "Contador de teste.", "rota", "status")
	c.Inc("/a", "200")
	c.Inc("/a", "200")
	c.Add(3, `com "aspas" e \barra`, "500")
	c.Add(-1, "/a", "200")  // contador nunca diminui
	c.Inc("rotulo-a-menos") // aridade errada é ignorada

	h := reg.Histogram("hermes_teste_seconds", "Histograma de teste.", []float64{1, 0.1}, "fila")
	h.Observe(0.05, "x")
	h.Observe(0.5, "x")
	h.Observe(7, "x")

	body := render(t, reg)
	assertExposition(t, body)
	mustContain(t, body,
		"# TYPE hermes_teste_total counter",
		`hermes_teste_total{rota="/a",status="200"} 2`,
		`hermes_teste_total{rota="com \"aspas\" e \\barra",status="500"} 3`,
		"# TYPE hermes_teste_seconds histogram",
		`hermes_teste_seconds_bucket{fila="x",le="0.1"} 1`,
		`hermes_teste_seconds_bucket{fila="x",le="1"} 2`,
		`hermes_teste_seconds_bucket{fila="x",le="+Inf"} 3`,
		`hermes_teste_seconds_sum{fila="x"} 7.55`,
		`hermes_teste_seconds_count{fila="x"} 3`,
	)
	if render(t, reg) != body {
		t.Error("a saída não é determinística")
	}
}

func TestFailingCollectorIsReportedDownAndItsSamplesAreAbsent(t *testing.T) {
	reg := NewRegistry()
	reg.Register("quebrado", func(context.Context) ([]Sample, error) {
		return []Sample{{Name: "hermes_nao_deve_aparecer", Value: 0}}, errors.New("banco fora: host=segredo.interno")
	})
	reg.Register("bom", func(context.Context) ([]Sample, error) {
		return []Sample{{Name: "hermes_bom", Help: "ok", Value: 4}}, nil
	})
	body := render(t, reg)
	assertExposition(t, body)
	mustContain(t, body,
		`hermes_metrics_collector_up{collector="quebrado"} 0`,
		`hermes_metrics_collector_up{collector="bom"} 1`,
		"hermes_bom 4")
	if strings.Contains(body, "hermes_nao_deve_aparecer") || strings.Contains(body, "segredo.interno") {
		t.Errorf("coletor com falha vazou medida ou mensagem de erro:\n%s", body)
	}
}

func TestCachedCollectorRunsOncePerTTLAndDoesNotCacheErrors(t *testing.T) {
	calls := 0
	fail := true
	c := Cached(time.Hour, func(context.Context) ([]Sample, error) {
		calls++
		if fail {
			return nil, errors.New("falha")
		}
		return []Sample{{Name: "x", Value: float64(calls)}}, nil
	})
	if _, err := c(context.Background()); err == nil {
		t.Fatal("o erro deveria ser devolvido")
	}
	fail = false
	for i := 0; i < 3; i++ {
		s, err := c(context.Background())
		if err != nil || len(s) != 1 || s[0].Value != 2 {
			t.Fatalf("chamada %d: esperado valor 2 em cache, veio %v, %v", i, s, err)
		}
	}
	if calls != 2 {
		t.Fatalf("o coletor rodou %d vezes; esperado 2 (uma falha, um sucesso)", calls)
	}
}

func TestHandlerRequiresTokenAndIsDisabledWithoutOne(t *testing.T) {
	reg := NewRegistry()
	RegisterProcess(reg, "hermes-api", "abc123")

	do := func(h http.Handler, method, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/metrics", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := do(reg.Handler(""), http.MethodGet, "Bearer "+testToken); rec.Code != http.StatusNotFound {
		t.Errorf("sem token configurado a rota deve responder 404, veio %d", rec.Code)
	}
	if rec := do(reg.Handler("   "), http.MethodGet, "Bearer "); rec.Code != http.StatusNotFound {
		t.Errorf("token em branco deve desligar a rota, veio %d", rec.Code)
	}

	h := reg.Handler(testToken)
	for name, auth := range map[string]string{
		"sem cabeçalho":  "",
		"token errado":   "Bearer " + strings.Repeat("x", len(testToken)),
		"prefixo":        "Bearer " + testToken[:len(testToken)-1],
		"esquema errado": "Basic " + testToken,
		"token vazio":    "Bearer ",
	} {
		rec := do(h, http.MethodGet, auth)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: esperado 401, veio %d", name, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "hermes_") || strings.Contains(rec.Body.String(), testToken) {
			t.Errorf("%s: resposta 401 vazou conteúdo: %q", name, rec.Body.String())
		}
	}
	if rec := do(h, http.MethodPost, "Bearer "+testToken); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST deve responder 405, veio %d", rec.Code)
	}

	rec := do(h, http.MethodGet, "Bearer "+testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("token correto: esperado 200, veio %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
		t.Errorf("Content-Type inesperado: %q", ct)
	}
	body := rec.Body.String()
	assertExposition(t, body)
	if !strings.Contains(body, `hermes_build_info{service="hermes-api",build="abc123",go_version="go`) {
		t.Errorf("hermes_build_info ausente:\n%s", body)
	}
	if strings.Contains(body, testToken) {
		t.Error("o token apareceu na página de métricas")
	}

	if !ValidToken("") || !ValidToken(testToken) || ValidToken("curto") {
		t.Error("ValidToken deve aceitar vazio e tokens longos e recusar tokens curtos")
	}
}

func TestMiddlewareUsesRegisteredRouteNeverRawPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	reg := NewRegistry()
	router := gin.New()
	router.Use(Middleware(reg))
	router.GET("/api/v1/clients/:id", func(c *gin.Context) { c.Status(http.StatusOK) })
	router.POST("/api/v1/falha", func(c *gin.Context) { c.Status(http.StatusInternalServerError) })

	secret := uuid.NewString()
	for _, r := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/api/v1/clients/"+secret, nil),
		httptest.NewRequest(http.MethodGet, "/api/v1/clients/"+uuid.NewString(), nil),
		httptest.NewRequest(http.MethodPost, "/api/v1/falha", nil),
		httptest.NewRequest(http.MethodGet, "/caminho/arbitrario/"+secret+"?token=abc", nil),
		httptest.NewRequest("PROPFIND", "/outro/"+secret, nil),
	} {
		router.ServeHTTP(httptest.NewRecorder(), r)
	}

	body := render(t, reg)
	assertExposition(t, body)
	mustContain(t, body,
		`hermes_http_requests_total{route="/api/v1/clients/:id",method="GET",status="200"} 2`,
		`hermes_http_requests_total{route="/api/v1/falha",method="POST",status="500"} 1`,
		`hermes_http_requests_total{route="nao_mapeada",method="GET",status="404"} 1`,
		`hermes_http_requests_total{route="nao_mapeada",method="OUTRO",status="404"} 1`,
		`hermes_http_request_duration_seconds_count{route="/api/v1/clients/:id",method="GET"} 2`,
		"hermes_http_requests_in_flight 0",
	)
	if strings.Contains(body, secret) || strings.Contains(body, "token=abc") || strings.Contains(body, "PROPFIND") {
		t.Errorf("caminho, query ou método controlados pelo chamador viraram rótulo:\n%s", body)
	}
}

func TestJobObserverCountsOutcomesAndFailures(t *testing.T) {
	reg := NewRegistry()
	observe := JobObserver(reg)
	observe("ingestion", "ingestion.parse", OutcomeSuccess, 200*time.Millisecond)
	observe("ingestion", "ingestion.parse", OutcomeRetry, time.Second)
	observe("ingestion", "ingestion.parse", OutcomeDeadLetter, 2*time.Second)
	observe("reports", "reports.generate", "devolvida", time.Second)

	body := render(t, reg)
	assertExposition(t, body)
	mustContain(t, body,
		`hermes_jobs_total{queue="ingestion",type="ingestion.parse",outcome="sucesso"} 1`,
		`hermes_jobs_total{queue="ingestion",type="ingestion.parse",outcome="nova_tentativa"} 1`,
		`hermes_jobs_total{queue="ingestion",type="ingestion.parse",outcome="dead_letter"} 1`,
		`hermes_jobs_total{queue="reports",type="reports.generate",outcome="devolvida"} 1`,
		`hermes_job_failures_total{queue="ingestion",type="ingestion.parse"} 2`,
		`hermes_job_duration_seconds_count{queue="ingestion",type="ingestion.parse"} 3`,
	)
	if strings.Contains(body, `hermes_job_failures_total{queue="reports"`) {
		t.Error("tarefa devolvida no desligamento não é falha")
	}
}

func TestInstrumentRoutinesCountsRunsFailuresAndLastSuccess(t *testing.T) {
	reg := NewRegistry()
	fail := false
	routines := InstrumentRoutines(reg, housekeeping.Routine{Name: "rotina de teste", Interval: time.Hour,
		Run: func(context.Context) (int, error) {
			if fail {
				return 0, errors.New("falhou")
			}
			return 3, nil
		}})
	if routines[0].Name != "rotina de teste" || routines[0].Interval != time.Hour {
		t.Fatal("nome e intervalo da rotina devem ser preservados")
	}
	if strings.Contains(render(t, reg), "hermes_housekeeping_last_success_timestamp_seconds{") {
		t.Error("rotina que nunca concluiu não pode ter instante de último sucesso")
	}
	if n, err := routines[0].Run(context.Background()); n != 3 || err != nil {
		t.Fatalf("resultado da rotina alterado: %d, %v", n, err)
	}
	fail = true
	if _, err := routines[0].Run(context.Background()); err == nil {
		t.Fatal("o erro da rotina deve ser propagado")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = routines[0].Run(canceled) // erro no encerramento não conta como falha

	body := render(t, reg)
	assertExposition(t, body)
	mustContain(t, body,
		`hermes_housekeeping_runs_total{routine="rotina de teste",result="sucesso"} 1`,
		`hermes_housekeeping_runs_total{routine="rotina de teste",result="falha"} 1`,
		`hermes_housekeeping_changed_total{routine="rotina de teste"} 3`,
		`hermes_housekeeping_interval_seconds{routine="rotina de teste"} 3600`)
	if !strings.Contains(body, `hermes_housekeeping_last_success_timestamp_seconds{routine="rotina de teste"} `) {
		t.Errorf("instante do último sucesso ausente:\n%s", body)
	}
}

// Contra o banco real: as contagens por fila e estado batem com o que foi inserido, tarefa humana
// não entra, e nenhum identificador de cliente aparece na página.
func TestTasksPoolAndSchemaCollectorsAgainstDatabase(t *testing.T) {
	app := dbtest.App(t)
	admin := dbtest.Admin(t)
	fx := dbtest.NewFixture(t, admin)
	ctx := context.Background()

	queue := "test-metrics-" + uuid.NewString()
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), `DELETE FROM tasks WHERE queue = $1`, queue); err != nil {
			t.Logf("limpeza da fila %s não concluída: %v", queue, err)
		}
	})
	insert := func(status string, scheduledOffset string, assigned bool) {
		t.Helper()
		var user any
		if assigned {
			user = fx.UserID
		}
		if _, err := admin.Exec(ctx, `
			INSERT INTO tasks (client_id, queue, task_type, status, scheduled_for, assigned_to_user_id)
			VALUES ($1, $2, 'teste.metricas', $3, now() + $4::interval, $5)`,
			fx.ClientID, queue, status, scheduledOffset, user); err != nil {
			t.Fatalf("inserção de tarefa %s falhou: %v", status, err)
		}
	}
	insert("queued", "-90 seconds", false)
	insert("queued", "-10 seconds", false)
	insert("queued", "1 hour", false) // agendada para o futuro: não conta na idade
	insert("running", "-30 seconds", false)
	insert("running", "2 minutes", false)
	insert("dead_letter", "-1 hour", false)
	insert("queued", "-5 hours", true) // tarefa humana: fora das métricas de fila

	reg := NewRegistry()
	RegisterTasks(reg, app, []string{queue, "fila-vazia-conhecida"}, time.Millisecond)
	RegisterPool(reg, app.Pool())
	expected, err := app.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("versão de esquema: %v", err)
	}
	RegisterSchema(reg, app, expected)

	body := render(t, reg)
	assertExposition(t, body)
	mustContain(t, body,
		`hermes_tasks{queue="`+queue+`",status="queued"} 3`,
		`hermes_tasks{queue="`+queue+`",status="running"} 2`,
		`hermes_tasks{queue="`+queue+`",status="dead_letter"} 1`,
		`hermes_tasks{queue="`+queue+`",status="succeeded"} 0`,
		`hermes_tasks_running_expired{queue="`+queue+`"} 1`,
		`hermes_tasks{queue="fila-vazia-conhecida",status="dead_letter"} 0`,
		`hermes_tasks_oldest_queued_age_seconds{queue="fila-vazia-conhecida"} 0`,
		`hermes_metrics_collector_up{collector="tasks"} 1`,
		`hermes_metrics_collector_up{collector="db_pool"} 1`,
		`hermes_schema_info{applied="`+expected+`",expected="`+expected+`"} 1`,
		"hermes_schema_up_to_date 1",
		"hermes_db_pool_max_connections 20",
	)
	age := regexp.MustCompile(`hermes_tasks_oldest_queued_age_seconds\{queue="` + queue + `"\} ([0-9.]+)`).FindStringSubmatch(body)
	if age == nil {
		t.Fatalf("idade da tarefa mais antiga ausente:\n%s", body)
	}
	if !regexp.MustCompile(`^(9[0-9]|1[0-9][0-9])(\.[0-9]+)?$`).MatchString(age[1]) {
		t.Errorf("idade esperada perto de 90 s (a tarefa humana de 5 h não conta), veio %s", age[1])
	}
	for _, id := range []string{fx.ClientID.String(), fx.UserID.String(), fx.CompanyID.String()} {
		if strings.Contains(body, id) {
			t.Errorf("identificador %s apareceu nas métricas", id)
		}
	}
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "#") && strings.Contains(line, "client") {
			t.Errorf("nenhuma métrica pode ter rótulo ou nome por cliente: %s", line)
		}
	}
}

// Página completa, como a API e o worker a servem, contra o banco real. Com HERMES_METRICS_DUMP
// definido grava a página nesse arquivo, para conferência externa com `promtool check metrics`.
func TestFullPageAgainstDatabase(t *testing.T) {
	app := dbtest.App(t)
	gin.SetMode(gin.TestMode)
	reg := NewRegistry()
	RegisterProcess(reg, "hermes-api", "teste")
	RegisterPool(reg, app.Pool())
	RegisterSchema(reg, app, "")
	RegisterTasks(reg, app, []string{"ingestion", "reports"}, time.Second)
	JobObserver(reg)("ingestion", "ingestion.parse", OutcomeSuccess, time.Second)
	routines := InstrumentRoutines(reg, housekeeping.Routine{Name: "expiração de relatórios", Interval: time.Hour,
		Run: func(context.Context) (int, error) { return 0, nil }})
	if _, err := routines[0].Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	router.Use(Middleware(reg))
	router.GET("/metrics", gin.WrapH(reg.Handler(testToken)))
	router.GET("/healthz", func(c *gin.Context) { c.Status(http.StatusOK) })
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics pelo roteador: %d", rec.Code)
	}
	body := rec.Body.String()
	assertExposition(t, body)
	for _, family := range []string{
		"hermes_build_info", "hermes_http_requests_total", "hermes_http_request_duration_seconds_bucket",
		"hermes_http_requests_in_flight", "hermes_tasks", "hermes_tasks_oldest_queued_age_seconds",
		"hermes_tasks_running_expired", "hermes_db_pool_connections", "hermes_db_pool_max_connections",
		"hermes_jobs_total", "hermes_job_duration_seconds_bucket", "hermes_schema_info",
		"hermes_housekeeping_runs_total", "hermes_housekeeping_last_success_timestamp_seconds",
		"hermes_metrics_collector_up",
	} {
		if !strings.Contains(body, "\n"+family) {
			t.Errorf("família ausente da página: %s", family)
		}
	}
	unauth := httptest.NewRecorder()
	router.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Errorf("/metrics sem token pelo roteador: %d", unauth.Code)
	}
	if path := os.Getenv("HERMES_METRICS_DUMP"); path != "" {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("gravação da página: %v", err)
		}
	}
}
