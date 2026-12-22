package contaazul_test

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/integrations/provider/contracttest"
	"github.com/sylux/hermes/services/api/internal/integrations/providers/contaazul"
	"github.com/sylux/hermes/services/api/internal/integrations/providers/contaazul/contaazultest"
)

func TestContract(t *testing.T) {
	contracttest.Run(t, contracttest.Harness{
		NewEmulator: func(t *testing.T) contracttest.Emulator { return contaazultest.New(t) },
		NewAdapter:  func(baseURL string) provider.Adapter { return contaazul.New(contaazul.Options{BaseURL: baseURL}) },
	})
}

func TestAuthorizationURLFollowsTheDocumentedShape(t *testing.T) {
	link, err := contaazul.New(contaazul.Options{}).AuthorizationURL(contaazultest.ClientSession(), "abc123", "https://hermes.example/integracoes")
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "https://login.contaazul.com/#/oauth/authorize?"
	if !strings.HasPrefix(link, prefix) {
		t.Fatalf("URL de autorização fora do endereço documentado: %s", link)
	}
	query, err := url.ParseQuery(strings.TrimPrefix(link, prefix))
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("response_type") != "code" || query.Get("client_id") != contaazultest.ClientID ||
		query.Get("redirect_uri") != "https://hermes.example/integracoes" || query.Get("state") != "abc123" ||
		query.Get("scope") != "openid profile aws.cognito.signin.user.admin" {
		t.Fatalf("parâmetros divergentes: %v", query)
	}
}

func TestCodeExchange(t *testing.T) {
	e := contaazultest.New(t)
	a := contaazul.New(contaazul.Options{BaseURL: e.URL()})
	tokens, err := a.Exchange(t.Context(), contaazultest.ClientSession(), contaazultest.AuthCode, "https://hermes.example/integracoes")
	if err != nil {
		t.Fatal(err)
	}
	if tokens.AccessToken == "" || tokens.RefreshToken == "" || time.Until(tokens.ExpiresAt) < 50*time.Minute {
		t.Fatalf("tokens incompletos ou validade diferente de 1 hora")
	}
	// O código vale uma vez.
	if _, err := a.Exchange(t.Context(), contaazultest.ClientSession(), contaazultest.AuthCode, "https://hermes.example/integracoes"); !errors.Is(err, provider.ErrAuthExpired) {
		t.Fatalf("código já usado deveria devolver ErrAuthExpired, veio %v", err)
	}
	bad := contaazultest.ClientSession()
	bad.Secrets[provider.SecretClientSecret] = "segredo-errado-000000"
	if _, err := a.Exchange(t.Context(), bad, contaazultest.AuthCode, "https://hermes.example/integracoes"); !errors.Is(err, provider.ErrUnauthorized) {
		t.Fatalf("client_secret errado deveria devolver ErrUnauthorized, veio %v", err)
	}
}

func TestInstallmentNormalization(t *testing.T) {
	a := contaazul.New(contaazul.Options{})
	norm := func(resource provider.Resource, payload string) (map[string]any, error) {
		n, err := a.Normalize(provider.RawRecord{Resource: resource, ExternalID: "x", Payload: json.RawMessage(payload)})
		if err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(n)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out, nil
	}
	n, err := norm(provider.ResourceReceivables, `{"id":"c6a2","descricao":"Venda de Produtos","data_vencimento":"2027-08-15",
		"status":"OVERDUE","status_traduzido":"RECEBIDO","total":781201.79,"nao_pago":0,"pago":781201.79,
		"data_competencia":"2027-07-16","cliente":{"id":"1","nome":"Maria da Silva"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if n["direction"] != "inflow" || n["kind"] != "charge" || n["status"] != "settled" || n["amount"] != "781201.79" ||
		n["competence_date"] != "2027-07-16" || n["occurred_at"] != "2027-07-16T03:00:00Z" || n["counterparty_name"] != "Maria da Silva" {
		t.Fatalf("parcela a receber divergente: %v", n)
	}
	for _, absent := range []string{"net_amount", "fee_amount", "settled_at"} {
		if _, has := n[absent]; has {
			t.Fatalf("%s não é informado pela listagem e não pode ser preenchido", absent)
		}
	}
	n, err = norm(provider.ResourcePayables, `{"id":"d1","descricao":"Aluguel","data_vencimento":"2026-02-10",
		"status_traduzido":"ATRASADO","total":3500,"fornecedor":{"id":"2","nome":"Imobiliária"}}`)
	if err != nil {
		t.Fatal(err)
	}
	// Sem competência, a única data que a listagem informa é o vencimento.
	if n["direction"] != "outflow" || n["kind"] != "payment" || n["status"] != "pending" || n["competence_date"] != "2026-02-10" ||
		n["counterparty_name"] != "Imobiliária" {
		t.Fatalf("parcela a pagar divergente: %v", n)
	}
	for name, payload := range map[string]string{
		"estado desconhecido": `{"id":"1","data_vencimento":"2026-02-10","status_traduzido":"OUTRO","total":1}`,
		"sem total":           `{"id":"1","data_vencimento":"2026-02-10","status_traduzido":"EM_ABERTO"}`,
		"sem data":            `{"id":"1","status_traduzido":"EM_ABERTO","total":1}`,
	} {
		if _, err := norm(provider.ResourceReceivables, payload); err == nil {
			t.Fatalf("%s: deveria ser recusado", name)
		}
	}
}

// A leitura incremental pede só o que mudou depois da marca d'água.
func TestIncrementalUsesChangeFilter(t *testing.T) {
	e := contaazultest.New(t)
	a := contaazul.New(contaazul.Options{BaseURL: e.URL()})
	e.Seed(provider.ResourceReceivables, 80)
	w := e.Window()
	since := w.From.AddDate(0, 0, 70)
	w.Since = &since
	records, _, err := contracttest.FetchAll(t.Context(), a, e.Session(), provider.ResourceReceivables, w)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 10 {
		t.Fatalf("esperadas as 10 parcelas alteradas depois da marca d'água, vieram %d", len(records))
	}
}
