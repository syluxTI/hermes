package metrics

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// UnmatchedRoute é o rótulo de rota para requisições que não casaram com nenhuma rota registrada.
// O caminho bruto nunca vira rótulo: ele é controlado por quem chama e explodiria a cardinalidade.
const UnmatchedRoute = "nao_mapeada"

// MinTokenLength é o tamanho mínimo aceito para o token de /metrics.
const MinTokenLength = 32

var knownMethods = map[string]bool{
	http.MethodGet: true, http.MethodPost: true, http.MethodPut: true, http.MethodPatch: true,
	http.MethodDelete: true, http.MethodOptions: true, http.MethodHead: true,
}

// Middleware conta requisições por rota registrada, método e status e mede a latência.
// Deve ser o primeiro middleware, para enxergar também o que os demais rejeitam.
func Middleware(reg *Registry) gin.HandlerFunc {
	requests := reg.Counter("hermes_http_requests_total",
		"Requisições HTTP atendidas, por rota registrada, método e status.", "route", "method", "status")
	duration := reg.Histogram("hermes_http_request_duration_seconds",
		"Latência das requisições HTTP em segundos, por rota registrada e método.", DefaultBuckets, "route", "method")
	inFlight := reg.inFlightGauge()

	return func(c *gin.Context) {
		start := time.Now()
		inFlight.add(1)
		defer func() {
			inFlight.add(-1)
			route := c.FullPath()
			if route == "" {
				route = UnmatchedRoute
			}
			method := c.Request.Method
			if !knownMethods[method] {
				method = "OUTRO"
			}
			requests.Inc(route, method, strconv.Itoa(c.Writer.Status()))
			duration.Observe(time.Since(start).Seconds(), route, method)
		}()
		c.Next()
	}
}

// Handler serve a página de métricas protegida por token (Authorization: Bearer <token>).
//
// Sem token configurado a rota responde 404: métricas ficam desligadas por padrão em vez de abertas.
// A comparação é feita sobre o SHA-256 dos dois lados, em tempo constante, para não vazar o
// tamanho nem o prefixo do token.
func (r *Registry) Handler(token string) http.Handler {
	token = strings.TrimSpace(token)
	return r.HandlerFor(func(context.Context) string { return token })
}

func (r *Registry) HandlerFor(resolve func(ctx context.Context) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		token := strings.TrimSpace(resolve(req.Context()))
		expected := sha256.Sum256([]byte(token))
		if token == "" {
			http.NotFound(w, req)
			return
		}
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
			return
		}
		presented, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
		got := sha256.Sum256([]byte(strings.TrimSpace(presented)))
		if !ok || subtle.ConstantTimeCompare(got[:], expected[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="hermes-metrics"`)
			http.Error(w, "não autorizado", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if req.Method == http.MethodHead {
			return
		}
		_ = r.Write(req.Context(), w)
	})
}

// ValidToken diz se o token serve para proteger /metrics: vazio (rota desligada) ou com pelo menos
// MinTokenLength caracteres.
func ValidToken(token string) bool {
	token = strings.TrimSpace(token)
	return token == "" || len(token) >= MinTokenLength
}
