package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// Seção 24 da especificação: "expiração de tokens". Os testes de tokens_test.go cobrem o token
// assinado isolado; estes cobrem a sessão inteira contra o banco real — renovação vencida,
// rotação, reuso e o 401 do middleware — usando o usuário da fixture, removido ao final.

const fase10CipherKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

type sessionEnv struct {
	t      *testing.T
	repo   *Repository
	admin  *pgxpool.Pool
	userID uuid.UUID
}

func newSessionEnv(t *testing.T) *sessionEnv {
	t.Helper()
	app := dbtest.App(t)
	admin := dbtest.Admin(t)
	fx := dbtest.NewFixture(t, admin)
	return &sessionEnv{t: t, repo: NewRepository(app.Pool()), admin: admin, userID: fx.UserID}
}

func (e *sessionEnv) service(accessTTL, mfaTTL, refreshTTL time.Duration) *Service {
	e.t.Helper()
	issuer, err := NewTokenIssuer(testSeed, accessTTL, mfaTTL)
	if err != nil {
		e.t.Fatalf("emissor: %v", err)
	}
	cipher, err := crypto.NewCipher(fase10CipherKey)
	if err != nil {
		e.t.Fatalf("cifra: %v", err)
	}
	return NewService(e.repo, issuer, cipher, refreshTTL)
}

func (e *sessionEnv) sessions(where string) int {
	e.t.Helper()
	var n int
	if err := e.repo.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM sessions WHERE user_id = $1 AND `+where, e.userID).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestFase10RefreshTokenVencidoNaoRenovaASessao(t *testing.T) {
	e := newSessionEnv(t)
	ctx := context.Background()

	// Sessão que já nasce vencida: o refresh token existe, não foi revogado, mas expirou.
	expired := e.service(15*time.Minute, 5*time.Minute, -time.Minute)
	session, err := expired.issueSession(ctx, e.userID, RequestMeta{})
	if err != nil {
		t.Fatalf("emissão: %v", err)
	}
	if _, err := expired.Refresh(ctx, session.RefreshToken, RequestMeta{}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("refresh token vencido deveria ser recusado como credencial inválida, veio %v", err)
	}
	if n := e.sessions("TRUE"); n != 1 {
		t.Fatalf("a renovação recusada não pode criar sessão: há %d", n)
	}
	// Vencimento não é reuso: a família não é derrubada por isso, só não renova.
	if n := e.sessions("revoked_at IS NOT NULL"); n != 0 {
		t.Fatalf("sessão vencida não deveria ser marcada como revogada: %d", n)
	}
	// Token desconhecido tem a mesma resposta (não revela se existiu).
	if _, err := expired.Refresh(ctx, "token-que-nunca-existiu", RequestMeta{}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("refresh token desconhecido: %v", err)
	}
}

func TestFase10RotacaoEReusoDeRefreshToken(t *testing.T) {
	e := newSessionEnv(t)
	ctx := context.Background()
	svc := e.service(15*time.Minute, 5*time.Minute, time.Hour)

	first, err := svc.issueSession(ctx, e.userID, RequestMeta{})
	if err != nil {
		t.Fatalf("emissão: %v", err)
	}
	second, err := svc.Refresh(ctx, first.RefreshToken, RequestMeta{})
	if err != nil {
		t.Fatalf("renovação válida: %v", err)
	}
	if second.RefreshToken == first.RefreshToken || second.AccessToken == "" {
		t.Fatal("a renovação deveria emitir um novo par")
	}
	if got, err := svc.tokens.Parse(second.AccessToken, purposeAccess); err != nil || got != e.userID {
		t.Fatalf("token de acesso renovado: %v %v", got, err)
	}

	// O token antigo já foi trocado: apresentá-lo de novo é reuso e derruba a família inteira.
	if _, err := svc.Refresh(ctx, first.RefreshToken, RequestMeta{}); !errors.Is(err, ErrSessionReuse) {
		t.Fatalf("reuso do refresh token trocado: %v", err)
	}
	if n := e.sessions("revoked_at IS NULL"); n != 0 {
		t.Fatalf("depois do reuso nenhuma sessão da família pode continuar ativa: %d", n)
	}
	if _, err := svc.Refresh(ctx, second.RefreshToken, RequestMeta{}); err == nil {
		t.Fatal("o token mais novo da família derrubada não pode renovar")
	}
	// A trilha sem cliente só é visível a escopo irrestrito: a conferência usa a conexão administrativa.
	var logged int
	if err := e.admin.QueryRow(ctx,
		`SELECT count(*) FROM activity_logs WHERE actor_user_id = $1 AND action = 'auth.refresh_reuse_detected'`,
		e.userID).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	if logged == 0 {
		t.Fatal("o reuso detectado deveria ficar na trilha")
	}

	// Logout encerra a sessão: o refresh token deixa de renovar.
	third, err := svc.issueSession(ctx, e.userID, RequestMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Logout(ctx, third.RefreshToken, RequestMeta{}); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, err := svc.Refresh(ctx, third.RefreshToken, RequestMeta{}); err == nil {
		t.Fatal("refresh token de sessão encerrada não pode renovar")
	}
}

func TestFase10TokenDeAcessoVencidoRecebe401(t *testing.T) {
	e := newSessionEnv(t)
	gin.SetMode(gin.TestMode)

	valid := e.service(15*time.Minute, 5*time.Minute, time.Hour)
	expired := e.service(-time.Minute, -time.Minute, time.Hour)

	router := gin.New()
	router.GET("/privado", Authenticate(valid), func(c *gin.Context) { c.Status(http.StatusNoContent) })

	call := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/privado", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	good, _ := valid.tokens.IssueAccess(e.userID)
	if rec := call(good); rec.Code != http.StatusNoContent {
		t.Fatalf("token válido: %d %s", rec.Code, rec.Body.String())
	}
	old, _ := expired.tokens.IssueAccess(e.userID)
	rec := call(old)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("token de acesso vencido deveria receber 401, veio %d", rec.Code)
	}
	if body := rec.Body.String(); body == "" || containsAny(body, old, testSeed) {
		t.Fatalf("o erro não pode devolver o token nem a semente: %s", body)
	}
	if rec := call(""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("sem token: %d", rec.Code)
	}
	// Token de segundo fator não vale como token de acesso, mesmo dentro da validade.
	mfa, _ := valid.tokens.IssueMFA(e.userID)
	if rec := call(mfa); rec.Code != http.StatusUnauthorized {
		t.Fatalf("token de MFA usado como acesso: %d", rec.Code)
	}

	// Desafio de segundo fator vencido: o código nem chega a ser conferido.
	staleMFA, _ := expired.tokens.IssueMFA(e.userID)
	if _, err := valid.VerifyMFA(context.Background(), staleMFA, "000000", RequestMeta{}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("desafio de MFA vencido: %v", err)
	}
	if n := e.sessions("TRUE"); n != 0 {
		t.Fatalf("nenhuma sessão deveria ter sido criada: %d", n)
	}
}

func containsAny(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if needle != "" && len(haystack) >= len(needle) {
			for i := 0; i+len(needle) <= len(haystack); i++ {
				if haystack[i:i+len(needle)] == needle {
					return true
				}
			}
		}
	}
	return false
}
