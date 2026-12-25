// Package contaazul é o adaptador da Conta Azul (ERP): parcelas de contas a receber e a pagar.
//
// Implementado a partir da documentação pública oficial (ver INVESTIGACAO.md nesta pasta) e aprovado na
// suíte de contrato contra um emulador HTTP. Nunca foi exercitado com credencial real: enquanto isso
// não acontecer, o catálogo o apresenta como "implementado, não validado com credencial real".
package contaazul

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

const (
	Key = "contaazul"

	apiURL       = "https://api-v2.contaazul.com"
	authorizeURL = "https://login.contaazul.com/#/oauth/authorize"
	oauthScope   = "openid profile aws.cognito.signin.user.admin"

	receivablesPath = "/v1/financeiro/eventos-financeiros/contas-a-receber/buscar"
	payablesPath    = "/v1/financeiro/eventos-financeiros/contas-a-pagar/buscar"
	tokenPath       = "/oauth/token"

	pageSize = 100
	// dueHorizonDays: o filtro de vencimento é obrigatório; parcelas que vencem depois de hoje também
	// interessam (recebíveis em aberto), então a janela de vencimento avança além do fim da leitura.
	dueHorizonDays = 730
	// maxChangeWindowDays é o intervalo máximo que a documentação aceita no filtro por data de alteração.
	maxChangeWindowDays = 365
)

// Options permite apontar o adaptador para outro servidor. Só os testes usam.
type Options struct {
	BaseURL string
	Client  provider.Doer
}

type Adapter struct {
	baseURL string
	client  provider.Doer
}

func New(opts Options) *Adapter {
	client := opts.Client
	if client == nil {
		client = provider.DefaultHTTPClient()
	}
	base := strings.TrimRight(opts.BaseURL, "/")
	if base == "" {
		base = apiURL
	}
	return &Adapter{baseURL: base, client: client}
}

func (a *Adapter) Descriptor() provider.Descriptor {
	return provider.Descriptor{
		Key:            Key,
		Name:           "Conta Azul",
		Category:       "ERP e gestão financeira",
		Description:    "Parcelas de contas a receber e de contas a pagar lançadas no ERP.",
		AuthType:       provider.AuthOAuth2,
		Implementation: provider.ImplUnvalidated,
		ImplementationNote: "Adaptador implementado conforme a documentação oficial e aprovado na suíte de contrato " +
			"contra um emulador. Não foi validado com credencial real da Conta Azul.",
		DocsURL:        "https://developers.contaazul.com/",
		InvestigatedAt: "2026-12-22",
		Credentials: []provider.CredentialSpec{
			{Kind: provider.CredOAuthClient, Label: "Aplicação OAuth", Required: true,
				Help: "client_id e client_secret da aplicação criada no Portal do Desenvolvedor da Conta Azul. " +
					"A URL de redirecionamento cadastrada na aplicação precisa ser exatamente a que o Hermes informa no assistente.",
				Fields: []provider.Field{
					{Key: provider.SecretClientID, Label: "client_id", Required: true, MinLength: 8},
					{Key: provider.SecretClientSecret, Label: "client_secret", Secret: true, Required: true, MinLength: 8},
				}},
		},
		Settings: []provider.Field{},
		Capabilities: provider.Caps(
			[]string{provider.CapTransactions, provider.CapHistoricalBackfill, provider.CapIncrementalCursor},
			map[string]string{
				provider.CapAccounts: "A API lista contas financeiras, mas o formato da resposta não pôde ser confirmado na " +
					"documentação consultada; a leitura não foi implementada.",
				provider.CapCharges:         "As cobranças do ERP aparecem como parcelas de contas a receber, sincronizadas pela capacidade Transações.",
				provider.CapFees:            "A API financeira consultada não expõe taxas de adquirência ou de gateway por transação.",
				provider.CapBankStatements:  "A API não oferece extrato bancário; as contas financeiras do ERP são registros de gestão, não extratos do banco.",
				provider.CapBalances:        "Existe consulta de saldo por conta financeira do ERP, mas ela depende da leitura de contas, que não foi implementada.",
				provider.CapSettlements:     "A listagem de parcelas informa valor pago e não pago, sem data de liquidação; não há leitura dedicada de baixas implementada.",
				provider.CapRefunds:         "A API financeira consultada não tem leitura de estornos.",
				provider.CapWebhooks:        "A Conta Azul informa oficialmente que não oferece webhooks; a atualização é por consulta periódica.",
				provider.CapWriteOperations: "Nenhuma operação de escrita no provedor é executada pelo Hermes nesta fase.",
			}),
		Resources: []provider.ResourceSpec{
			{Resource: provider.ResourceReceivables, Label: "Contas a receber (parcelas)", RecordType: provider.RecordTransaction},
			{Resource: provider.ResourcePayables, Label: "Contas a pagar (parcelas)", RecordType: provider.RecordTransaction},
		},
		Webhook: provider.WebhookSpec{Supported: false},
	}
}

func (a *Adapter) RateLimit() provider.RateLimitPolicy {
	// A documentação fixa 600 chamadas por minuto e 10 por segundo, por conta conectada do ERP.
	return provider.RateLimitPolicy{RequestsPerSecond: 5, Burst: 5}
}

func (a *Adapter) get(ctx context.Context, s provider.Session, path string, query url.Values, target any) error {
	token := s.Secret(provider.SecretAccessToken)
	if token == "" {
		return provider.ErrCredentialMissing
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+path+"?"+query.Encode(), nil)
	if err != nil {
		return &provider.ProtocolError{Detail: "requisição inválida"}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	res, err := provider.Call(a.client, req, s.SecretValues()...)
	if err != nil {
		return err
	}
	return provider.DecodeJSON(res.Body, target)
}

type searchPage struct {
	Total json.Number       `json:"itens_totais"`
	Items []json.RawMessage `json:"itens"`
}

func (a *Adapter) TestConnection(ctx context.Context, s provider.Session) (provider.ConnectionReport, error) {
	today := time.Now().In(txfilter.Location()).Format(time.DateOnly)
	query := url.Values{
		"pagina": {"1"}, "tamanho_pagina": {"10"},
		"data_vencimento_de": {today}, "data_vencimento_ate": {today},
	}
	var page searchPage
	if err := a.get(ctx, s, receivablesPath, query, &page); err != nil {
		return provider.ConnectionReport{}, err
	}
	return provider.ConnectionReport{
		Detail: "Consulta de contas a receber respondida pela Conta Azul com o token de acesso da empresa autorizada.",
	}, nil
}

func (a *Adapter) Fetch(ctx context.Context, s provider.Session, resource provider.Resource, w provider.Window,
	cursor string) (provider.Page, error) {
	var path string
	switch resource {
	case provider.ResourceReceivables:
		path = receivablesPath
	case provider.ResourcePayables:
		path = payablesPath
	default:
		return provider.Page{}, provider.ErrCapabilityUnsupported
	}
	pageNumber := 1
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 1 {
			return provider.Page{}, &provider.ProtocolError{Detail: "cursor de paginação inválido"}
		}
		pageNumber = n
	}
	loc := txfilter.Location()
	query := url.Values{
		"pagina":              {strconv.Itoa(pageNumber)},
		"tamanho_pagina":      {strconv.Itoa(pageSize)},
		"data_vencimento_de":  {w.From.In(loc).Format(time.DateOnly)},
		"data_vencimento_ate": {w.To.In(loc).AddDate(0, 0, dueHorizonDays).Format(time.DateOnly)},
	}
	// Leitura incremental: só o que foi alterado desde a marca d'água. Além do intervalo máximo que a
	// API aceita, o filtro é omitido e a janela inteira é relida (a identidade idempotente evita duplicar).
	if w.Since != nil && w.To.Sub(*w.Since) <= maxChangeWindowDays*24*time.Hour {
		query.Set("data_alteracao_de", w.Since.In(loc).Format("2006-01-02T15:04:05"))
		query.Set("data_alteracao_ate", w.To.In(loc).Format("2006-01-02T15:04:05"))
	}
	var list searchPage
	if err := a.get(ctx, s, path, query, &list); err != nil {
		return provider.Page{}, err
	}
	page := provider.Page{Records: make([]provider.RawRecord, 0, len(list.Items))}
	for _, raw := range list.Items {
		var head struct {
			ID string `json:"id"`
		}
		externalID := ""
		if err := provider.DecodeJSON(raw, &head); err == nil {
			externalID = strings.TrimSpace(head.ID)
		}
		if externalID == "" {
			return provider.Page{}, &provider.ProtocolError{Detail: "parcela sem identificador"}
		}
		page.Records = append(page.Records, provider.RawRecord{
			Resource: resource, RecordType: provider.RecordTransaction, ExternalID: externalID, Payload: raw,
		})
	}
	total, err := strconv.Atoi(strings.TrimSpace(list.Total.String()))
	if err != nil {
		return provider.Page{}, &provider.ProtocolError{Detail: "resposta sem o total de itens (itens_totais)"}
	}
	if len(list.Items) >= pageSize && pageNumber*pageSize < total {
		page.NextCursor = strconv.Itoa(pageNumber + 1)
	} else {
		to := w.To
		page.Watermark = &to
	}
	return page, nil
}

type party struct {
	Name string `json:"nome"`
}

type installment struct {
	ID          string      `json:"id"`
	Description string      `json:"descricao"`
	DueDate     string      `json:"data_vencimento"`
	Competence  string      `json:"data_competencia"`
	Status      string      `json:"status_traduzido"`
	Total       json.Number `json:"total"`
	Customer    *party      `json:"cliente"`
	Supplier    *party      `json:"fornecedor"`
}

// installmentStatus traduz status_traduzido. Os mesmos valores são documentados para receitas e despesas.
var installmentStatus = map[string]string{
	"EM_ABERTO":        "pending",
	"ATRASADO":         "pending",
	"RECEBIDO_PARCIAL": "pending",
	"RECEBIDO":         "settled",
	"PERDIDO":          "canceled",
	"RENEGOCIADO":      "canceled",
}

func (a *Adapter) Normalize(rec provider.RawRecord) (model.Normalized, error) {
	var direction, kind string
	switch rec.Resource {
	case provider.ResourceReceivables:
		direction, kind = "inflow", "charge"
	case provider.ResourcePayables:
		direction, kind = "outflow", "payment"
	default:
		return model.Normalized{}, provider.ErrCapabilityUnsupported
	}
	var p installment
	if err := provider.DecodeJSON(rec.Payload, &p); err != nil {
		return model.Normalized{}, provider.Reject("parcela ilegível")
	}
	amount, negative, ok, err := provider.Amount(p.Total)
	if err != nil {
		return model.Normalized{}, err
	}
	if !ok {
		return model.Normalized{}, provider.Reject("parcela sem valor total")
	}
	if negative {
		return model.Normalized{}, provider.Reject("parcela com valor total negativo")
	}
	status, known := installmentStatus[p.Status]
	if !known {
		return model.Normalized{}, provider.Reject("estado de parcela não previsto: %q", p.Status)
	}
	// O fato gerador é a competência; sem ela, o vencimento é a única data que a listagem informa.
	date := p.Competence
	if strings.TrimSpace(date) == "" {
		date = p.DueDate
	}
	at, err := provider.CivilDate(date, txfilter.Location())
	if err != nil {
		return model.Normalized{}, provider.Reject("parcela sem data de competência ou de vencimento legível")
	}
	externalID := strings.TrimSpace(p.ID)
	if externalID == "" {
		return model.Normalized{}, provider.Reject("parcela sem identificador")
	}
	n := model.Normalized{
		Target:         model.TargetTransactions,
		OccurredAt:     at.UTC().Format(time.RFC3339),
		CompetenceDate: at.Format(time.DateOnly),
		Direction:      direction,
		Kind:           kind,
		Status:         status,
		Amount:         amount,
		// A listagem não traz campo de moeda; o ERP opera em reais.
		Currency:    "BRL",
		Description: strings.TrimSpace(p.Description),
		ExternalID:  &externalID,
	}
	switch {
	case p.Customer != nil:
		n.CounterpartyName = provider.StringPtr(p.Customer.Name)
	case p.Supplier != nil:
		n.CounterpartyName = provider.StringPtr(p.Supplier.Name)
	}
	return n, nil
}

func (a *Adapter) VerifyWebhook(*http.Request, []byte, []byte, time.Time) error {
	return provider.ErrCapabilityUnsupported
}

func (a *Adapter) ParseWebhook([]byte) ([]provider.WebhookEvent, error) {
	return nil, provider.ErrCapabilityUnsupported
}

func (a *Adapter) AuthorizationURL(s provider.Session, state, redirectURI string) (string, error) {
	clientID := s.Secret(provider.SecretClientID)
	if clientID == "" {
		return "", provider.ErrCredentialMissing
	}
	query := url.Values{
		"response_type": {"code"},
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"state":         {state},
		"scope":         {oauthScope},
	}
	return authorizeURL + "?" + query.Encode(), nil
}

func (a *Adapter) Exchange(ctx context.Context, s provider.Session, code, redirectURI string) (provider.OAuthTokens, error) {
	return a.token(ctx, s, url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {redirectURI},
	}, code)
}

func (a *Adapter) Refresh(ctx context.Context, s provider.Session) (provider.OAuthTokens, error) {
	refresh := s.Secret(provider.SecretRefreshToken)
	if refresh == "" {
		return provider.OAuthTokens{}, provider.ErrAuthExpired
	}
	return a.token(ctx, s, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
	})
}

func (a *Adapter) token(ctx context.Context, s provider.Session, form url.Values, extraSecrets ...string) (provider.OAuthTokens, error) {
	clientID, clientSecret := s.Secret(provider.SecretClientID), s.Secret(provider.SecretClientSecret)
	if clientID == "" || clientSecret == "" {
		return provider.OAuthTokens{}, provider.ErrCredentialMissing
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+tokenPath, strings.NewReader(form.Encode()))
	if err != nil {
		return provider.OAuthTokens{}, &provider.ProtocolError{Detail: "requisição inválida"}
	}
	req.SetBasicAuth(clientID, clientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	secrets := append(s.SecretValues(), extraSecrets...)
	res, err := provider.Call(a.client, req, secrets...)
	if err != nil {
		// A falha de renovação vem como HTTP 400 com error=invalid_grant e error_subtype.
		if res != nil && res.Status == http.StatusBadRequest {
			var failure struct {
				Error   string `json:"error"`
				Subtype string `json:"error_subtype"`
			}
			_ = json.Unmarshal(res.Body, &failure)
			switch {
			case failure.Subtype == "invalid_client" || failure.Error == "invalid_client":
				return provider.OAuthTokens{}, provider.ErrUnauthorized
			case failure.Error == "invalid_grant":
				return provider.OAuthTokens{}, provider.ErrAuthExpired
			}
		}
		return provider.OAuthTokens{}, err
	}
	var granted struct {
		AccessToken  string      `json:"access_token"`
		RefreshToken string      `json:"refresh_token"`
		ExpiresIn    json.Number `json:"expires_in"`
	}
	if err := provider.DecodeJSON(res.Body, &granted); err != nil {
		return provider.OAuthTokens{}, err
	}
	seconds, err := strconv.Atoi(strings.TrimSpace(granted.ExpiresIn.String()))
	if granted.AccessToken == "" || granted.RefreshToken == "" || err != nil || seconds <= 0 {
		return provider.OAuthTokens{}, &provider.ProtocolError{Detail: "resposta de token incompleta"}
	}
	return provider.OAuthTokens{
		AccessToken:  granted.AccessToken,
		RefreshToken: granted.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(seconds) * time.Second),
	}, nil
}
