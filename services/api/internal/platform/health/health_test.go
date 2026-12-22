package health

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

type fakePinger struct{ err error }

func (f fakePinger) Ping(context.Context) error { return f.err }

type fakeSchema struct {
	version string
	err     error
}

func (f fakeSchema) SchemaVersion(context.Context) (string, error) { return f.version, f.err }

type response struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks"`
}

func call(t *testing.T, h http.Handler) (int, response, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	var body response
	raw := rec.Body.String()
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("resposta não é JSON: %v (%q)", err, raw)
	}
	return rec.Code, body, raw
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestReadyAllGreen(t *testing.T) {
	code, body, _ := call(t, Ready(quiet(),
		Ping("postgres", fakePinger{}),
		Ping("redis", fakePinger{}),
		Migrations(fakeSchema{version: "0024"}, "0024"),
		WritableDir("storage", t.TempDir())))
	if code != http.StatusOK || body.Status != "ready" {
		t.Fatalf("esperado 200 ready, veio %d %q", code, body.Status)
	}
	want := map[string]string{"postgres": "ok", "redis": "ok", "migrations": "0024", "storage": "ok"}
	for name, value := range want {
		if body.Checks[name] != value {
			t.Errorf("verificação %s: esperado %q, veio %q", name, value, body.Checks[name])
		}
	}
}

func TestReadyFailsClosedWithoutLeakingErrorDetail(t *testing.T) {
	leak := "dial tcp 10.0.0.7:5432: password authentication failed for user hermes_app"
	code, body, raw := call(t, Ready(quiet(),
		Ping("postgres", fakePinger{err: errors.New(leak)}),
		Ping("redis", fakePinger{})))
	if code != http.StatusServiceUnavailable || body.Status != "not_ready" {
		t.Fatalf("esperado 503 not_ready, veio %d %q", code, body.Status)
	}
	if body.Checks["postgres"] != "falha" || body.Checks["redis"] != "ok" {
		t.Errorf("verificações inesperadas: %v", body.Checks)
	}
	for _, fragment := range []string{"10.0.0.7", "password", "hermes_app"} {
		if strings.Contains(raw, fragment) {
			t.Errorf("a resposta vazou detalhe do erro (%q): %s", fragment, raw)
		}
	}
}

func TestMigrationsCheck(t *testing.T) {
	cases := []struct {
		name     string
		schema   fakeSchema
		expected string
		code     int
		detail   string
	}{
		{"igual", fakeSchema{version: "0027"}, "0027", 200, "0027"},
		{"banco atrasado", fakeSchema{version: "0024"}, "0027", 503, "versão aplicada 0024 difere da esperada 0027"},
		{"banco adiantado", fakeSchema{version: "0028"}, "0027", 503, "versão aplicada 0028 difere da esperada 0027"},
		{"sem migração", fakeSchema{err: errors.New("no rows")}, "0027", 503, "nenhuma migração aplicada"},
		{"sem diretório de migrações", fakeSchema{version: "0024"}, "", 200, "0024"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body, _ := call(t, Ready(quiet(), Migrations(tc.schema, tc.expected)))
			if code != tc.code || body.Checks["migrations"] != tc.detail {
				t.Errorf("esperado %d %q, veio %d %q", tc.code, tc.detail, code, body.Checks["migrations"])
			}
		})
	}
}

func TestWritableDirDetectsMissingVolume(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nao-existe")
	code, body, _ := call(t, Ready(quiet(), WritableDir("storage", missing)))
	if code != http.StatusServiceUnavailable || body.Checks["storage"] != "diretório indisponível" {
		t.Errorf("volume ausente: veio %d %q", code, body.Checks["storage"])
	}
	file := filepath.Join(t.TempDir(), "arquivo")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := call(t, Ready(quiet(), WritableDir("storage", file))); code != http.StatusServiceUnavailable {
		t.Errorf("um arquivo no lugar do diretório deve reprovar, veio %d", code)
	}
	dir := t.TempDir()
	if code, _, _ := call(t, Ready(quiet(), WritableDir("storage", dir))); code != http.StatusOK {
		t.Fatalf("diretório gravável deve aprovar, veio %d", code)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a verificação deixou %d arquivo(s) de sonda no volume", len(entries))
	}
}

func TestSlowCheckIsCutByDeadline(t *testing.T) {
	if testing.Short() {
		t.Skip("espera o prazo de 3 s da verificação")
	}
	start := time.Now()
	code, body, _ := call(t, Ready(quiet(), Func("lenta", func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})))
	if code != http.StatusServiceUnavailable || body.Checks["lenta"] != "falha" {
		t.Errorf("verificação travada deve reprovar, veio %d %v", code, body.Checks)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("a verificação travada segurou a resposta por %s", elapsed)
	}
}

func TestEnabled(t *testing.T) {
	for port, want := range map[string]bool{"8090": true, " 9100 ": true, "": false, "0": false, "off": false, "OFF": false} {
		if Enabled(port) != want {
			t.Errorf("Enabled(%q) deveria ser %v", port, want)
		}
	}
}

// Servidor de verdade, em porta efêmera, contra o PostgreSQL real: é o /readyz que o worker expõe.
func TestServeAnswersReadyzAgainstRealDatabaseAndShutsDown(t *testing.T) {
	app := dbtest.App(t)
	applied, err := app.SchemaVersion(context.Background())
	if err != nil {
		t.Fatalf("versão de esquema: %v", err)
	}
	mux := Mux(quiet(),
		[]Check{Ping("postgres", app), Migrations(app, applied), WritableDir("storage", t.TempDir())},
		Routes{"/metrics": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("m 1\n")) })})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeListener(ctx, listener, mux, quiet()) }()
	base := "http://" + listener.Addr().String()

	get := func(path string) (int, string) {
		t.Helper()
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	if code, body := get("/healthz"); code != 200 || !strings.Contains(body, `"ok"`) {
		t.Errorf("/healthz: %d %s", code, body)
	}
	code, body := get("/readyz")
	if code != 200 || !strings.Contains(body, `"status":"ready"`) || !strings.Contains(body, `"migrations":"`+applied+`"`) {
		t.Errorf("/readyz contra o banco real: %d %s", code, body)
	}
	if code, body := get("/metrics"); code != 200 || body != "m 1\n" {
		t.Errorf("/metrics: %d %q", code, body)
	}
	if code, _ := get("/inexistente"); code != http.StatusNotFound {
		t.Errorf("rota inexistente: %d", code)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("o servidor encerrou com erro: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("o servidor não encerrou depois do cancelamento")
	}
	if _, err := http.Get(base + "/healthz"); err == nil {
		t.Error("o servidor continuou atendendo depois do encerramento")
	}
}
