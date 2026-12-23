package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/integrations/provider"
)

// fakeAdapter é o adaptador de referência dos testes do motor: entrega páginas roteirizadas e
// autentica webhooks por HMAC com carimbo de tempo, o esquema genérico do framework.
type fakeAdapter struct {
	mu sync.Mutex
	// pages é o conteúdo do recurso "transactions", uma fatia por página.
	pages [][]provider.RawRecord
	// failures é consumido a cada chamada de Fetch: erro não nulo é devolvido no lugar da página.
	failures []error
	calls    []string
	tests    int
	apiKey   string
}

const fakeKey = "refhmac"

func (f *fakeAdapter) Descriptor() provider.Descriptor {
	unavailable := map[string]string{}
	for _, key := range provider.CapabilityKeys {
		if key != provider.CapTransactions && key != provider.CapWebhooks && key != provider.CapHistoricalBackfill {
			unavailable[key] = "O provedor de referência dos testes não oferece esta capacidade."
		}
	}
	return provider.Descriptor{
		Key: fakeKey, Name: "Provedor de referência", Category: "Teste", Description: "Adaptador usado só nos testes.",
		AuthType: provider.AuthAPIKey, Implementation: provider.ImplUnvalidated,
		ImplementationNote: "Existe apenas nos testes automatizados.",
		Credentials: []provider.CredentialSpec{
			{Kind: provider.CredAPIKey, Label: "Chave", Required: true, Fields: []provider.Field{
				{Key: provider.SecretAPIKey, Label: "Chave", Secret: true, Required: true, MinLength: 8}}},
			{Kind: provider.CredWebhookSecret, Label: "Segredo do webhook", Fields: []provider.Field{
				{Key: provider.SecretWebhook, Label: "Segredo", Secret: true, Required: true, MinLength: 16}}},
		},
		Settings: []provider.Field{},
		Capabilities: provider.Caps([]string{provider.CapTransactions, provider.CapWebhooks, provider.CapHistoricalBackfill},
			unavailable),
		Resources: []provider.ResourceSpec{
			{Resource: provider.ResourceTransactions, Label: "Transações", RecordType: provider.RecordTransaction},
		},
		Webhook: provider.WebhookSpec{Supported: true, Scheme: "HMAC-SHA256 com carimbo de tempo"},
	}
}

func (f *fakeAdapter) TestConnection(_ context.Context, s provider.Session) (provider.ConnectionReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s.Secret(provider.SecretAPIKey) == "" {
		return provider.ConnectionReport{}, provider.ErrCredentialMissing
	}
	f.tests++
	if s.Secret(provider.SecretAPIKey) != f.apiKey {
		return provider.ConnectionReport{}, provider.ErrUnauthorized
	}
	return provider.ConnectionReport{AccountLabel: "Conta de referência", AccountID: "ref-1"}, nil
}

func (f *fakeAdapter) Fetch(_ context.Context, _ provider.Session, resource provider.Resource, w provider.Window,
	cursor string) (provider.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if resource != provider.ResourceTransactions {
		return provider.Page{}, provider.ErrCapabilityUnsupported
	}
	f.calls = append(f.calls, cursor)
	if len(f.failures) > 0 {
		err := f.failures[0]
		f.failures = f.failures[1:]
		if err != nil {
			return provider.Page{}, err
		}
	}
	index := 0
	if cursor != "" {
		index, _ = strconv.Atoi(cursor)
	}
	if index >= len(f.pages) {
		to := w.To
		return provider.Page{Watermark: &to}, nil
	}
	page := provider.Page{Records: f.pages[index]}
	if index+1 < len(f.pages) {
		page.NextCursor = strconv.Itoa(index + 1)
	} else {
		to := w.To
		page.Watermark = &to
	}
	return page, nil
}

func fakeRecord(id, amount, status string) provider.RawRecord {
	return provider.RawRecord{Resource: provider.ResourceTransactions, RecordType: provider.RecordTransaction, ExternalID: id,
		Payload: json.RawMessage(fmt.Sprintf(`{"id":%q,"amount":%q,"status":%q,"date":"2026-03-10"}`, id, amount, status))}
}

func (f *fakeAdapter) Normalize(rec provider.RawRecord) (model.Normalized, error) {
	var body struct {
		ID, Amount, Status, Date string
	}
	if err := json.Unmarshal(rec.Payload, &body); err != nil {
		return model.Normalized{}, provider.Reject("registro ilegível")
	}
	if body.Amount == "" {
		return model.Normalized{}, provider.Reject("registro %s sem valor", body.ID)
	}
	return model.Normalized{
		Target: model.TargetTransactions, OccurredAt: body.Date + "T15:00:00Z", CompetenceDate: body.Date,
		Direction: "inflow", Kind: "charge", Status: body.Status, Amount: body.Amount, Currency: "BRL",
		Description: "Registro de referência " + body.ID, ExternalID: provider.StringPtr(body.ID),
	}, nil
}

func (f *fakeAdapter) VerifyWebhook(r *http.Request, body []byte, secret []byte, now time.Time) error {
	return provider.VerifyHMAC(secret, r.Header.Get("X-Ref-Timestamp"), r.Header.Get("X-Ref-Signature"), body, now, 5*time.Minute)
}

func (f *fakeAdapter) ParseWebhook(body []byte) ([]provider.WebhookEvent, error) {
	var event struct {
		ID     string          `json:"id"`
		Type   string          `json:"type"`
		Record json.RawMessage `json:"record"`
	}
	if err := provider.DecodeJSON(body, &event); err != nil || strings.TrimSpace(event.ID) == "" {
		return nil, &provider.ProtocolError{Detail: "evento sem identificador"}
	}
	out := provider.WebhookEvent{EventID: event.ID, EventType: event.Type}
	if len(event.Record) > 0 {
		var head struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(event.Record, &head)
		out.Records = []provider.RawRecord{{Resource: provider.ResourceTransactions, RecordType: provider.RecordTransaction,
			ExternalID: head.ID, Payload: event.Record}}
	}
	return []provider.WebhookEvent{out}, nil
}

func (f *fakeAdapter) RateLimit() provider.RateLimitPolicy {
	return provider.RateLimitPolicy{RequestsPerSecond: 1000, Burst: 1000}
}
