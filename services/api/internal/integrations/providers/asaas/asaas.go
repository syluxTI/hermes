// Package asaas é o adaptador do Asaas (cobrança e conta de pagamento).
//
// Implementado a partir da documentação pública oficial (ver INVESTIGACAO.md nesta pasta) e aprovado na
// suíte de contrato contra um emulador HTTP. Nunca foi exercitado com credencial real: enquanto isso
// não acontecer, o catálogo o apresenta como "implementado, não validado com credencial real".
package asaas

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
	Key = "asaas"

	EnvProduction = "production"
	EnvSandbox    = "sandbox"

	productionURL = "https://api.asaas.com/v3"
	sandboxURL    = "https://api-sandbox.asaas.com/v3"

	// pageSize é o máximo que a documentação aceita em limit.
	pageSize = 100
	// overlapDays: a listagem de cobranças não filtra por data de alteração; a leitura incremental
	// relê os últimos dias pela data de criação. O que mudar em cobrança mais antiga chega por webhook.
	overlapDays = 7

	webhookHeader = "asaas-access-token"
)

// Options permite apontar o adaptador para outro servidor. Só os testes usam: em produção os
// endereços são os oficiais e nunca vêm de entrada do usuário.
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
	return &Adapter{baseURL: strings.TrimRight(opts.BaseURL, "/"), client: client}
}

func (a *Adapter) Descriptor() provider.Descriptor {
	return provider.Descriptor{
		Key:            Key,
		Name:           "Asaas",
		Category:       "Cobrança e pagamentos",
		Description:    "Cobranças emitidas (boleto, Pix, cartão) e extrato da conta Asaas.",
		AuthType:       provider.AuthAPIKey,
		Implementation: provider.ImplUnvalidated,
		ImplementationNote: "Adaptador implementado conforme a documentação oficial e aprovado na suíte de contrato " +
			"contra um emulador. Não foi validado com credencial real do Asaas.",
		DocsURL:        "https://docs.asaas.com/",
		InvestigatedAt: "2026-12-22",
		Credentials: []provider.CredentialSpec{
			{Kind: provider.CredAPIKey, Label: "Chave de API", Required: true,
				Help: "Gerada no painel do Asaas, em Integrações. A chave de produção começa com $aact_prod_ e a de sandbox com $aact_hmlg_.",
				Fields: []provider.Field{
					{Key: provider.SecretAPIKey, Label: "Chave de API", Secret: true, Required: true, MinLength: 20},
				}},
			{Kind: provider.CredWebhookSecret, Label: "Token de autenticação do webhook", Required: false,
				Help: "O mesmo valor informado no campo de token ao cadastrar o webhook no Asaas. " +
					"O Asaas o envia no cabeçalho asaas-access-token de cada evento.",
				Fields: []provider.Field{
					{Key: provider.SecretWebhook, Label: "Token do webhook", Secret: true, Required: true, MinLength: 32},
				}},
		},
		Settings: []provider.Field{
			{Key: "environment", Label: "Ambiente", Required: true,
				Help: "A chave e o ambiente precisam ser do mesmo tipo; o Asaas recusa a combinação errada.",
				Options: []provider.Option{
					{Value: EnvProduction, Label: "Produção"},
					{Value: EnvSandbox, Label: "Sandbox (testes)"},
				}},
		},
		Capabilities: provider.Caps(
			[]string{provider.CapCharges, provider.CapBankStatements, provider.CapBalances, provider.CapWebhooks,
				provider.CapHistoricalBackfill},
			map[string]string{
				provider.CapAccounts:     "A API de leitura usada expõe uma única conta (a da chave); não há listagem de contas a sincronizar.",
				provider.CapTransactions: "No Asaas o registro de negócio é a cobrança; ela é sincronizada pela capacidade Cobranças.",
				provider.CapFees: "A cobrança traz só o valor líquido. As tarifas aparecem como lançamentos do extrato " +
					"e a ligação tarifa–cobrança ainda não é gravada como taxa por transação.",
				provider.CapSettlements: "A liquidação aparece como data na cobrança e como lançamento no extrato; não há leitura dedicada de liquidações.",
				provider.CapRefunds:     "Estornos chegam como estado da cobrança e como lançamento do extrato; não há leitura dedicada de estornos.",
				provider.CapIncrementalCursor: "A listagem de cobranças não tem filtro por data de alteração: cada sincronização relê os " +
					"últimos dias pela data de criação, e as mudanças de estado chegam por webhook.",
				provider.CapWriteOperations: "Nenhuma operação de escrita no provedor é executada pelo Hermes nesta fase.",
			}),
		Resources: []provider.ResourceSpec{
			{Resource: provider.ResourceCharges, Label: "Cobranças", RecordType: provider.RecordTransaction},
			{Resource: provider.ResourceStatements, Label: "Extrato da conta Asaas", RecordType: provider.RecordBankMovement,
				NeedsAccount: true},
		},
		Webhook: provider.WebhookSpec{
			Supported: true,
			Scheme:    "Token fixo no cabeçalho asaas-access-token",
			Help: "O Asaas não assina o corpo do evento: ele envia o token cadastrado no webhook. A repetição de " +
				"eventos é barrada pelo identificador do evento, como a documentação do Asaas orienta.",
		},
	}
}

func (a *Adapter) RateLimit() provider.RateLimitPolicy {
	// A documentação fixa cota de 25.000 requisições a cada 12 horas e 50 leituras concorrentes.
	return provider.RateLimitPolicy{RequestsPerSecond: 2, Burst: 4}
}

func (a *Adapter) base(s provider.Session) (string, error) {
	if a.baseURL != "" {
		return a.baseURL, nil
	}
	switch s.Setting("environment") {
	case EnvProduction:
		return productionURL, nil
	case EnvSandbox:
		return sandboxURL, nil
	}
	return "", &provider.ProtocolError{Detail: "ambiente do Asaas não definido na conexão (produção ou sandbox)"}
}

func (a *Adapter) get(ctx context.Context, s provider.Session, path string, query url.Values, target any) error {
	key := s.Secret(provider.SecretAPIKey)
	if key == "" {
		return provider.ErrCredentialMissing
	}
	base, err := a.base(s)
	if err != nil {
		return err
	}
	endpoint := base + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return &provider.ProtocolError{Detail: "requisição inválida"}
	}
	req.Header.Set("access_token", key)
	req.Header.Set("Accept", "application/json")
	res, err := provider.Call(a.client, req, s.SecretValues()...)
	if err != nil {
		return err
	}
	return provider.DecodeJSON(res.Body, target)
}

func (a *Adapter) TestConnection(ctx context.Context, s provider.Session) (provider.ConnectionReport, error) {
	var info struct {
		Name        string `json:"name"`
		CompanyName string `json:"companyName"`
		Status      string `json:"status"`
	}
	if err := a.get(ctx, s, "/myAccount/commercialInfo/", nil, &info); err != nil {
		return provider.ConnectionReport{}, err
	}
	label := strings.TrimSpace(info.CompanyName)
	if label == "" {
		label = strings.TrimSpace(info.Name)
	}
	return provider.ConnectionReport{
		AccountLabel: label,
		Detail:       "Dados comerciais da conta Asaas consultados com a chave informada.",
	}, nil
}

type listPage struct {
	HasMore    bool              `json:"hasMore"`
	TotalCount json.Number       `json:"totalCount"`
	Limit      json.Number       `json:"limit"`
	Offset     json.Number       `json:"offset"`
	Data       []json.RawMessage `json:"data"`
}

func (a *Adapter) Fetch(ctx context.Context, s provider.Session, resource provider.Resource, w provider.Window,
	cursor string) (provider.Page, error) {
	offset := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 {
			return provider.Page{}, &provider.ProtocolError{Detail: "cursor de paginação inválido"}
		}
		offset = n
	}
	loc := txfilter.Location()
	from := w.From
	if w.Since != nil {
		from = w.Since.AddDate(0, 0, -overlapDays)
	}
	query := url.Values{"offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(pageSize)}}
	var path, recordType string
	switch resource {
	case provider.ResourceCharges:
		path, recordType = "/payments", provider.RecordTransaction
		query.Set("dateCreated[ge]", from.In(loc).Format(time.DateOnly))
		query.Set("dateCreated[le]", w.To.In(loc).Format(time.DateOnly))
	case provider.ResourceStatements:
		path, recordType = "/financialTransactions", provider.RecordBankMovement
		query.Set("startDate", from.In(loc).Format(time.DateOnly))
		query.Set("finishDate", w.To.In(loc).Format(time.DateOnly))
		query.Set("order", "asc")
	default:
		return provider.Page{}, provider.ErrCapabilityUnsupported
	}
	var list listPage
	if err := a.get(ctx, s, path, query, &list); err != nil {
		return provider.Page{}, err
	}
	if _, err := strconv.Atoi(strings.TrimSpace(list.TotalCount.String())); err != nil {
		return provider.Page{}, &provider.ProtocolError{Detail: "resposta sem o total de itens (totalCount): não é a listagem documentada"}
	}
	page := provider.Page{Records: make([]provider.RawRecord, 0, len(list.Data))}
	for i, raw := range list.Data {
		var head struct {
			ID string `json:"id"`
		}
		externalID := ""
		if err := provider.DecodeJSON(raw, &head); err == nil {
			externalID = strings.TrimSpace(head.ID)
		}
		if externalID == "" {
			return provider.Page{}, &provider.ProtocolError{Detail: "item da listagem sem identificador"}
		}
		rec := provider.RawRecord{Resource: resource, RecordType: recordType, ExternalID: externalID, Payload: raw}
		if resource == provider.ResourceStatements {
			rec.Sequence = int64(offset + i + 1)
		}
		page.Records = append(page.Records, rec)
	}
	if list.HasMore && len(list.Data) > 0 {
		page.NextCursor = strconv.Itoa(offset + len(list.Data))
	} else {
		to := w.To
		page.Watermark = &to
	}
	return page, nil
}

type payment struct {
	ID                string      `json:"id"`
	DateCreated       string      `json:"dateCreated"`
	Value             json.Number `json:"value"`
	NetValue          json.Number `json:"netValue"`
	Description       string      `json:"description"`
	Status            string      `json:"status"`
	PaymentDate       string      `json:"paymentDate"`
	InstallmentNumber json.Number `json:"installmentNumber"`
	InvoiceNumber     string      `json:"invoiceNumber"`
	ExternalReference string      `json:"externalReference"`
	Deleted           bool        `json:"deleted"`
}

// paymentStatus traduz o estado da cobrança. Estado que a documentação consultada não lista é
// recusado: classificar por palpite seria inventar a situação de um recebível.
var paymentStatus = map[string]string{
	"PENDING":                      "pending",
	"OVERDUE":                      "pending",
	"AWAITING_RISK_ANALYSIS":       "pending",
	"DUNNING_REQUESTED":            "pending",
	"CONFIRMED":                    "pending",
	"RECEIVED":                     "settled",
	"RECEIVED_IN_CASH":             "settled",
	"DUNNING_RECEIVED":             "settled",
	"REFUND_REQUESTED":             "settled",
	"REFUND_IN_PROGRESS":           "settled",
	"REFUNDED":                     "refunded",
	"CHARGEBACK_REQUESTED":         "disputed",
	"CHARGEBACK_DISPUTE":           "disputed",
	"AWAITING_CHARGEBACK_REVERSAL": "disputed",
}

func (a *Adapter) Normalize(rec provider.RawRecord) (model.Normalized, error) {
	switch rec.Resource {
	case provider.ResourceCharges:
		return normalizePayment(rec.Payload)
	case provider.ResourceStatements:
		return normalizeStatementEntry(rec.Payload)
	}
	return model.Normalized{}, provider.ErrCapabilityUnsupported
}

func normalizePayment(raw json.RawMessage) (model.Normalized, error) {
	var p payment
	if err := provider.DecodeJSON(raw, &p); err != nil {
		return model.Normalized{}, provider.Reject("cobrança ilegível")
	}
	amount, negative, ok, err := provider.Amount(p.Value)
	if err != nil {
		return model.Normalized{}, err
	}
	if !ok {
		return model.Normalized{}, provider.Reject("cobrança sem valor")
	}
	if negative {
		return model.Normalized{}, provider.Reject("cobrança com valor negativo")
	}
	loc := txfilter.Location()
	created, err := provider.CivilDate(p.DateCreated, loc)
	if err != nil {
		return model.Normalized{}, provider.Reject("cobrança sem data de criação legível")
	}
	status, known := paymentStatus[p.Status]
	if !known {
		return model.Normalized{}, provider.Reject("estado de cobrança não previsto: %q", p.Status)
	}
	if p.Deleted {
		status = "canceled"
	}
	externalID := strings.TrimSpace(p.ID)
	if externalID == "" {
		return model.Normalized{}, provider.Reject("cobrança sem identificador")
	}
	n := model.Normalized{
		Target:         model.TargetTransactions,
		OccurredAt:     created.UTC().Format(time.RFC3339),
		CompetenceDate: created.Format(time.DateOnly),
		Direction:      "inflow",
		Kind:           "charge",
		Status:         status,
		Amount:         amount,
		// A API do Asaas não traz campo de moeda; a conta de pagamento opera em reais.
		Currency:          "BRL",
		Description:       strings.TrimSpace(p.Description),
		ExternalID:        &externalID,
		ExternalReference: provider.StringPtr(p.ExternalReference),
		DocumentNumber:    provider.StringPtr(p.InvoiceNumber),
	}
	if net, netNegative, has, err := provider.Amount(p.NetValue); err != nil {
		return model.Normalized{}, err
	} else if has && !netNegative {
		n.NetAmount = &net
	}
	if strings.TrimSpace(p.PaymentDate) != "" {
		paid, err := provider.CivilDate(p.PaymentDate, loc)
		if err != nil {
			return model.Normalized{}, provider.Reject("data de pagamento ilegível")
		}
		settled := paid.UTC().Format(time.RFC3339)
		n.SettledAt = &settled
	}
	if text := strings.TrimSpace(p.InstallmentNumber.String()); text != "" {
		number, err := strconv.Atoi(text)
		if err != nil || number < 1 {
			return model.Normalized{}, provider.Reject("número de parcela ilegível: %q", text)
		}
		n.InstallmentNumber = &number
	}
	return n, nil
}

type statementEntry struct {
	ID          string      `json:"id"`
	Value       json.Number `json:"value"`
	Balance     json.Number `json:"balance"`
	Type        string      `json:"type"`
	Date        string      `json:"date"`
	Description string      `json:"description"`
	PaymentID   string      `json:"paymentId"`
}

func normalizeStatementEntry(raw json.RawMessage) (model.Normalized, error) {
	var e statementEntry
	if err := provider.DecodeJSON(raw, &e); err != nil {
		return model.Normalized{}, provider.Reject("lançamento de extrato ilegível")
	}
	amount, negative, ok, err := provider.Amount(e.Value)
	if err != nil {
		return model.Normalized{}, err
	}
	if !ok {
		return model.Normalized{}, provider.Reject("lançamento de extrato sem valor")
	}
	at, err := provider.CivilDate(e.Date, txfilter.Location())
	if err != nil {
		return model.Normalized{}, provider.Reject("lançamento de extrato sem data legível")
	}
	externalID := strings.TrimSpace(e.ID)
	if externalID == "" {
		return model.Normalized{}, provider.Reject("lançamento de extrato sem identificador")
	}
	n := model.Normalized{
		Target:            model.TargetBankStatement,
		OccurredAt:        at.UTC().Format(time.RFC3339),
		CompetenceDate:    at.Format(time.DateOnly),
		Direction:         "inflow",
		MovementType:      strings.TrimSpace(e.Type),
		Amount:            amount,
		Currency:          "BRL",
		Description:       strings.TrimSpace(e.Description),
		ExternalID:        &externalID,
		ExternalReference: provider.StringPtr(e.PaymentID),
	}
	if negative {
		n.Direction = "outflow"
	}
	if balance, balanceNegative, has, err := provider.Amount(e.Balance); err != nil {
		return model.Normalized{}, err
	} else if has {
		if balanceNegative {
			balance = "-" + balance
		}
		n.BalanceAfter = &balance
	}
	return n, nil
}

func (a *Adapter) VerifyWebhook(r *http.Request, _ []byte, secret []byte, _ time.Time) error {
	return provider.VerifySharedToken(secret, r.Header.Get(webhookHeader))
}

func (a *Adapter) ParseWebhook(body []byte) ([]provider.WebhookEvent, error) {
	var event struct {
		ID      string          `json:"id"`
		Event   string          `json:"event"`
		Payment json.RawMessage `json:"payment"`
	}
	if err := provider.DecodeJSON(body, &event); err != nil {
		return nil, err
	}
	if strings.TrimSpace(event.ID) == "" || strings.TrimSpace(event.Event) == "" {
		return nil, &provider.ProtocolError{Detail: "evento sem identificador ou sem tipo"}
	}
	out := provider.WebhookEvent{EventID: event.ID, EventType: event.Event}
	if strings.HasPrefix(event.Event, "PAYMENT_") && len(event.Payment) > 0 && string(event.Payment) != "null" {
		var head struct {
			ID string `json:"id"`
		}
		if err := provider.DecodeJSON(event.Payment, &head); err != nil || strings.TrimSpace(head.ID) == "" {
			return nil, &provider.ProtocolError{Detail: "evento de cobrança sem identificador da cobrança"}
		}
		out.Records = []provider.RawRecord{{
			Resource: provider.ResourceCharges, RecordType: provider.RecordTransaction,
			ExternalID: head.ID, Payload: event.Payment,
		}}
	}
	return []provider.WebhookEvent{out}, nil
}
