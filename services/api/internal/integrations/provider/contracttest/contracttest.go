// Package contracttest é a suíte de contrato que todo adaptador de provedor tem de passar.
//
// Ela exercita o adaptador contra um servidor HTTP de teste que emula o provedor conforme a
// documentação oficial dele. Passar na suíte prova que o adaptador cumpre o contrato do Hermes diante
// do protocolo documentado; não prova nada sobre o provedor real — isso só uma credencial real prova.
package contracttest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/integrations/provider"
)

// Emulator é o provedor emulado. Cada pacote de provedor implementa o seu, fiel ao protocolo documentado.
type Emulator interface {
	URL() string
	// Session devolve uma sessão com credencial que o emulador aceita.
	Session() provider.Session
	// Window devolve a janela que contém os registros semeados.
	Window() provider.Window
	// Seed cria n registros determinísticos do recurso, substituindo os anteriores.
	Seed(resource provider.Resource, n int)
	// Expected devolve a magnitude decimal exata e o sentido do registro semeado.
	Expected(resource provider.Resource, externalID string) (amount, direction string, ok bool)
	// FailNext faz as próximas `times` requisições responderem com o status, cabeçalhos e corpo dados.
	FailNext(status int, header http.Header, body string, times int)
	// Requests conta as requisições recebidas.
	Requests() int
	// Webhook devolve uma requisição de evento autêntica para o segredo dado; ok=false se o provedor não envia webhooks.
	Webhook(eventID string, secret []byte) (req *http.Request, body []byte, ok bool)
	// ExpireAccess invalida o token de acesso atual (provedores OAuth).
	ExpireAccess()
	// RevokeRefresh invalida a renovação (provedores OAuth).
	RevokeRefresh()
}

// Harness liga a suíte a um provedor.
type Harness struct {
	NewEmulator func(t *testing.T) Emulator
	NewAdapter  func(baseURL string) provider.Adapter
}

// Faults implementa a injeção de falhas e a contagem de requisições; os emuladores a embutem.
type Faults struct {
	mu       sync.Mutex
	requests int
	status   int
	header   http.Header
	body     string
	times    int
}

func (f *Faults) FailNext(status int, header http.Header, body string, times int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.header, f.body, f.times = status, header, body, times
}

func (f *Faults) Requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

// Wrap conta a requisição e, havendo falha armada, responde com ela em vez de chamar o emulador.
func (f *Faults) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests++
		fail := f.times > 0
		status, header, body := f.status, f.header, f.body
		if fail {
			f.times--
		}
		f.mu.Unlock()
		if fail {
			for name, values := range header {
				for _, value := range values {
					w.Header().Add(name, value)
				}
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return
		}
		next.ServeHTTP(w, r)
	})
}

var (
	amountPattern   = regexp.MustCompile(`^\d{1,14}(\.\d{1,6})?$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
	allResources    = []provider.Resource{
		provider.ResourceAccounts, provider.ResourceTransactions, provider.ResourceCharges, provider.ResourceFees,
		provider.ResourceStatements, provider.ResourceReceivables, provider.ResourcePayables,
	}
)

// FetchAll percorre todas as páginas de um recurso.
func FetchAll(ctx context.Context, a provider.Adapter, s provider.Session, resource provider.Resource,
	w provider.Window) ([]provider.RawRecord, int, error) {
	var out []provider.RawRecord
	cursor, pages := "", 0
	for {
		page, err := a.Fetch(ctx, s, resource, w, cursor)
		if err != nil {
			return out, pages, err
		}
		pages++
		out = append(out, page.Records...)
		if page.NextCursor == "" {
			return out, pages, nil
		}
		if page.NextCursor == cursor || pages > 10000 {
			return out, pages, errors.New("paginação não avança")
		}
		cursor = page.NextCursor
	}
}

func tamper(s provider.Session) provider.Session {
	out := provider.Session{Secrets: map[string]string{}, Settings: s.Settings}
	for key, value := range s.Secrets {
		out.Secrets[key] = value + "-adulterado"
	}
	return out
}

func assertNoSecret(t *testing.T, text string, s provider.Session) {
	t.Helper()
	for _, secret := range s.SecretValues() {
		if strings.Contains(text, secret) {
			t.Fatalf("a mensagem de erro expõe um segredo da sessão: %q", text)
		}
	}
}

// Run executa a suíte de contrato.
func Run(t *testing.T, h Harness) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)

	setup := func(t *testing.T) (Emulator, provider.Adapter, provider.Descriptor) {
		t.Helper()
		e := h.NewEmulator(t)
		a := h.NewAdapter(e.URL())
		return e, a, a.Descriptor()
	}

	t.Run("descritor coerente e honesto", func(t *testing.T) {
		_, _, d := setup(t)
		if err := provider.ValidateDescriptor(d); err != nil {
			t.Fatal(err)
		}
		if d.Implementation != provider.ImplUnvalidated {
			t.Fatalf("adaptador sem credencial real deve se declarar %q, não %q", provider.ImplUnvalidated, d.Implementation)
		}
		if !strings.Contains(d.ImplementationNote, "Não foi validado com credencial real") {
			t.Fatalf("a nota de implementação precisa dizer que não houve validação real: %q", d.ImplementationNote)
		}
		if d.Supports(provider.CapWriteOperations) {
			t.Fatal("operações de escrita não podem estar habilitadas")
		}
		if len(d.Resources) == 0 {
			t.Fatal("adaptador sem nenhum recurso legível")
		}
		if d.DocsURL == "" || d.InvestigatedAt == "" {
			t.Fatal("descritor sem a documentação consultada e a data da consulta")
		}
	})

	t.Run("TestConnection falha sem credencial e não chama o provedor", func(t *testing.T) {
		e, a, _ := setup(t)
		_, err := a.TestConnection(ctx, provider.Session{Settings: e.Session().Settings})
		if !errors.Is(err, provider.ErrCredentialMissing) {
			t.Fatalf("esperado ErrCredentialMissing, veio %v", err)
		}
		if e.Requests() != 0 {
			t.Fatalf("o provedor foi chamado %d vez(es) sem credencial", e.Requests())
		}
	})

	t.Run("credencial inválida devolve erro tipado", func(t *testing.T) {
		e, a, _ := setup(t)
		bad := tamper(e.Session())
		_, err := a.TestConnection(ctx, bad)
		if !errors.Is(err, provider.ErrUnauthorized) {
			t.Fatalf("esperado ErrUnauthorized, veio %v", err)
		}
		assertNoSecret(t, err.Error(), bad)
	})

	t.Run("TestConnection com credencial válida faz chamada real", func(t *testing.T) {
		e, a, _ := setup(t)
		report, err := a.TestConnection(ctx, e.Session())
		if err != nil {
			t.Fatal(err)
		}
		if e.Requests() == 0 {
			t.Fatal("TestConnection não fez nenhuma requisição ao provedor")
		}
		if strings.TrimSpace(report.Detail) == "" {
			t.Fatal("relatório de conexão sem descrição do que foi consultado")
		}
	})

	t.Run("paginação percorre todas as páginas", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			e.Seed(spec.Resource, 250)
			records, pages, err := FetchAll(ctx, a, e.Session(), spec.Resource, e.Window())
			if err != nil {
				t.Fatalf("%s: %v", spec.Resource, err)
			}
			if len(records) != 250 {
				t.Fatalf("%s: esperados 250 registros, vieram %d", spec.Resource, len(records))
			}
			if pages < 2 {
				t.Fatalf("%s: 250 registros vieram em %d página(s); a paginação não foi exercitada", spec.Resource, pages)
			}
			seen := map[string]bool{}
			for _, rec := range records {
				if rec.ExternalID == "" || seen[rec.ExternalID] {
					t.Fatalf("%s: identificador externo vazio ou repetido: %q", spec.Resource, rec.ExternalID)
				}
				seen[rec.ExternalID] = true
				if !json.Valid(rec.Payload) {
					t.Fatalf("%s: payload bruto não é JSON", spec.Resource)
				}
				if rec.Resource != spec.Resource || rec.RecordType != spec.RecordType {
					t.Fatalf("%s: registro com recurso/tipo divergentes do descritor", spec.Resource)
				}
			}
		}
	})

	t.Run("recurso suportado sem dados devolve página vazia, não erro", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			e.Seed(spec.Resource, 0)
			records, _, err := FetchAll(ctx, a, e.Session(), spec.Resource, e.Window())
			if err != nil || len(records) != 0 {
				t.Fatalf("%s: esperado vazio sem erro, veio %d registro(s), erro %v", spec.Resource, len(records), err)
			}
		}
	})

	t.Run("reler a mesma janela reproduz os mesmos registros", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			e.Seed(spec.Resource, 120)
			first, _, err := FetchAll(ctx, a, e.Session(), spec.Resource, e.Window())
			if err != nil {
				t.Fatal(err)
			}
			second, _, err := FetchAll(ctx, a, e.Session(), spec.Resource, e.Window())
			if err != nil {
				t.Fatal(err)
			}
			if len(first) != len(second) {
				t.Fatalf("%s: %d registros na primeira leitura e %d na segunda", spec.Resource, len(first), len(second))
			}
			for i := range first {
				if first[i].ExternalID != second[i].ExternalID || string(first[i].Payload) != string(second[i].Payload) {
					t.Fatalf("%s: a segunda leitura divergiu no registro %d", spec.Resource, i)
				}
			}
		}
	})

	t.Run("normalização exata, sem float e sem valor inventado", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			e.Seed(spec.Resource, 40)
			records, _, err := FetchAll(ctx, a, e.Session(), spec.Resource, e.Window())
			if err != nil {
				t.Fatal(err)
			}
			for _, rec := range records {
				n, err := a.Normalize(rec)
				if err != nil {
					t.Fatalf("%s %s: %v", spec.Resource, rec.ExternalID, err)
				}
				again, err := a.Normalize(rec)
				if err != nil || !sameNormalized(n, again) {
					t.Fatalf("%s %s: normalização não é determinística", spec.Resource, rec.ExternalID)
				}
				amount, direction, ok := e.Expected(spec.Resource, rec.ExternalID)
				if !ok {
					t.Fatalf("%s %s: registro não semeado pelo emulador", spec.Resource, rec.ExternalID)
				}
				if n.Amount != amount || n.Direction != direction {
					t.Fatalf("%s %s: esperado %s %s, normalizado %s %s", spec.Resource, rec.ExternalID,
						direction, amount, n.Direction, n.Amount)
				}
				if !amountPattern.MatchString(n.Amount) {
					t.Fatalf("%s %s: valor %q não é magnitude decimal", spec.Resource, rec.ExternalID, n.Amount)
				}
				if !currencyPattern.MatchString(n.Currency) {
					t.Fatalf("%s %s: moeda %q inválida", spec.Resource, rec.ExternalID, n.Currency)
				}
				if _, err := time.Parse(time.RFC3339, n.OccurredAt); err != nil {
					t.Fatalf("%s %s: occurred_at %q inválido", spec.Resource, rec.ExternalID, n.OccurredAt)
				}
				if _, err := time.Parse(time.DateOnly, n.CompetenceDate); err != nil {
					t.Fatalf("%s %s: competence_date %q inválida", spec.Resource, rec.ExternalID, n.CompetenceDate)
				}
				if n.ExternalID == nil || *n.ExternalID != rec.ExternalID {
					t.Fatalf("%s %s: identificador externo não preservado", spec.Resource, rec.ExternalID)
				}
				wantTarget := model.TargetTransactions
				if spec.RecordType == provider.RecordBankMovement {
					wantTarget = model.TargetBankStatement
				}
				if n.Target != wantTarget {
					t.Fatalf("%s %s: destino %q diverge do tipo de registro", spec.Resource, rec.ExternalID, n.Target)
				}
			}
		}
	})

	t.Run("registro ilegível é recusado com motivo, não normalizado por palpite", func(t *testing.T) {
		_, a, d := setup(t)
		for _, spec := range d.Resources {
			_, err := a.Normalize(provider.RawRecord{Resource: spec.Resource, RecordType: spec.RecordType,
				ExternalID: "x", Payload: json.RawMessage(`{"id":"x"}`)})
			var rejected *provider.RecordError
			if !errors.As(err, &rejected) || strings.TrimSpace(rejected.Reason) == "" {
				t.Fatalf("%s: registro sem valor nem data deveria ser recusado com motivo, veio %v", spec.Resource, err)
			}
		}
	})

	t.Run("429 respeita Retry-After", func(t *testing.T) {
		e, a, d := setup(t)
		resource := d.Resources[0].Resource
		e.Seed(resource, 5)
		e.FailNext(http.StatusTooManyRequests, http.Header{"Retry-After": {"7"}}, `{"error":"rate_limited"}`, 1)
		_, err := a.Fetch(ctx, e.Session(), resource, e.Window(), "")
		var limited *provider.RateLimitedError
		if !errors.As(err, &limited) {
			t.Fatalf("esperado RateLimitedError, veio %v", err)
		}
		if limited.RetryAfter != 7*time.Second {
			t.Fatalf("Retry-After de 7 s lido como %s", limited.RetryAfter)
		}
		if _, err := a.Fetch(ctx, e.Session(), resource, e.Window(), ""); err != nil {
			t.Fatalf("depois do limite a leitura deveria voltar a funcionar: %v", err)
		}
	})

	t.Run("falha do provedor é transitória e não vaza segredo", func(t *testing.T) {
		e, a, d := setup(t)
		resource := d.Resources[0].Resource
		s := e.Session()
		leak := "erro interno; credencial recebida: " + strings.Join(s.SecretValues(), " ")
		e.FailNext(http.StatusInternalServerError, nil, leak, 1)
		_, err := a.Fetch(ctx, s, resource, e.Window(), "")
		var transient *provider.TransientError
		if !errors.As(err, &transient) {
			t.Fatalf("esperado TransientError, veio %v", err)
		}
		assertNoSecret(t, err.Error(), s)

		e.FailNext(http.StatusBadRequest, nil, leak, 1)
		_, err = a.Fetch(ctx, s, resource, e.Window(), "")
		var protocol *provider.ProtocolError
		if !errors.As(err, &protocol) {
			t.Fatalf("esperado ProtocolError para 400, veio %v", err)
		}
		assertNoSecret(t, err.Error(), s)
	})

	t.Run("capacidade não suportada devolve ErrCapabilityUnsupported", func(t *testing.T) {
		e, a, d := setup(t)
		for _, resource := range allResources {
			if d.HasResource(resource) {
				continue
			}
			before := e.Requests()
			_, err := a.Fetch(ctx, e.Session(), resource, e.Window(), "")
			if !errors.Is(err, provider.ErrCapabilityUnsupported) {
				t.Fatalf("%s: esperado ErrCapabilityUnsupported, veio %v", resource, err)
			}
			if e.Requests() != before {
				t.Fatalf("%s: o provedor foi chamado para um recurso não suportado", resource)
			}
			_, err = a.Normalize(provider.RawRecord{Resource: resource, Payload: json.RawMessage(`{}`)})
			if !errors.Is(err, provider.ErrCapabilityUnsupported) {
				t.Fatalf("%s: Normalize deveria recusar recurso não suportado, veio %v", resource, err)
			}
		}
	})

	t.Run("webhook: assinatura conferida antes de tudo", func(t *testing.T) {
		e, a, d := setup(t)
		secret := []byte("segredo-de-webhook-da-suite-de-contrato-0001")
		req, body, ok := e.Webhook("evento-contrato-1", secret)
		if !d.Webhook.Supported {
			if ok {
				t.Fatal("emulador envia webhook que o descritor declara não suportado")
			}
			probe, _ := http.NewRequest(http.MethodPost, "http://hermes.invalid/webhook", strings.NewReader("{}"))
			if err := a.VerifyWebhook(probe, []byte("{}"), secret, time.Now()); !errors.Is(err, provider.ErrCapabilityUnsupported) {
				t.Fatalf("VerifyWebhook deveria devolver ErrCapabilityUnsupported, veio %v", err)
			}
			if _, err := a.ParseWebhook([]byte("{}")); !errors.Is(err, provider.ErrCapabilityUnsupported) {
				t.Fatalf("ParseWebhook deveria devolver ErrCapabilityUnsupported, veio %v", err)
			}
			return
		}
		if !ok {
			t.Fatal("descritor declara webhooks e o emulador não os produz")
		}
		now := time.Now()
		if err := a.VerifyWebhook(req, body, secret, now); err != nil {
			t.Fatalf("webhook autêntico recusado: %v", err)
		}
		if err := a.VerifyWebhook(req, body, []byte("outro-segredo-que-nao-e-o-configurado-0002"), now); !errors.Is(err, provider.ErrInvalidSignature) {
			t.Fatalf("webhook com segredo errado deveria ser recusado, veio %v", err)
		}
		if err := a.VerifyWebhook(req, body, nil, now); !errors.Is(err, provider.ErrCredentialMissing) {
			t.Fatalf("sem segredo configurado nenhum webhook pode ser aceito, veio %v", err)
		}
		bare, _ := http.NewRequest(http.MethodPost, req.URL.String(), strings.NewReader(string(body)))
		if err := a.VerifyWebhook(bare, body, secret, now); !errors.Is(err, provider.ErrInvalidSignature) {
			t.Fatalf("webhook sem cabeçalho de autenticação deveria ser recusado, veio %v", err)
		}
		events, err := a.ParseWebhook(body)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 1 || events[0].EventID != "evento-contrato-1" || events[0].EventType == "" {
			t.Fatalf("evento decodificado sem identificador ou tipo: %+v", events)
		}
		for _, rec := range events[0].Records {
			if _, err := a.Normalize(rec); err != nil {
				t.Fatalf("registro do webhook não normaliza: %v", err)
			}
		}
		if _, err := a.ParseWebhook([]byte(`não é json`)); err == nil {
			t.Fatal("corpo ilegível deveria ser recusado")
		}
	})

	t.Run("token expirado: renovação e, se falhar, autorização expirada", func(t *testing.T) {
		e, a, d := setup(t)
		oauth, isOAuth := a.(provider.OAuthAdapter)
		if d.AuthType != provider.AuthOAuth2 {
			if isOAuth {
				t.Fatal("adaptador implementa OAuth sem declarar auth_type oauth2")
			}
			t.Skip("provedor autenticado por chave de API: não há token a renovar")
		}
		if !isOAuth {
			t.Fatal("auth_type oauth2 exige OAuthAdapter")
		}
		s := e.Session()
		link, err := oauth.AuthorizationURL(s, "estado-da-suite", "https://hermes.example/integracoes")
		if err != nil || !strings.Contains(link, "state=estado-da-suite") || !strings.Contains(link, "response_type=code") {
			t.Fatalf("URL de autorização sem state ou response_type: %q (%v)", link, err)
		}
		if strings.Contains(link, s.Secret(provider.SecretClientSecret)) {
			t.Fatal("a URL de autorização expõe o client_secret")
		}

		resource := d.Resources[0].Resource
		e.Seed(resource, 3)
		e.ExpireAccess()
		if _, err := a.Fetch(ctx, s, resource, e.Window(), ""); !errors.Is(err, provider.ErrUnauthorized) {
			t.Fatalf("token expirado deveria devolver ErrUnauthorized, veio %v", err)
		}
		tokens, err := oauth.Refresh(ctx, s)
		if err != nil {
			t.Fatalf("renovação falhou: %v", err)
		}
		if tokens.AccessToken == "" || tokens.RefreshToken == "" || !tokens.ExpiresAt.After(time.Now()) {
			t.Fatalf("renovação devolveu tokens incompletos")
		}
		if tokens.RefreshToken == s.Secret(provider.SecretRefreshToken) {
			t.Fatal("o provedor rotaciona o refresh_token; o adaptador devolveu o antigo")
		}
		renewed := provider.Session{Settings: s.Settings, Secrets: map[string]string{}}
		for key, value := range s.Secrets {
			renewed.Secrets[key] = value
		}
		renewed.Secrets[provider.SecretAccessToken] = tokens.AccessToken
		renewed.Secrets[provider.SecretRefreshToken] = tokens.RefreshToken
		if _, err := a.Fetch(ctx, renewed, resource, e.Window(), ""); err != nil {
			t.Fatalf("o token renovado deveria funcionar: %v", err)
		}
		// O refresh_token antigo já foi usado: o provedor o recusa.
		if _, err := oauth.Refresh(ctx, s); !errors.Is(err, provider.ErrAuthExpired) {
			t.Fatalf("refresh_token já usado deveria devolver ErrAuthExpired, veio %v", err)
		}
		e.RevokeRefresh()
		_, err = oauth.Refresh(ctx, renewed)
		if !errors.Is(err, provider.ErrAuthExpired) {
			t.Fatalf("acesso revogado deveria devolver ErrAuthExpired, veio %v", err)
		}
		assertNoSecret(t, err.Error(), renewed)
	})

	t.Run("política de limite de taxa declarada", func(t *testing.T) {
		_, a, _ := setup(t)
		policy := a.RateLimit()
		if policy.RequestsPerSecond <= 0 || policy.Burst < 1 {
			t.Fatalf("política de limite inválida: %+v", policy)
		}
	})
}

func sameNormalized(a, b model.Normalized) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return string(left) == string(right)
}

// sampleAmounts são valores de borda para a exatidão decimal: centavos, dízimas em binário, valores
// grandes e inteiros. Estão na grafia canônica (sem zeros à direita), que é a que o núcleo recebe.
var sampleAmounts = []string{"19.99", "0.07", "1234567.89", "100", "250.5", "0.1", "33.33", "0.01", "99999999.99", "7"}

// SampleAmount devolve o valor de borda do i-ésimo registro semeado.
func SampleAmount(i int) string {
	return sampleAmounts[i%len(sampleAmounts)]
}
