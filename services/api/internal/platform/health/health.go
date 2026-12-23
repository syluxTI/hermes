// Package health serve as verificações de vida e de prontidão de um processo sem roteador HTTP
// próprio (o worker). O formato de /readyz é o mesmo da API: {"status", "checks"}.
//
// O detalhe de uma falha vai para o log, nunca para a resposta: mensagens de erro de driver podem
// trazer endereço de host e nome de usuário do banco.
package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// Check é uma verificação de prontidão. Run devolve o texto exibido quando está tudo bem
// (vazio vira "ok") ou o erro; Public, se devolvido junto com o erro, é o texto seguro a exibir
// no lugar de "falha".
type Check struct {
	Name string
	Run  func(ctx context.Context) (detail string, err error)
}

// PublicError é um erro cuja mensagem pode ser exibida em /readyz (não contém endereço nem credencial).
type PublicError struct{ Message string }

func (e PublicError) Error() string { return e.Message }

// Pinger é o que Postgres e Redis oferecem para a verificação de conexão.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Ping verifica uma dependência que responde a Ping.
func Ping(name string, p Pinger) Check {
	return Check{Name: name, Run: func(ctx context.Context) (string, error) {
		return "", p.Ping(ctx)
	}}
}

// SchemaVersioner devolve a migração mais alta aplicada no banco.
type SchemaVersioner interface {
	SchemaVersion(ctx context.Context) (string, error)
}

// Migrations verifica que a migração aplicada é a esperada pelo binário. Com expected vazio
// (diretório de migrações ausente na imagem) só exige que exista alguma migração aplicada.
func Migrations(database SchemaVersioner, expected string) Check {
	return Check{Name: "migrations", Run: func(ctx context.Context) (string, error) {
		applied, err := database.SchemaVersion(ctx)
		if err != nil {
			return "", PublicError{"nenhuma migração aplicada"}
		}
		if expected != "" && applied != expected {
			return "", PublicError{"versão aplicada " + applied + " difere da esperada " + expected}
		}
		return applied, nil
	}}
}

// WritableDir verifica que o diretório existe e aceita escrita (o volume de documentos montado).
func WritableDir(name, dir string) Check {
	return Check{Name: name, Run: func(context.Context) (string, error) {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return "", PublicError{"diretório indisponível"}
		}
		probe, err := os.CreateTemp(dir, ".readyz-*")
		if err != nil {
			return "", PublicError{"diretório sem permissão de escrita"}
		}
		path := probe.Name()
		_ = probe.Close()
		_ = os.Remove(path)
		return "", nil
	}}
}

// Func adapta uma função qualquer (por exemplo, "o runner está em execução") a uma verificação.
func Func(name string, fn func(ctx context.Context) error) Check {
	return Check{Name: name, Run: func(ctx context.Context) (string, error) { return "", fn(ctx) }}
}

// Live responde 200 enquanto o processo atende HTTP.
func Live() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
}

// Ready executa todas as verificações (cada uma com prazo de 3 segundos) e responde 200 só se
// todas passarem; caso contrário 503 com o nome de cada verificação e "falha".
func Ready(logger *slog.Logger, checks ...Check) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		results := make(map[string]string, len(checks))
		status := http.StatusOK
		for _, check := range checks {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			detail, err := check.Run(ctx)
			cancel()
			if err != nil {
				status = http.StatusServiceUnavailable
				results[check.Name] = "falha"
				var public PublicError
				if errors.As(err, &public) {
					results[check.Name] = public.Message
				}
				if logger != nil {
					logger.Warn("verificação de prontidão falhou",
						slog.String("verificacao", check.Name), slog.String("erro", err.Error()))
				}
				continue
			}
			if detail == "" {
				detail = "ok"
			}
			results[check.Name] = detail
		}
		state := "ready"
		if status != http.StatusOK {
			state = "not_ready"
		}
		writeJSON(w, status, map[string]any{"status": state, "checks": results})
	})
}

// Routes são as rotas extras do servidor (por exemplo "/metrics" e "/version").
type Routes map[string]http.Handler

// Mux monta /healthz, /readyz e as rotas extras.
func Mux(logger *slog.Logger, checks []Check, extra Routes) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/healthz", Live())
	mux.Handle("/readyz", Ready(logger, checks...))
	for path, handler := range extra {
		mux.Handle(path, handler)
	}
	return mux
}

// Enabled diz se a porta configurada liga o servidor ("", "0" e "off" desligam).
func Enabled(port string) bool {
	port = strings.ToLower(strings.TrimSpace(port))
	return port != "" && port != "0" && port != "off"
}

// Serve atende handler na porta até o contexto encerrar e então desliga com prazo de 5 segundos.
// Devolve erro se a porta não puder ser aberta ou se o servidor cair por outro motivo.
func Serve(ctx context.Context, port string, handler http.Handler, logger *slog.Logger) error {
	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		return fmt.Errorf("porta de saúde %s indisponível: %w", port, err)
	}
	return ServeListener(ctx, listener, handler, logger)
}

// ServeListener é Serve sobre um listener já aberto (usado em teste, com porta efêmera).
func ServeListener(ctx context.Context, listener net.Listener, handler http.Handler, logger *slog.Logger) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	failed := make(chan error, 1)
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			failed <- err
			return
		}
		failed <- nil
	}()
	if logger != nil {
		logger.Info("servidor de saúde iniciado", slog.String("endereco", listener.Addr().String()))
	}
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownCtx)
	return <-failed
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
