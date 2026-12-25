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
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/integrations/provider"
)

const (
	FieldAmount      = "amount"
	FieldDate        = "date"
	FieldExternalID  = "external_id"
	FieldStatus      = "status"
	FieldDescription = "description"
)

type PageSpec struct {
	Items     []json.RawMessage
	MorePages bool
	Total     *int
	Position  int
}

func Count(n int) *int { return &n }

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
	Record(resource provider.Resource, overrides map[string]string) json.RawMessage
	HasField(resource provider.Resource, field string) bool
	PageBody(resource provider.Resource, spec PageSpec) string
	// FailNext faz as próximas `times` requisições responderem com o status, cabeçalhos e corpo dados.
	FailNext(status int, header http.Header, body string, times int)
	Inject(fault Fault, times int)
	InjectAfter(skip int, fault Fault, times int)
	ClearFaults()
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

type Fault struct {
	Status int
	Header http.Header
	Body   string
	Raw    bool
	Cut    int
	Hang   bool
}

// Faults implementa a injeção de falhas e a contagem de requisições; os emuladores a embutem.
type Faults struct {
	mu       sync.Mutex
	requests int
	fault    Fault
	skip     int
	times    int
}

func (f *Faults) FailNext(status int, header http.Header, body string, times int) {
	f.Inject(Fault{Status: status, Header: header, Body: body}, times)
}

func (f *Faults) Inject(fault Fault, times int) { f.InjectAfter(0, fault, times) }

func (f *Faults) InjectAfter(skip int, fault Fault, times int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fault, f.skip, f.times = fault, skip, times
}

func (f *Faults) ClearFaults() { f.InjectAfter(0, Fault{}, 0) }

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
		fault, apply := f.fault, false
		if f.times > 0 {
			if f.skip > 0 {
				f.skip--
			} else {
				apply, f.times = true, f.times-1
			}
		}
		f.mu.Unlock()
		if !apply {
			next.ServeHTTP(w, r)
			return
		}
		switch {
		case fault.Hang:
			<-r.Context().Done()
		case fault.Raw || fault.Cut > 0:
			writeRaw(w, fault)
		default:
			for name, values := range fault.Header {
				for _, value := range values {
					w.Header().Add(name, value)
				}
			}
			status := fault.Status
			if status == 0 {
				status = http.StatusOK
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(fault.Body))
		}
	})
}

func writeRaw(w http.ResponseWriter, fault Fault) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	conn, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	status := fault.Status
	if status == 0 {
		status = http.StatusOK
	}
	fmt.Fprintf(buffered, "HTTP/1.1 %d %s\r\n", status, http.StatusText(status))
	for name, values := range fault.Header {
		for _, value := range values {
			fmt.Fprintf(buffered, "%s: %s\r\n", name, value)
		}
	}
	fmt.Fprint(buffered, "\r\n")
	body := fault.Body
	if fault.Cut > 0 && fault.Cut < len(body) {
		body = body[:fault.Cut]
	}
	_, _ = buffered.WriteString(body)
	_ = buffered.Flush()
}

func Header(pairs ...string) http.Header {
	out := http.Header{}
	for i := 0; i+1 < len(pairs); i += 2 {
		out.Add(pairs[i], pairs[i+1])
	}
	return out
}

func JSONHeader() http.Header { return Header("Content-Type", "application/json") }

func JoinRecords(items []json.RawMessage) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, string(item))
	}
	return strings.Join(parts, ",")
}

func Assemble(order []string, fields map[string]string, names map[string][]string, overrides map[string]string) json.RawMessage {
	values := make(map[string]string, len(fields))
	for key, value := range fields {
		values[key] = value
	}
	keys := append([]string(nil), order...)
	for canonical, raw := range overrides {
		targets, known := names[canonical]
		if !known {
			targets = []string{canonical}
		}
		for _, target := range targets {
			if _, exists := values[target]; !exists {
				keys = append(keys, target)
			}
			values[target] = raw
		}
	}
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		raw, ok := values[key]
		if !ok || raw == "" {
			continue
		}
		parts = append(parts, strconv.Quote(key)+":"+raw)
	}
	return json.RawMessage("{" + strings.Join(parts, ",") + "}")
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
	return FetchUpTo(ctx, a, s, resource, w, 10000)
}

func FetchUpTo(ctx context.Context, a provider.Adapter, s provider.Session, resource provider.Resource,
	w provider.Window, budget int) ([]provider.RawRecord, int, error) {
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
		if page.NextCursor == cursor {
			return out, pages, fmt.Errorf("o adaptador devolveu o mesmo cursor %q que recebeu; a paginação não avança", cursor)
		}
		if pages >= budget {
			return out, pages, fmt.Errorf("a leitura de %s não terminou em %d páginas: o adaptador não termina diante desta resposta",
				resource, budget)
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

func assertClass(t *testing.T, err error, transient bool) {
	t.Helper()
	if provider.Retryable(err) == transient {
		return
	}
	if transient {
		t.Fatalf("a falha deveria ser classificada como passageira e retomável, veio %T: %v", err, err)
	}
	t.Fatalf("a falha deveria ser classificada como permanente, veio %T: %v", err, err)
}

func assertRejected(t *testing.T, n model.Normalized, err error, what string) {
	t.Helper()
	var record *provider.RecordError
	if errors.As(err, &record) {
		if strings.TrimSpace(record.Reason) == "" {
			t.Fatalf("%s: registro recusado sem motivo declarado", what)
		}
		return
	}
	if err != nil {
		assertClass(t, err, false)
		return
	}
	t.Fatalf("%s: deveria ter sido recusado com motivo e virou %s %s em %s", what, n.Direction, n.Amount, n.CompetenceDate)
}

func sameAmount(got, want string) bool {
	left, errLeft := decimal.NewFromString(got)
	right, errRight := decimal.NewFromString(want)
	return errLeft == nil && errRight == nil && left.Equal(right)
}

func firstRecord(ctx context.Context, t *testing.T, e Emulator, a provider.Adapter, resource provider.Resource,
	payload json.RawMessage) (provider.RawRecord, error) {
	t.Helper()
	e.Inject(Fault{Status: http.StatusOK, Header: JSONHeader(),
		Body: e.PageBody(resource, PageSpec{Items: []json.RawMessage{payload}})}, 1)
	defer e.ClearFaults()
	page, err := a.Fetch(ctx, e.Session(), resource, e.Window(), "")
	if err != nil {
		return provider.RawRecord{}, err
	}
	if len(page.Records) != 1 {
		return provider.RawRecord{}, fmt.Errorf("a página forjada tinha 1 item e vieram %d registros", len(page.Records))
	}
	return page.Records[0], nil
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

	t.Run("transporte: resposta fora do protocolo é recusada, nunca vira lista vazia", func(t *testing.T) {
		e, a, d := setup(t)
		resource := d.Resources[0].Resource
		e.Seed(resource, 3)
		s := e.Session()
		one := e.Record(resource, nil)
		page := e.PageBody(resource, PageSpec{Items: []json.RawMessage{one}})
		waf := `<!DOCTYPE html><html><head><title>Access Denied</title></head><body><h1>Request blocked</h1>` +
			`<p>Your request was blocked by our security rules. Reference #18.9f2c3b17.1771200000.1a2b3c</p></body></html>`
		cases := []struct {
			name      string
			fault     Fault
			transient bool
		}{
			{"corpo JSON truncado no meio", Fault{Status: http.StatusOK, Header: JSONHeader(), Body: page[:len(page)*2/3]}, false},
			{"corpo vazio com HTTP 200", Fault{Status: http.StatusOK, Header: JSONHeader()}, false},
			{"só espaços em branco com HTTP 200", Fault{Status: http.StatusOK, Header: JSONHeader(), Body: "   \n  "}, false},
			{"HTTP 204 onde se espera lista", Fault{Status: http.StatusNoContent}, false},
			{"página de WAF em text/html com HTTP 200",
				Fault{Status: http.StatusOK, Header: Header("Content-Type", "text/html; charset=utf-8"), Body: waf}, false},
			{"objeto único onde se espera envelope de lista",
				Fault{Status: http.StatusOK, Header: JSONHeader(), Body: string(one)}, false},
			{"JSON null onde se espera envelope de lista",
				Fault{Status: http.StatusOK, Header: JSONHeader(), Body: "null"}, false},
			{"lista crua onde se espera envelope de lista",
				Fault{Status: http.StatusOK, Header: JSONHeader(), Body: "[" + string(one) + "]"}, false},
			{"texto onde se espera envelope de lista",
				Fault{Status: http.StatusOK, Header: JSONHeader(), Body: `"ok"`}, false},
			{"gzip declarado com corpo não comprimido",
				Fault{Status: http.StatusOK, Header: Header("Content-Type", "application/json", "Content-Encoding", "gzip"),
					Body: page}, true},
			{"Content-Length maior que o corpo",
				Fault{Status: http.StatusOK, Raw: true, Body: page,
					Header: Header("Content-Type", "application/json", "Content-Length", strconv.Itoa(len(page)+4096))}, true},
			{"conexão encerrada no meio da resposta",
				Fault{Status: http.StatusOK, Raw: true, Cut: len(page) / 2, Body: page,
					Header: Header("Content-Type", "application/json", "Content-Length", strconv.Itoa(len(page)))}, true},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				e.Inject(c.fault, 1)
				defer e.ClearFaults()
				got, err := a.Fetch(ctx, s, resource, e.Window(), "")
				if err == nil {
					t.Fatalf("a resposta foi aceita como leitura válida, com %d registro(s): "+
						"devolver página vazia aqui é inventar \"não há dados\"", len(got.Records))
				}
				assertNoSecret(t, err.Error(), s)
				assertClass(t, err, c.transient)
			})
		}
		records, _, err := FetchUpTo(ctx, a, s, resource, e.Window(), 10)
		if err != nil || len(records) != 3 {
			t.Fatalf("a leitura deveria voltar ao normal: %d registro(s), erro %v", len(records), err)
		}
	})

	t.Run("transporte: servidor que nunca responde termina quando o chamador cancela", func(t *testing.T) {
		e, a, d := setup(t)
		resource := d.Resources[0].Resource
		e.Seed(resource, 2)
		s := e.Session()
		e.Inject(Fault{Hang: true}, 1)
		defer e.ClearFaults()
		slow, cancelSlow := context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancelSlow()
		done := make(chan error, 1)
		go func() {
			_, err := a.Fetch(slow, s, resource, e.Window(), "")
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("uma resposta que nunca chegou foi tratada como leitura válida")
			}
			assertNoSecret(t, err.Error(), s)
			assertClass(t, err, true)
		case <-time.After(15 * time.Second):
			t.Fatal("a chamada não terminou 15 s depois de o contexto do chamador expirar: o adaptador ignora o cancelamento")
		}
	})

	t.Run("transporte: redirecionamento para outro host não é seguido nem reenvia a credencial", func(t *testing.T) {
		e, a, d := setup(t)
		resource := d.Resources[0].Resource
		e.Seed(resource, 2)
		s := e.Session()
		var trapped int64
		var leaked atomic.Value
		leaked.Store("")
		trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt64(&trapped, 1)
			received := r.Header.Get("Authorization") + " " + r.Header.Get("access_token") + " " + r.URL.RawQuery
			for _, secret := range s.SecretValues() {
				if strings.Contains(received, secret) {
					leaked.Store(secret)
				}
			}
			writeContractJSON(w, `{"ok":true}`)
		}))
		t.Cleanup(trap.Close)
		for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect,
			http.StatusPermanentRedirect} {
			e.Inject(Fault{Status: status, Header: Header("Location", trap.URL+"/outro-host")}, 1)
			_, err := a.Fetch(ctx, s, resource, e.Window(), "")
			if err == nil {
				t.Fatalf("HTTP %d foi tratado como leitura válida", status)
			}
			assertNoSecret(t, err.Error(), s)
			assertClass(t, err, false)
		}
		e.ClearFaults()
		if n := atomic.LoadInt64(&trapped); n != 0 {
			t.Fatalf("o adaptador seguiu o redirecionamento e falou %d vez(es) com um host que não escolheu", n)
		}
		if secret := leaked.Load().(string); secret != "" {
			t.Fatalf("a credencial foi reenviada ao host do redirecionamento: %q", secret)
		}
	})

	t.Run("transporte: resposta acima do limite aceito é recusada", func(t *testing.T) {
		e, a, d := setup(t)
		resource := d.Resources[0].Resource
		e.Seed(resource, 2)
		s := e.Session()
		huge := `{"recheio":"` + strings.Repeat("A", 16<<20) + `"}`
		e.Inject(Fault{Status: http.StatusOK, Header: JSONHeader(), Body: huge}, 1)
		defer e.ClearFaults()
		_, err := a.Fetch(ctx, s, resource, e.Window(), "")
		var protocol *provider.ProtocolError
		if !errors.As(err, &protocol) {
			t.Fatalf("payload acima do limite deveria devolver ProtocolError, veio %v", err)
		}
		assertNoSecret(t, err.Error(), s)
	})

	t.Run("códigos de status: cada um na sua classe", func(t *testing.T) {
		e, a, d := setup(t)
		resource := d.Resources[0].Resource
		e.Seed(resource, 3)
		s := e.Session()
		leak := `{"errors":[{"code":"erro","description":"credencial ` + strings.Join(s.SecretValues(), " ") +
			` recusada"}],"error":"erro","message":"detalhe do provedor"}`
		cases := []struct {
			name      string
			status    int
			body      string
			transient bool
			unauth    bool
		}{
			{"400 requisição recusada", http.StatusBadRequest, leak, false, false},
			{"401 credencial recusada", http.StatusUnauthorized, leak, false, true},
			{"403 acesso proibido", http.StatusForbidden, leak, false, true},
			{"403 em página de WAF", http.StatusForbidden, "<html><body>Forbidden</body></html>", false, true},
			{"404 em recurso declarado como suportado", http.StatusNotFound, leak, false, false},
			{"409 conflito", http.StatusConflict, leak, false, false},
			{"422 entidade não processável", http.StatusUnprocessableEntity, leak, false, false},
			{"500 erro interno do provedor", http.StatusInternalServerError, leak, true, false},
			{"502 gateway ruim sem corpo", http.StatusBadGateway, "", true, false},
			{"503 indisponível com corpo", http.StatusServiceUnavailable, leak, true, false},
			{"503 indisponível sem corpo", http.StatusServiceUnavailable, "", true, false},
			{"504 tempo esgotado no gateway", http.StatusGatewayTimeout, leak, true, false},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				e.Inject(Fault{Status: c.status, Header: JSONHeader(), Body: c.body}, 1)
				defer e.ClearFaults()
				_, err := a.Fetch(ctx, s, resource, e.Window(), "")
				if err == nil {
					t.Fatalf("HTTP %d foi tratado como leitura válida", c.status)
				}
				assertNoSecret(t, err.Error(), s)
				assertClass(t, err, c.transient)
				if c.unauth && !errors.Is(err, provider.ErrUnauthorized) {
					t.Fatalf("HTTP %d deveria devolver ErrUnauthorized, veio %v", c.status, err)
				}
				var transient *provider.TransientError
				if c.transient && !errors.As(err, &transient) {
					t.Fatalf("HTTP %d deveria devolver TransientError, veio %T", c.status, err)
				}
			})
		}
	})

	t.Run("429: o que o provedor pediu para esperar é lido como ele escreveu", func(t *testing.T) {
		e, a, d := setup(t)
		resource := d.Resources[0].Resource
		e.Seed(resource, 2)
		s := e.Session()
		future := time.Now().Add(45 * time.Second).UTC().Format(http.TimeFormat)
		past := time.Now().Add(-45 * time.Second).UTC().Format(http.TimeFormat)
		cases := []struct {
			name   string
			header http.Header
			low    time.Duration
			high   time.Duration
		}{
			{"em segundos", Header("Retry-After", "7"), 7 * time.Second, 7 * time.Second},
			{"em data HTTP no futuro", Header("Retry-After", future), 30 * time.Second, 50 * time.Second},
			{"em data HTTP no passado", Header("Retry-After", past), 0, 0},
			{"absurdo de um dia inteiro", Header("Retry-After", "86400"), 24 * time.Hour, 24 * time.Hour},
			{"negativo", Header("Retry-After", "-5"), 0, 0},
			{"ilegível", Header("Retry-After", "logo mais"), 0, 0},
			{"ausente", http.Header{}, 0, 0},
			{"só RateLimit-Reset", Header("RateLimit-Reset", "12"), 12 * time.Second, 12 * time.Second},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				header := c.header.Clone()
				header.Set("Content-Type", "application/json")
				e.Inject(Fault{Status: http.StatusTooManyRequests, Header: header,
					Body: `{"error":"rate_limited","key":"` + strings.Join(s.SecretValues(), " ") + `"}`}, 1)
				defer e.ClearFaults()
				_, err := a.Fetch(ctx, s, resource, e.Window(), "")
				var limited *provider.RateLimitedError
				if !errors.As(err, &limited) {
					t.Fatalf("esperado RateLimitedError, veio %v", err)
				}
				if limited.RetryAfter < c.low || limited.RetryAfter > c.high {
					t.Fatalf("espera lida como %s, esperada entre %s e %s", limited.RetryAfter, c.low, c.high)
				}
				assertNoSecret(t, err.Error(), s)
				assertClass(t, err, true)
			})
		}
	})

	t.Run("paginação torta termina sempre e não inventa registro", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			resource := spec.Resource
			t.Run(string(resource), func(t *testing.T) {
				e.Seed(resource, 150)
				s := e.Session()
				first, err := a.Fetch(ctx, s, resource, e.Window(), "")
				if err != nil {
					t.Fatal(err)
				}
				if first.NextCursor == "" || len(first.Records) == 0 {
					t.Fatalf("150 registros deveriam vir em mais de uma página: %d registro(s), cursor %q",
						len(first.Records), first.NextCursor)
				}
				seen := map[string]bool{}
				payloads := make([]json.RawMessage, 0, 3)
				for i, rec := range first.Records {
					seen[rec.ExternalID] = true
					if i < 3 {
						payloads = append(payloads, rec.Payload)
					}
				}
				forge := func(p PageSpec, times int) {
					e.Inject(Fault{Status: http.StatusOK, Header: JSONHeader(), Body: e.PageBody(resource, p)}, times)
				}

				t.Run("página repetindo identificador já visto", func(t *testing.T) {
					forge(PageSpec{Items: payloads, Position: 0}, 1)
					defer e.ClearFaults()
					page, err := a.Fetch(ctx, s, resource, e.Window(), first.NextCursor)
					if err != nil {
						t.Fatalf("repetir identificador não é motivo para derrubar a leitura: %v", err)
					}
					if len(page.Records) != len(payloads) {
						t.Fatalf("a página forjada tinha %d itens e vieram %d", len(payloads), len(page.Records))
					}
					for _, rec := range page.Records {
						if !seen[rec.ExternalID] {
							t.Fatalf("o adaptador entregou %q, que não estava na resposta", rec.ExternalID)
						}
					}
					if page.NextCursor == first.NextCursor {
						t.Fatalf("o adaptador devolveu o mesmo cursor %q que recebeu", first.NextCursor)
					}
				})

				t.Run("hasMore declarado com página sem itens termina", func(t *testing.T) {
					forge(PageSpec{MorePages: true}, 40)
					defer e.ClearFaults()
					records, pages, err := FetchUpTo(ctx, a, s, resource, e.Window(), 5)
					if err != nil {
						t.Fatalf("em %d página(s): %v", pages, err)
					}
					if len(records) != 0 {
						t.Fatalf("página sem itens não pode produzir %d registro(s)", len(records))
					}
				})

				t.Run("total declarado divergente do número de itens termina", func(t *testing.T) {
					forge(PageSpec{Items: payloads, Total: Count(999999)}, 60)
					defer e.ClearFaults()
					records, pages, err := FetchUpTo(ctx, a, s, resource, e.Window(), 50)
					if err != nil {
						t.Fatalf("em %d página(s): %v", pages, err)
					}
					for _, rec := range records {
						if !seen[rec.ExternalID] {
							t.Fatalf("o adaptador entregou %q, que não estava em nenhuma resposta", rec.ExternalID)
						}
					}
					if len(records) > pages*len(payloads) {
						t.Fatalf("%d registro(s) em %d página(s) de %d itens: o adaptador inventou registro",
							len(records), pages, len(payloads))
					}
				})

				t.Run("posição declarada andando para trás não faz o cursor recuar", func(t *testing.T) {
					forge(PageSpec{Items: payloads, MorePages: true, Position: 0}, 1)
					defer e.ClearFaults()
					page, err := a.Fetch(ctx, s, resource, e.Window(), first.NextCursor)
					if err != nil {
						t.Fatal(err)
					}
					if page.NextCursor == first.NextCursor {
						t.Fatalf("o adaptador repetiu o cursor %q que recebeu", first.NextCursor)
					}
					before, errBefore := strconv.Atoi(first.NextCursor)
					after, errAfter := strconv.Atoi(page.NextCursor)
					if errBefore == nil && errAfter == nil && after <= before {
						t.Fatalf("o cursor recuou de %d para %d porque o provedor declarou outra posição", before, after)
					}
				})

				t.Run("provedor que declara mais páginas para sempre é barrado pelo orçamento", func(t *testing.T) {
					forge(PageSpec{Items: payloads, MorePages: true, Total: Count(999999)}, 1000)
					defer e.ClearFaults()
					_, pages, err := FetchUpTo(ctx, a, s, resource, e.Window(), 6)
					if err == nil {
						return
					}
					if pages > 6 {
						t.Fatalf("o orçamento de 6 páginas foi estourado: %d páginas lidas", pages)
					}
					if !strings.Contains(err.Error(), "não termina") && !strings.Contains(err.Error(), "mesmo cursor") {
						t.Fatalf("a parada deveria dizer por que a leitura não terminou, veio: %v", err)
					}
				})

				t.Run("registro fora da janela pedida é entregue como veio, não descartado em silêncio", func(t *testing.T) {
					if !e.HasField(resource, FieldDate) {
						t.Skip("o provedor não informa data neste recurso")
					}
					outside := e.Record(resource, map[string]string{FieldDate: `"2019-07-04"`})
					rec, err := firstRecord(ctx, t, e, a, resource, outside)
					if err != nil {
						t.Fatalf("descartar registro fora da janela é esconder dado do provedor: %v", err)
					}
					n, err := a.Normalize(rec)
					if err != nil {
						t.Fatal(err)
					}
					if n.CompetenceDate != "2019-07-04" {
						t.Fatalf("a data do provedor virou %q: o adaptador moveu o registro para dentro da janela", n.CompetenceDate)
					}
				})

				e.ClearFaults()
				records, _, err := FetchUpTo(ctx, a, s, resource, e.Window(), 10)
				if err != nil || len(records) != 150 {
					t.Fatalf("depois das páginas tortas a leitura normal deveria voltar: %d registro(s), erro %v",
						len(records), err)
				}
			})
		}
	})

	t.Run("valor inesperado é recusado com motivo, nunca vira número inventado", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			if !e.HasField(spec.Resource, FieldAmount) {
				continue
			}
			resource, recordType := spec.Resource, spec.RecordType
			t.Run(string(resource), func(t *testing.T) {
				rejected := map[string]string{
					"vírgula decimal":             `"19,99"`,
					"separador de milhar":         `"1.234.567,89"`,
					"notação científica em texto": `"1,2e3"`,
					"mais de seis casas decimais": `19.9900001`,
					"acima da precisão aceita":    `1000000000000000.01`,
					"nulo":                        `null`,
					"texto vazio":                 `""`,
					"ausente":                     ``,
					"texto que não é número":      `"indefinido"`,
					"booleano no lugar do número": `true`,
					"objeto no lugar do número":   `{"valor":19.99}`,
					"lista no lugar do número":    `[19.99]`,
					"número com espaços em volta": `" 19.99 "`,
				}
				if recordType == provider.RecordTransaction {
					rejected["negativo onde se espera positivo"] = `-19.99`
				}
				for name, raw := range rejected {
					t.Run(name, func(t *testing.T) {
						payload := e.Record(resource, map[string]string{FieldAmount: raw})
						n, err := a.Normalize(provider.RawRecord{Resource: resource, RecordType: recordType,
							ExternalID: "registro-de-valor-torto", Payload: payload})
						assertRejected(t, n, err, name)
					})
				}
				exact := map[string]struct{ raw, want string }{
					"zero":                           {`0`, "0"},
					"notação científica exata":       {`1.999e2`, "199.9"},
					"zeros à direita":                {`19.990000`, "19.99"},
					"seis casas decimais":            {`19.999999`, "19.999999"},
					"inteiro sem casa decimal":       {`7`, "7"},
					"maior valor que cabe":           {`99999999999999.99`, "99999999999999.99"},
					"notação científica grande":      {`1.999E2`, "199.9"},
					"número entre aspas":             {`"19.99"`, "19.99"},
					"notação científica entre aspas": {`"1.999e2"`, "199.9"},
					"inteiro entre aspas":            {`"7"`, "7"},
				}
				for name, c := range exact {
					t.Run(name, func(t *testing.T) {
						payload := e.Record(resource, map[string]string{FieldAmount: c.raw})
						n, err := a.Normalize(provider.RawRecord{Resource: resource, RecordType: recordType,
							ExternalID: "registro-de-valor-exato", Payload: payload})
						if err != nil {
							var record *provider.RecordError
							if !errors.As(err, &record) {
								t.Fatal(err)
							}
							t.Skipf("o adaptador recusa %s: %s", c.raw, record.Reason)
						}
						if !sameAmount(n.Amount, c.want) {
							t.Fatalf("%s virou %q, esperado exatamente %s", c.raw, n.Amount, c.want)
						}
						if !amountPattern.MatchString(n.Amount) {
							t.Fatalf("%s virou %q, que não é magnitude decimal", c.raw, n.Amount)
						}
					})
				}
			})
		}
	})

	t.Run("data inesperada é recusada com motivo, nunca chutada", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			if !e.HasField(spec.Resource, FieldDate) {
				continue
			}
			resource, recordType := spec.Resource, spec.RecordType
			normalize := func(raw string) (model.Normalized, error) {
				return a.Normalize(provider.RawRecord{Resource: resource, RecordType: recordType,
					ExternalID: "registro-de-data-torta", Payload: e.Record(resource, map[string]string{FieldDate: raw})})
			}
			t.Run(string(resource), func(t *testing.T) {
				rejected := map[string]string{
					"formato alheio ao documentado": `"10/02/2026"`,
					"formato americano":             `"02-10-2026"`,
					"dia impossível":                `"2026-02-30"`,
					"mês impossível":                `"2026-13-01"`,
					"carimbo epoch em texto":        `"1770000000"`,
					"carimbo epoch em número":       `1770000000`,
					"só o ano":                      `"2026"`,
					"nulo":                          `null`,
					"texto vazio":                   `""`,
					"ausente":                       ``,
					"texto livre":                   `"ontem"`,
					"objeto no lugar da data":       `{"ano":2026}`,
				}
				for name, raw := range rejected {
					t.Run(name, func(t *testing.T) {
						n, err := normalize(raw)
						assertRejected(t, n, err, name)
					})
				}
				accepted := map[string]struct{ raw, want string }{
					"data civil documentada":                  {`"2026-02-03"`, "2026-02-03"},
					"data e hora sem fuso":                    {`"2026-02-03T09:00:00"`, "2026-02-03"},
					"data e hora separadas por espaço":        {`"2026-02-03 09:00:00"`, "2026-02-03"},
					"instante em UTC":                         {`"2026-02-03T23:00:00Z"`, "2026-02-03"},
					"instante em outro fuso vira o dia local": {`"2026-02-03T23:00:00-05:00"`, "2026-02-04"},
					"data futura absurda":                     {`"9999-12-31"`, "9999-12-31"},
					"data muito antiga":                       {`"1900-01-01"`, "1900-01-01"},
				}
				for name, c := range accepted {
					t.Run(name, func(t *testing.T) {
						n, err := normalize(c.raw)
						if err != nil {
							t.Fatalf("%s: %v", c.raw, err)
						}
						if n.CompetenceDate != c.want {
							t.Fatalf("%s virou competência %q, esperada %q", c.raw, n.CompetenceDate, c.want)
						}
						if _, err := time.Parse(time.RFC3339, n.OccurredAt); err != nil {
							t.Fatalf("%s virou occurred_at %q, ilegível", c.raw, n.OccurredAt)
						}
					})
				}
			})
		}
	})

	t.Run("moeda do registro normalizado é sempre ISO de três letras maiúsculas", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			payload := e.Record(spec.Resource, map[string]string{
				"currency": `"usd"`, "moeda": `""`, "currencyCode": `"XXX"`, "valor_em_moeda": `{"code":"eur"}`,
			})
			n, err := a.Normalize(provider.RawRecord{Resource: spec.Resource, RecordType: spec.RecordType,
				ExternalID: "registro-com-moeda-alheia", Payload: payload})
			if err != nil {
				t.Fatalf("%s: %v", spec.Resource, err)
			}
			if !currencyPattern.MatchString(n.Currency) {
				t.Fatalf("%s: moeda %q não é ISO de três letras maiúsculas", spec.Resource, n.Currency)
			}
		}
	})

	t.Run("campo extra desconhecido não muda o registro normalizado", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			base, err := a.Normalize(provider.RawRecord{Resource: spec.Resource, RecordType: spec.RecordType,
				ExternalID: "registro-base", Payload: e.Record(spec.Resource, nil)})
			if err != nil {
				t.Fatalf("%s: %v", spec.Resource, err)
			}
			extra, err := a.Normalize(provider.RawRecord{Resource: spec.Resource, RecordType: spec.RecordType,
				ExternalID: "registro-base", Payload: e.Record(spec.Resource, map[string]string{
					"_links":                 `{"self":"/v1/x/1"}`,
					"campo_novo_do_provedor": `{"a":[1,2,3],"b":null}`,
					"metadata":               `{"origem":"app"}`,
					"experimental_amount":    `999999.99`,
					"experimental_date":      `"1999-01-01"`,
					"experimental_direction": `"outflow"`,
					"experimental_status":    `"cancelado"`,
				})})
			if err != nil {
				t.Fatalf("%s: campo extra derrubou a normalização: %v", spec.Resource, err)
			}
			if !sameNormalized(base, extra) {
				t.Fatalf("%s: campo extra desconhecido mudou o registro normalizado", spec.Resource)
			}
		}
	})

	t.Run("texto do provedor atravessa intacto e byte nulo não é apagado em silêncio", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			if !e.HasField(spec.Resource, FieldDescription) {
				continue
			}
			resource, recordType := spec.Resource, spec.RecordType
			t.Run(string(resource), func(t *testing.T) {
				cases := map[string]string{
					"emoji":                   "Mensalidade 🧾 de março",
					"acentuação":              "Serviço de consultoria à vista, ação nº 3",
					"aspas e barra invertida": `Pedido "A\B" confirmado`,
					"quebra de linha":         "Primeira linha\nSegunda linha",
					"byte nulo":               "Taxa\x00extra",
					"texto muito longo":       strings.Repeat("descrição comprida ", 60000),
				}
				for name, text := range cases {
					t.Run(name, func(t *testing.T) {
						encoded, err := json.Marshal(text)
						if err != nil {
							t.Fatal(err)
						}
						n, err := a.Normalize(provider.RawRecord{Resource: resource, RecordType: recordType,
							ExternalID: "registro-de-texto", Payload: e.Record(resource,
								map[string]string{FieldDescription: string(encoded)})})
						if err != nil {
							assertRejected(t, n, err, name)
							return
						}
						if n.Description != strings.TrimSpace(text) {
							t.Fatalf("%s: a descrição foi alterada em silêncio (%d bytes vieram, %d saíram)",
								name, len(text), len(n.Description))
						}
					})
				}
			})
		}
	})

	t.Run("identificador externo inesperado", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			resource := spec.Resource
			if !e.HasField(resource, FieldExternalID) {
				continue
			}
			t.Run(string(resource), func(t *testing.T) {
				t.Run("vazio derruba a página em vez de virar registro sem identidade", func(t *testing.T) {
					for _, raw := range []string{`""`, `"   "`, `null`, ``, `123`, `{"id":"x"}`} {
						rec, err := firstRecord(ctx, t, e, a, resource, e.Record(resource,
							map[string]string{FieldExternalID: raw}))
						if err == nil {
							t.Fatalf("identificador %s virou o registro %q", raw, rec.ExternalID)
						}
						assertClass(t, err, false)
					}
				})
				t.Run("espaços em volta são aparados para a identidade não depender deles", func(t *testing.T) {
					rec, err := firstRecord(ctx, t, e, a, resource, e.Record(resource,
						map[string]string{FieldExternalID: `"  id-com-espacos-0001  "`}))
					if err != nil {
						t.Fatal(err)
					}
					if rec.ExternalID != "id-com-espacos-0001" {
						t.Fatalf("o identificador veio %q: o mesmo registro com e sem espaços viraria duas identidades",
							rec.ExternalID)
					}
					n, err := a.Normalize(rec)
					if err != nil {
						t.Fatal(err)
					}
					if n.ExternalID == nil || *n.ExternalID != rec.ExternalID {
						t.Fatalf("Normalize não preservou o identificador do registro bruto: %v", n.ExternalID)
					}
				})
				t.Run("conteúdo estranho atravessa sem ser alterado em silêncio", func(t *testing.T) {
					for _, value := range []string{"id-com-controle--0001", "id-com-acento-ção-0001",
						"id-com-emoji-🧾-0001", strings.Repeat("i", 4096)} {
						encoded, err := json.Marshal(value)
						if err != nil {
							t.Fatal(err)
						}
						rec, err := firstRecord(ctx, t, e, a, resource, e.Record(resource,
							map[string]string{FieldExternalID: string(encoded)}))
						if err != nil {
							assertClass(t, err, false)
							continue
						}
						if rec.ExternalID != value {
							t.Fatalf("o identificador %q virou %q: alterar identidade em silêncio duplica registro",
								value, rec.ExternalID)
						}
						n, err := a.Normalize(rec)
						if err != nil {
							assertRejected(t, n, err, value)
							continue
						}
						if n.ExternalID == nil || *n.ExternalID != rec.ExternalID {
							t.Fatalf("Normalize não preservou o identificador %q", rec.ExternalID)
						}
					}
				})
			})
		}
	})

	t.Run("estado inesperado do registro é recusado com motivo", func(t *testing.T) {
		e, a, d := setup(t)
		for _, spec := range d.Resources {
			if !e.HasField(spec.Resource, FieldStatus) {
				continue
			}
			for name, raw := range map[string]string{
				"estado não documentado": `"ESTADO_QUE_NAO_EXISTE"`,
				"minúsculas":             `"pending"`,
				"texto vazio":            `""`,
				"nulo":                   `null`,
				"ausente":                ``,
				"número":                 `7`,
				"lista":                  `["EM_ABERTO"]`,
			} {
				payload := e.Record(spec.Resource, map[string]string{FieldStatus: raw})
				n, err := a.Normalize(provider.RawRecord{Resource: spec.Resource, RecordType: spec.RecordType,
					ExternalID: "registro-de-estado-torto", Payload: payload})
				assertRejected(t, n, err, string(spec.Resource)+": "+name)
			}
		}
	})

	t.Run("autenticação: 401 no meio da paginação é permanente e não perde o ponto de retomada", func(t *testing.T) {
		e, a, d := setup(t)
		resource := d.Resources[0].Resource
		e.Seed(resource, 150)
		s := e.Session()
		first, err := a.Fetch(ctx, s, resource, e.Window(), "")
		if err != nil {
			t.Fatal(err)
		}
		if first.NextCursor == "" {
			t.Fatal("150 registros deveriam vir em mais de uma página")
		}
		leak := `{"errors":[{"description":"access_token ` + strings.Join(s.SecretValues(), " ") + ` expirado"}]}`
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			e.Inject(Fault{Status: status, Header: JSONHeader(), Body: leak}, 1)
			_, err = a.Fetch(ctx, s, resource, e.Window(), first.NextCursor)
			if !errors.Is(err, provider.ErrUnauthorized) {
				t.Fatalf("HTTP %d no meio da paginação deveria devolver ErrUnauthorized, veio %v", status, err)
			}
			assertClass(t, err, false)
			assertNoSecret(t, err.Error(), s)
		}
		e.ClearFaults()
		second, err := a.Fetch(ctx, s, resource, e.Window(), first.NextCursor)
		if err != nil {
			t.Fatalf("a retomada do mesmo cursor deveria funcionar: %v", err)
		}
		for _, rec := range second.Records {
			for _, earlier := range first.Records {
				if rec.ExternalID == earlier.ExternalID {
					t.Fatalf("a retomada releu o registro %q da primeira página", rec.ExternalID)
				}
			}
		}
	})

	t.Run("autenticação: token expirado no meio da sincronização e renovação que falha", func(t *testing.T) {
		e, a, d := setup(t)
		oauth, isOAuth := a.(provider.OAuthAdapter)
		if !isOAuth {
			t.Skip("provedor autenticado por chave de API: não há token a expirar no meio da leitura")
		}
		resource := d.Resources[0].Resource
		e.Seed(resource, 150)
		s := e.Session()
		first, err := a.Fetch(ctx, s, resource, e.Window(), "")
		if err != nil {
			t.Fatal(err)
		}
		e.ExpireAccess()
		if _, err := a.Fetch(ctx, s, resource, e.Window(), first.NextCursor); !errors.Is(err, provider.ErrUnauthorized) {
			t.Fatalf("token expirado no meio da paginação deveria devolver ErrUnauthorized, veio %v", err)
		}
		e.Inject(Fault{Status: http.StatusServiceUnavailable, Header: JSONHeader(), Body: `{"error":"unavailable"}`}, 1)
		_, err = oauth.Refresh(ctx, s)
		e.ClearFaults()
		var transient *provider.TransientError
		if !errors.As(err, &transient) {
			t.Fatalf("renovação que falhou por 503 deveria ser passageira, veio %v", err)
		}
		if errors.Is(err, provider.ErrAuthExpired) {
			t.Fatal("503 na renovação não pode ser lido como autorização revogada: isso pediria nova autorização sem motivo")
		}
		assertClass(t, err, true)
		assertNoSecret(t, err.Error(), s)
		for _, body := range []string{`{}`, `{"access_token":"a"}`, `{"access_token":"a","refresh_token":"b"}`,
			`{"access_token":"a","refresh_token":"b","expires_in":0}`,
			`{"access_token":"a","refresh_token":"b","expires_in":"logo"}`, `não é json`} {
			e.Inject(Fault{Status: http.StatusOK, Header: JSONHeader(), Body: body}, 1)
			tokens, err := oauth.Refresh(ctx, s)
			e.ClearFaults()
			if err == nil {
				t.Fatalf("resposta de token %s foi aceita e virou %+v", body, tokens)
			}
			assertClass(t, err, false)
			assertNoSecret(t, err.Error(), s)
		}
	})

	t.Run("política de limite de taxa declarada", func(t *testing.T) {
		_, a, _ := setup(t)
		policy := a.RateLimit()
		if policy.RequestsPerSecond <= 0 || policy.Burst < 1 {
			t.Fatalf("política de limite inválida: %+v", policy)
		}
	})
}

func writeContractJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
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
