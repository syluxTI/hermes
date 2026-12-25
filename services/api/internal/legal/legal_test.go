package legal_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/legal"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

const refreshTTL = 14 * 24 * time.Hour

type ambiente struct {
	service *legal.Service
	admin   *pgxpool.Pool
	fixture dbtest.Fixture
}

func novoAmbiente(t *testing.T) ambiente {
	t.Helper()
	database := dbtest.App(t)
	admin := dbtest.Admin(t)
	service := legal.NewService(database, refreshTTL, nil)
	if err := service.EnsureSeeded(context.Background()); err != nil {
		t.Fatalf("semeadura falhou: %v", err)
	}
	return ambiente{service: service, admin: admin, fixture: dbtest.NewFixture(t, admin)}
}

func (a ambiente) scope() db.Scope { return a.fixture.Unrestricted() }

func (a ambiente) trilha() ops.Entry {
	user := a.fixture.UserID
	return ops.Entry{ActorUserID: &user, ActorType: "user", IP: "203.0.113.10", UserAgent: "hermes-teste/1.0"}
}

func TestSemeaduraPublicaOsTresDocumentosComHashDoBanco(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()

	documentos, err := a.service.CurrentAll(ctx)
	if err != nil {
		t.Fatalf("listagem falhou: %v", err)
	}
	if len(documentos) != 3 {
		t.Fatalf("esperava 3 documentos vigentes, encontrou %d", len(documentos))
	}

	encontrados := map[legal.Kind]bool{}
	for _, doc := range documentos {
		encontrados[doc.Kind] = true
		soma := sha256.Sum256([]byte(doc.Body))
		if doc.ContentSHA256 != hex.EncodeToString(soma[:]) {
			t.Fatalf("%s: hash gravado não corresponde ao corpo", doc.Kind)
		}
		if !doc.RequiresAccept {
			t.Fatalf("%s: documento inicial precisa exigir aceite", doc.Kind)
		}
		if doc.CounselReviewedAt != nil {
			t.Fatalf("%s: a minuta inicial não pode nascer marcada como revisada juridicamente", doc.Kind)
		}
		if len(doc.Body) < 200 {
			t.Fatalf("%s: corpo curto demais (%d)", doc.Kind, len(doc.Body))
		}
	}
	for _, kind := range legal.Kinds() {
		if !encontrados[kind] {
			t.Fatalf("documento %s não foi publicado", kind)
		}
	}
}

func TestSemeaduraRepetidaNaoDuplicaNemReescreve(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()

	antes, err := a.service.Current(ctx, legal.KindTerms)
	if err != nil {
		t.Fatalf("leitura falhou: %v", err)
	}
	for range 3 {
		if err := a.service.EnsureSeeded(ctx); err != nil {
			t.Fatalf("semeadura repetida falhou: %v", err)
		}
	}
	depois, err := a.service.Current(ctx, legal.KindTerms)
	if err != nil {
		t.Fatalf("segunda leitura falhou: %v", err)
	}
	if antes.ID != depois.ID || antes.ContentSHA256 != depois.ContentSHA256 {
		t.Fatal("semeadura repetida alterou o documento vigente")
	}

	var versoes int
	if err := dbtest.App(t).Pool().QueryRow(ctx,
		`SELECT count(*) FROM legal_documents WHERE kind = 'terms_of_use'`).Scan(&versoes); err != nil {
		t.Fatalf("contagem falhou: %v", err)
	}
	if versoes != 1 {
		t.Fatalf("esperava 1 versão de termos, encontrou %d", versoes)
	}
}

func TestAceiteExigeOTextoExatoQueEstavaEmTela(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	doc, err := a.service.Current(ctx, legal.KindTerms)
	if err != nil {
		t.Fatalf("leitura falhou: %v", err)
	}

	casos := []struct {
		nome     string
		versao   string
		hash     string
		esperado error
	}{
		{"hash de outro texto", doc.Version, strings.Repeat("a", 64), legal.ErrContentMismatch},
		{"hash vazio", doc.Version, "", legal.ErrContentMismatch},
		{"hash truncado", doc.Version, doc.ContentSHA256[:40], legal.ErrContentMismatch},
		{"versão inexistente", "2020-01-01", doc.ContentSHA256, legal.ErrStaleVersion},
		{"versão vazia", "", doc.ContentSHA256, legal.ErrStaleVersion},
	}
	for _, caso := range casos {
		t.Run(caso.nome, func(t *testing.T) {
			_, err := a.service.Accept(ctx, a.scope(), a.fixture.UserID, legal.AcceptInput{
				Kind: legal.KindTerms, Version: caso.versao, ContentSHA256: caso.hash,
				Context: legal.ContextFirstAccess,
			}, a.trilha())
			if !errors.Is(err, caso.esperado) {
				t.Fatalf("esperava %v, veio %v", caso.esperado, err)
			}
		})
	}

	t.Run("hash correto em maiúsculas é aceito", func(t *testing.T) {
		aceite, err := a.service.Accept(ctx, a.scope(), a.fixture.UserID, legal.AcceptInput{
			Kind: legal.KindTerms, Version: doc.Version,
			ContentSHA256: strings.ToUpper(doc.ContentSHA256), Context: legal.ContextFirstAccess,
		}, a.trilha())
		if err != nil {
			t.Fatalf("aceite falhou: %v", err)
		}
		if aceite.ContentSHA256 != doc.ContentSHA256 {
			t.Fatal("o aceite deve guardar o hash do documento vigente")
		}
	})
}

func TestAceiteRepetidoEIdempotente(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	doc, _ := a.service.Current(ctx, legal.KindPrivacy)

	entrada := legal.AcceptInput{
		Kind: legal.KindPrivacy, Version: doc.Version,
		ContentSHA256: doc.ContentSHA256, Context: legal.ContextFirstAccess,
	}
	primeiro, err := a.service.Accept(ctx, a.scope(), a.fixture.UserID, entrada, a.trilha())
	if err != nil {
		t.Fatalf("primeiro aceite falhou: %v", err)
	}
	segundo, err := a.service.Accept(ctx, a.scope(), a.fixture.UserID, entrada, a.trilha())
	if err != nil {
		t.Fatalf("segundo aceite falhou: %v", err)
	}
	if primeiro.ID != segundo.ID || !primeiro.AcceptedAt.Equal(segundo.AcceptedAt) {
		t.Fatal("aceitar de novo não pode gerar registro novo nem mudar a data do original")
	}

	var linhas int
	if err := dbtest.App(t).Pool().QueryRow(ctx,
		`SELECT count(*) FROM legal_acceptances WHERE user_id = $1 AND document_id = $2`,
		a.fixture.UserID, doc.ID).Scan(&linhas); err != nil {
		t.Fatalf("contagem falhou: %v", err)
	}
	if linhas != 1 {
		t.Fatalf("esperava 1 linha de aceite, encontrou %d", linhas)
	}
}

func TestAceiteEImutavelNoBanco(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	doc, _ := a.service.Current(ctx, legal.KindCookies)
	aceite, err := a.service.Accept(ctx, a.scope(), a.fixture.UserID, legal.AcceptInput{
		Kind: legal.KindCookies, Version: doc.Version, ContentSHA256: doc.ContentSHA256,
		Context: legal.ContextFirstAccess,
	}, a.trilha())
	if err != nil {
		t.Fatalf("aceite falhou: %v", err)
	}

	pool := dbtest.App(t).Pool()
	if _, err := pool.Exec(ctx,
		`UPDATE legal_acceptances SET version = '1999-01-01' WHERE id = $1`, aceite.ID); err == nil {
		t.Fatal("o papel da aplicação não pode alterar um aceite")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM legal_acceptances WHERE id = $1`, aceite.ID); err == nil {
		t.Fatal("o papel da aplicação não pode apagar um aceite")
	}
}

func TestVersaoNovaTornaOAceiteAnteriorInsuficiente(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	doc, _ := a.service.Current(ctx, legal.KindTerms)

	if _, err := a.service.Accept(ctx, a.scope(), a.fixture.UserID, legal.AcceptInput{
		Kind: legal.KindTerms, Version: doc.Version, ContentSHA256: doc.ContentSHA256,
		Context: legal.ContextFirstAccess,
	}, a.trilha()); err != nil {
		t.Fatalf("aceite inicial falhou: %v", err)
	}
	pendentes, err := a.service.Pending(ctx, a.fixture.UserID)
	if err != nil {
		t.Fatalf("consulta de pendências falhou: %v", err)
	}
	for _, p := range pendentes {
		if p.Kind == legal.KindTerms {
			t.Fatal("termos recém-aceitos não podem constar como pendentes")
		}
	}

	novaVersao := fmt.Sprintf("2026-12-24.%d", time.Now().UnixNano()%97)
	t.Cleanup(func() { removerVersao(t, a.admin, legal.KindTerms, novaVersao) })
	publicado, err := a.service.Publish(ctx, a.scope(), a.fixture.UserID, legal.PublishInput{
		Kind: legal.KindTerms, Version: novaVersao, Title: "Termos de Uso do Hermes",
		Summary:  "Versão de teste publicada pela suíte automatizada.",
		Body:     strings.Repeat("Cláusula de teste com texto suficiente para o limite mínimo. ", 10),
		Requires: true,
	}, a.trilha())
	if err != nil {
		t.Fatalf("publicação falhou: %v", err)
	}
	if publicado.ContentSHA256 == doc.ContentSHA256 {
		t.Fatal("texto diferente precisa gerar hash diferente")
	}

	anterior, err := a.service.History(ctx, legal.KindTerms)
	if err != nil {
		t.Fatalf("histórico falhou: %v", err)
	}
	var aposentadas int
	for _, versao := range anterior {
		if versao.RetiredAt != nil {
			aposentadas++
		}
	}
	if aposentadas != 1 {
		t.Fatalf("esperava exatamente 1 versão aposentada, encontrou %d", aposentadas)
	}

	pendentes, err = a.service.Pending(ctx, a.fixture.UserID)
	if err != nil {
		t.Fatalf("segunda consulta de pendências falhou: %v", err)
	}
	var achou bool
	for _, p := range pendentes {
		if p.Kind == legal.KindTerms {
			achou = true
			if p.Reason != legal.ContextNewVersion {
				t.Fatalf("motivo deveria ser new_version, veio %q", p.Reason)
			}
		}
	}
	if !achou {
		t.Fatal("a versão nova precisa voltar a aparecer como pendente")
	}

	temPendencia, err := a.service.HasPending(ctx, a.fixture.UserID)
	if err != nil || !temPendencia {
		t.Fatalf("HasPending deveria ser verdadeiro (erro: %v)", err)
	}
}

func TestPublicacaoRecusaEntradaInvalida(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	corpoValido := strings.Repeat("Texto suficientemente longo para passar do mínimo exigido. ", 10)

	casos := []struct {
		nome    string
		entrada legal.PublishInput
	}{
		{"corpo curto", legal.PublishInput{Kind: legal.KindTerms, Version: "2027-01-01", Title: "T", Summary: "S", Body: "curto"}},
		{"corpo só com espaços", legal.PublishInput{Kind: legal.KindTerms, Version: "2027-01-02", Title: "T", Summary: "S", Body: strings.Repeat(" ", 400)}},
		{"versão fora do padrão", legal.PublishInput{Kind: legal.KindTerms, Version: "v2", Title: "T", Summary: "S", Body: corpoValido}},
		{"versão com mês inválido", legal.PublishInput{Kind: legal.KindTerms, Version: "2027-13-01", Title: "T", Summary: "S", Body: corpoValido}},
		{"versão já existente", legal.PublishInput{Kind: legal.KindTerms, Version: "2026-12-23", Title: "T", Summary: "S", Body: corpoValido}},
	}
	for _, caso := range casos {
		t.Run(caso.nome, func(t *testing.T) {
			if _, err := a.service.Publish(ctx, a.scope(), a.fixture.UserID, caso.entrada, a.trilha()); err == nil {
				removerVersao(t, a.admin, caso.entrada.Kind, caso.entrada.Version)
				t.Fatal("publicação inválida deveria ser recusada")
			}
			atual, err := a.service.Current(ctx, legal.KindTerms)
			if err != nil {
				t.Fatalf("o documento vigente precisa continuar íntegro: %v", err)
			}
			if atual.Version != "2026-12-23" {
				t.Fatalf("a recusa não pode aposentar a versão vigente (agora %s)", atual.Version)
			}
		})
	}
}

func TestConsentimentoDeCookiesCobreTodasAsDecisoes(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()

	casos := []struct {
		decisao      string
		preferencias bool
		valido       bool
	}{
		{legal.DecisionAcceptedAll, true, true},
		{legal.DecisionRejectedOptional, false, true},
		{legal.DecisionCustom, true, true},
		{legal.DecisionCustom, false, true},
		{legal.DecisionWithdrawn, false, true},
		{legal.DecisionAcceptedAll, false, false},
		{legal.DecisionRejectedOptional, true, false},
		{legal.DecisionWithdrawn, true, false},
		{"consentido", true, false},
		{"", false, false},
		{"ACCEPTED_ALL", true, false},
	}
	for _, caso := range casos {
		nome := fmt.Sprintf("%s/preferencias=%v", caso.decisao, caso.preferencias)
		t.Run(nome, func(t *testing.T) {
			visitante := uuid.New()
			t.Cleanup(func() { removerConsentimento(t, a.admin, visitante) })
			consentimento, err := a.service.RecordCookieConsent(ctx, legal.ConsentInput{
				VisitorID: visitante, Decision: caso.decisao, Preferences: caso.preferencias,
			}, a.trilha())
			if !caso.valido {
				if !errors.Is(err, legal.ErrInvalidDecision) {
					t.Fatalf("esperava ErrInvalidDecision, veio %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("registro falhou: %v", err)
			}
			if !consentimento.Necessary {
				t.Fatal("a categoria necessária é sempre verdadeira")
			}
			if consentimento.Preferences != caso.preferencias {
				t.Fatal("a preferência gravada difere da manifestada")
			}
		})
	}
}

func TestConsentimentoNecessarioNaoPodeSerRecusadoNemPeloBanco(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	doc, _ := a.service.Current(ctx, legal.KindCookies)

	_, err := dbtest.App(t).Pool().Exec(ctx,
		`INSERT INTO cookie_consents (visitor_id, policy_id, policy_version, decision, necessary, preferences)
		 VALUES ($1, $2, $3, 'custom', false, false)`,
		uuid.New(), doc.ID, doc.Version)
	if err == nil {
		t.Fatal("o banco aceitou recusa de cookie estritamente necessário")
	}
	if !strings.Contains(err.Error(), "cookie_consents_necessary_check") {
		t.Fatalf("esperava violação de cookie_consents_necessary_check, veio: %v", err)
	}
}

func TestMudarDeIdeiaAposentaSemApagarHistorico(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	visitante := uuid.New()
	t.Cleanup(func() { removerConsentimento(t, a.admin, visitante) })

	sequencia := []struct {
		decisao      string
		preferencias bool
	}{
		{legal.DecisionAcceptedAll, true},
		{legal.DecisionRejectedOptional, false},
		{legal.DecisionCustom, true},
		{legal.DecisionWithdrawn, false},
	}
	for _, passo := range sequencia {
		if _, err := a.service.RecordCookieConsent(ctx, legal.ConsentInput{
			VisitorID: visitante, Decision: passo.decisao, Preferences: passo.preferencias,
		}, a.trilha()); err != nil {
			t.Fatalf("registro de %s falhou: %v", passo.decisao, err)
		}
	}

	historico, err := a.service.ConsentHistory(ctx, visitante)
	if err != nil {
		t.Fatalf("histórico falhou: %v", err)
	}
	if len(historico) != len(sequencia) {
		t.Fatalf("esperava %d linhas no histórico, encontrou %d", len(sequencia), len(historico))
	}
	vigentes := 0
	for _, linha := range historico {
		if linha.SupersededAt == nil {
			vigentes++
			if linha.Decision != legal.DecisionWithdrawn {
				t.Fatalf("a linha vigente deveria ser a última decisão, veio %q", linha.Decision)
			}
		}
	}
	if vigentes != 1 {
		t.Fatalf("esperava exatamente 1 linha vigente, encontrou %d", vigentes)
	}

	estado, err := a.service.CookieState(ctx, &visitante)
	if err != nil {
		t.Fatalf("estado falhou: %v", err)
	}
	if !estado.NeedsDecision {
		t.Fatal("consentimento revogado precisa voltar a pedir decisão")
	}
}

func TestConsentimentoAposentadoNaoPodeSerAlterado(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	visitante := uuid.New()
	t.Cleanup(func() { removerConsentimento(t, a.admin, visitante) })

	primeiro, err := a.service.RecordCookieConsent(ctx, legal.ConsentInput{
		VisitorID: visitante, Decision: legal.DecisionAcceptedAll, Preferences: true,
	}, a.trilha())
	if err != nil {
		t.Fatalf("registro falhou: %v", err)
	}
	if _, err := a.service.RecordCookieConsent(ctx, legal.ConsentInput{
		VisitorID: visitante, Decision: legal.DecisionRejectedOptional,
	}, a.trilha()); err != nil {
		t.Fatalf("segundo registro falhou: %v", err)
	}

	pool := dbtest.App(t).Pool()
	if _, err := pool.Exec(ctx,
		`UPDATE cookie_consents SET decision = 'accepted_all' WHERE id = $1`, primeiro.ID); err == nil {
		t.Fatal("linha de consentimento aposentada não pode ser alterada")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM cookie_consents WHERE id = $1`, primeiro.ID); err == nil {
		t.Fatal("linha de consentimento não pode ser apagada")
	}
}

func TestConsentimentoAnonimoNaoExigeAutenticacao(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	visitante := uuid.New()
	t.Cleanup(func() { removerConsentimento(t, a.admin, visitante) })

	consentimento, err := a.service.RecordCookieConsent(ctx, legal.ConsentInput{
		VisitorID: visitante, Decision: legal.DecisionRejectedOptional,
	}, ops.Entry{IP: "198.51.100.7", UserAgent: "visitante-anonimo/1.0"})
	if err != nil {
		t.Fatalf("visitante sem login precisa conseguir manifestar: %v", err)
	}
	if consentimento.UserID != nil {
		t.Fatal("consentimento anônimo não pode nascer vinculado a usuário")
	}
}

func TestCatalogoDeCookiesEFechadoEHonesto(t *testing.T) {
	categorias := legal.Catalog(refreshTTL)
	if len(categorias) != 2 {
		t.Fatalf("esperava 2 categorias, encontrou %d", len(categorias))
	}

	nomes := legal.CatalogNames(refreshTTL)
	esperados := map[string]bool{
		legal.RefreshCookieName: true,
		legal.VisitorCookieName: true,
		legal.ConsentCookieName: true,
		legal.ThemeStorageKey:   true,
	}
	if len(nomes) != len(esperados) {
		t.Fatalf("o catálogo tem %d itens e a lista fechada tem %d: item novo precisa entrar na política",
			len(nomes), len(esperados))
	}
	for _, nome := range nomes {
		if !esperados[nome] {
			t.Fatalf("item %q não consta da política de cookies", nome)
		}
	}

	for _, categoria := range categorias {
		if categoria.Effect == "" {
			t.Fatalf("categoria %q precisa declarar o efeito da recusa", categoria.Key)
		}
		for _, item := range categoria.Items {
			if item.Purpose == "" || item.Duration == "" {
				t.Fatalf("item %q precisa de finalidade e duração", item.Name)
			}
			if categoria.Optional == item.Essential {
				t.Fatalf("item %q: categoria opcional e item essencial não combinam", item.Name)
			}
			if item.Essential && item.Why == "" {
				t.Fatalf("item essencial %q precisa justificar por que não é opcional", item.Name)
			}
		}
	}

	if !strings.Contains(legal.Catalog(14 * 24 * time.Hour)[0].Items[0].Duration, "14 dias") {
		t.Fatal("a duração do cookie de sessão precisa refletir a configuração da instância")
	}
}

func TestPortaoDeAceiteBloqueiaEscritaELiberaLeitura(t *testing.T) {
	a := novoAmbiente(t)
	gin.SetMode(gin.TestMode)

	principal := &identity.Principal{UserID: a.fixture.UserID, Email: "teste@hermes.test", Unscoped: true}
	montar := func() *gin.Engine {
		router := gin.New()
		grupo := router.Group("/api/v1")
		grupo.Use(func(c *gin.Context) {
			c.Set("principal", principal)
			c.Next()
		})
		grupo.Use(legal.RequireAcceptance(a.service))
		grupo.GET("/clients", func(c *gin.Context) { c.Status(http.StatusOK) })
		grupo.POST("/clients", func(c *gin.Context) { c.Status(http.StatusCreated) })
		grupo.POST("/legal/acceptances", func(c *gin.Context) { c.Status(http.StatusCreated) })
		return router
	}
	router := montar()

	casos := []struct {
		metodo   string
		rota     string
		esperado int
	}{
		{http.MethodGet, "/api/v1/clients", http.StatusOK},
		{http.MethodPost, "/api/v1/clients", http.StatusForbidden},
		{http.MethodPost, "/api/v1/legal/acceptances", http.StatusCreated},
	}
	for _, caso := range casos {
		t.Run(caso.metodo+" "+caso.rota, func(t *testing.T) {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(caso.metodo, caso.rota, nil))
			if rec.Code != caso.esperado {
				t.Fatalf("esperava %d, veio %d (corpo: %s)", caso.esperado, rec.Code, rec.Body.String())
			}
		})
	}

	ctx := context.Background()
	for _, kind := range legal.Kinds() {
		doc, err := a.service.Current(ctx, kind)
		if err != nil {
			t.Fatalf("leitura de %s falhou: %v", kind, err)
		}
		if _, err := a.service.Accept(ctx, a.scope(), a.fixture.UserID, legal.AcceptInput{
			Kind: kind, Version: doc.Version, ContentSHA256: doc.ContentSHA256,
			Context: legal.ContextFirstAccess,
		}, a.trilha()); err != nil {
			t.Fatalf("aceite de %s falhou: %v", kind, err)
		}
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/clients", nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("depois do aceite a escrita precisa passar, veio %d (corpo: %s)", rec.Code, rec.Body.String())
	}
}

func TestTrilhaRegistraAceiteEConsentimento(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	doc, _ := a.service.Current(ctx, legal.KindPrivacy)

	if _, err := a.service.Accept(ctx, a.scope(), a.fixture.UserID, legal.AcceptInput{
		Kind: legal.KindPrivacy, Version: doc.Version, ContentSHA256: doc.ContentSHA256,
		Context: legal.ContextFirstAccess,
	}, a.trilha()); err != nil {
		t.Fatalf("aceite falhou: %v", err)
	}

	var acao, entidade string
	var depois map[string]any
	err := dbtest.App(t).InScope(ctx, a.scope(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT action, entity_type, after FROM activity_logs
			  WHERE actor_user_id = $1 AND action = 'legal.acceptance.recorded'
			  ORDER BY occurred_at DESC LIMIT 1`, a.fixture.UserID).Scan(&acao, &entidade, &depois)
	})
	if err != nil {
		t.Fatalf("a trilha precisa registrar o aceite: %v", err)
	}
	if entidade != "legal_acceptance" {
		t.Fatalf("entidade registrada %q", entidade)
	}
	if depois["content_sha256"] != doc.ContentSHA256 {
		t.Fatalf("a trilha precisa guardar o hash aceito, veio %v", depois["content_sha256"])
	}
}

func removerVersao(t *testing.T, admin *pgxpool.Pool, kind legal.Kind, version string) {
	t.Helper()
	ctx := context.Background()
	if _, err := admin.Exec(ctx,
		`ALTER TABLE legal_documents DISABLE TRIGGER legal_documents_guard`); err != nil {
		return
	}
	defer func() {
		_, _ = admin.Exec(ctx, `ALTER TABLE legal_documents ENABLE TRIGGER legal_documents_guard`)
	}()
	_, _ = admin.Exec(ctx,
		`DELETE FROM legal_acceptances WHERE document_id IN
		   (SELECT id FROM legal_documents WHERE kind = $1 AND version = $2)`, kind, version)
	_, _ = admin.Exec(ctx,
		`DELETE FROM legal_documents WHERE kind = $1 AND version = $2`, kind, version)
	_, _ = admin.Exec(ctx,
		`UPDATE legal_documents SET retired_at = NULL
		  WHERE kind = $1 AND retired_at IS NOT NULL
		    AND NOT EXISTS (SELECT 1 FROM legal_documents d2 WHERE d2.kind = $1 AND d2.retired_at IS NULL)`, kind)
}

func removerConsentimento(t *testing.T, admin *pgxpool.Pool, visitante uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	if _, err := admin.Exec(ctx,
		`ALTER TABLE cookie_consents DISABLE TRIGGER cookie_consents_guard`); err != nil {
		return
	}
	defer func() {
		_, _ = admin.Exec(ctx, `ALTER TABLE cookie_consents ENABLE TRIGGER cookie_consents_guard`)
	}()
	_, _ = admin.Exec(ctx, `DELETE FROM cookie_consents WHERE visitor_id = $1`, visitante)
}
