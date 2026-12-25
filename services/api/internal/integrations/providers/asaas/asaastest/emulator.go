// Package asaastest emula a API do Asaas conforme a documentação oficial, para a suíte de contrato e
// para os testes do motor de sincronização. É apoio de teste: nenhum código de produção o importa.
package asaastest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/integrations/provider/contracttest"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

// APIKey é a chave que o emulador aceita, no formato de sandbox documentado.
const APIKey = "$aact_hmlg_000EmuladorHermesChaveDeTeste0000000000"

type item struct {
	id        string
	date      string
	amount    string
	direction string
	payload   json.RawMessage
}

type Emulator struct {
	contracttest.Faults
	server *httptest.Server

	mu    sync.Mutex
	items map[provider.Resource][]item
}

func New(t *testing.T) *Emulator {
	e := &Emulator{items: map[provider.Resource][]item{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/myAccount/commercialInfo/", e.auth(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"personType": "JURIDICA", "companyName": "Empresa Emulada Ltda", "status": "APPROVED"})
	}))
	mux.HandleFunc("/payments", e.auth(e.list(provider.ResourceCharges, "dateCreated[ge]", "dateCreated[le]")))
	mux.HandleFunc("/financialTransactions", e.auth(e.list(provider.ResourceStatements, "startDate", "finishDate")))
	e.server = httptest.NewServer(e.Wrap(mux))
	t.Cleanup(e.server.Close)
	return e
}

func (e *Emulator) URL() string { return e.server.URL }

func (e *Emulator) Session() provider.Session {
	return provider.Session{
		Secrets:  map[string]string{provider.SecretAPIKey: APIKey},
		Settings: map[string]string{"environment": "sandbox"},
	}
}

func (e *Emulator) Window() provider.Window {
	loc := txfilter.Location()
	return provider.Window{
		From: time.Date(2026, 1, 1, 0, 0, 0, 0, loc),
		To:   time.Date(2026, 3, 31, 23, 0, 0, 0, loc),
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]any{"errors": []map[string]string{{"code": code, "description": description}}})
}

func (e *Emulator) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch key := r.Header.Get("access_token"); {
		case key == "":
			fail(w, http.StatusUnauthorized, "access_token_not_found", "O cabeçalho de autenticação 'access_token' é obrigatório e não foi encontrado na requisição")
		case key != APIKey:
			fail(w, http.StatusUnauthorized, "invalid_access_token", "A chave de API fornecida é inválida")
		case r.Header.Get("User-Agent") == "":
			fail(w, http.StatusBadRequest, "invalid_user_agent", "O cabeçalho User-Agent é obrigatório")
		default:
			next(w, r)
		}
	}
}

func (e *Emulator) list(resource provider.Resource, fromParam, toParam string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		offset, _ := strconv.Atoi(query.Get("offset"))
		limit, err := strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || limit > 100 || offset < 0 {
			fail(w, http.StatusBadRequest, "invalid_action", "limit deve estar entre 1 e 100")
			return
		}
		from, to := query.Get(fromParam), query.Get(toParam)
		e.mu.Lock()
		var matched []json.RawMessage
		for _, it := range e.items[resource] {
			if (from == "" || it.date >= from) && (to == "" || it.date <= to) {
				matched = append(matched, it.payload)
			}
		}
		e.mu.Unlock()
		end := min(offset+limit, len(matched))
		data := []json.RawMessage{}
		if offset < len(matched) {
			data = matched[offset:end]
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"object": "list", "hasMore": end < len(matched), "totalCount": len(matched),
			"limit": limit, "offset": offset, "data": data,
		})
	}
}

func dateOf(i int) string {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i%80).Format(time.DateOnly)
}

// Payment monta uma cobrança no formato documentado. O valor entra como número JSON, com a grafia dada.
func Payment(id, date, value, status string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"object":"payment","id":%q,"dateCreated":%q,"customer":"cus_000005219613",`+
		`"subscription":null,"installment":null,"value":%s,"netValue":%s,"originalValue":null,"interestValue":null,`+
		`"description":"Cobrança emulada %s","billingType":"PIX","status":%q,"dueDate":%q,"paymentDate":null,`+
		`"clientPaymentDate":null,"installmentNumber":null,"invoiceNumber":"0001","externalReference":null,"deleted":false}`,
		id, date, value, value, id, status, date))
}

func (e *Emulator) Seed(resource provider.Resource, n int) {
	items := make([]item, 0, n)
	for i := 0; i < n; i++ {
		amount, date := contracttest.SampleAmount(i), dateOf(i)
		switch resource {
		case provider.ResourceCharges:
			id := fmt.Sprintf("pay_%012d", i+1)
			items = append(items, item{id: id, date: date, amount: amount, direction: "inflow",
				payload: Payment(id, date, amount, "PENDING")})
		case provider.ResourceStatements:
			id := fmt.Sprintf("ftn_%012d", i+1)
			signed, direction := amount, "inflow"
			if i%2 == 1 {
				signed, direction = "-"+amount, "outflow"
			}
			payload := json.RawMessage(fmt.Sprintf(`{"object":"financialTransaction","id":%q,"value":%s,"balance":%d.25,`+
				`"type":"PAYMENT_RECEIVED","date":%q,"description":"Lançamento emulado","paymentId":null}`, id, signed, 1000+i, date))
			items = append(items, item{id: id, date: date, amount: amount, direction: direction, payload: payload})
		}
	}
	e.mu.Lock()
	e.items[resource] = items
	e.mu.Unlock()
}

// Put acrescenta ou substitui uma cobrança, para os testes que simulam mudança de estado no provedor.
func (e *Emulator) Put(id, date, value, status string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	next := item{id: id, date: date, amount: value, direction: "inflow", payload: Payment(id, date, value, status)}
	for i, it := range e.items[provider.ResourceCharges] {
		if it.id == id {
			e.items[provider.ResourceCharges][i] = next
			return
		}
	}
	e.items[provider.ResourceCharges] = append(e.items[provider.ResourceCharges], next)
}

var fieldNames = map[provider.Resource]map[string][]string{
	provider.ResourceCharges: {
		contracttest.FieldAmount:      {"value"},
		contracttest.FieldDate:        {"dateCreated"},
		contracttest.FieldExternalID:  {"id"},
		contracttest.FieldStatus:      {"status"},
		contracttest.FieldDescription: {"description"},
	},
	provider.ResourceStatements: {
		contracttest.FieldAmount:      {"value"},
		contracttest.FieldDate:        {"date"},
		contracttest.FieldExternalID:  {"id"},
		contracttest.FieldDescription: {"description"},
	},
}

var recordShape = map[provider.Resource]struct {
	order  []string
	fields map[string]string
}{
	provider.ResourceCharges: {
		order: []string{"object", "id", "dateCreated", "customer", "subscription", "installment", "value", "netValue",
			"originalValue", "interestValue", "description", "billingType", "status", "dueDate", "paymentDate",
			"clientPaymentDate", "installmentNumber", "invoiceNumber", "externalReference", "deleted"},
		fields: map[string]string{
			"object": `"payment"`, "id": `"pay_000000000001"`, "dateCreated": `"2026-02-03"`,
			"customer": `"cus_000005219613"`, "subscription": `null`, "installment": `null`, "value": `19.99`,
			"netValue": `19.09`, "originalValue": `null`, "interestValue": `null`,
			"description": `"Cobrança emulada"`, "billingType": `"PIX"`, "status": `"PENDING"`,
			"dueDate": `"2026-02-10"`, "paymentDate": `null`, "clientPaymentDate": `null`,
			"installmentNumber": `null`, "invoiceNumber": `"0001"`, "externalReference": `null`, "deleted": `false`,
		},
	},
	provider.ResourceStatements: {
		order: []string{"object", "id", "value", "balance", "type", "date", "description", "paymentId"},
		fields: map[string]string{
			"object": `"financialTransaction"`, "id": `"ftn_000000000001"`, "value": `19.99`, "balance": `1000.25`,
			"type": `"PAYMENT_RECEIVED"`, "date": `"2026-02-03"`, "description": `"Lançamento emulado"`,
			"paymentId": `null`,
		},
	},
}

func (e *Emulator) Record(resource provider.Resource, overrides map[string]string) json.RawMessage {
	shape, ok := recordShape[resource]
	if !ok {
		return json.RawMessage(`{}`)
	}
	return contracttest.Assemble(shape.order, shape.fields, fieldNames[resource], overrides)
}

func (e *Emulator) HasField(resource provider.Resource, field string) bool {
	_, ok := fieldNames[resource][field]
	return ok
}

func (e *Emulator) PageBody(_ provider.Resource, spec contracttest.PageSpec) string {
	total := len(spec.Items)
	if spec.Total != nil {
		total = *spec.Total
	}
	return fmt.Sprintf(`{"object":"list","hasMore":%t,"totalCount":%d,"limit":100,"offset":%d,"data":[%s]}`,
		spec.MorePages, total, spec.Position, contracttest.JoinRecords(spec.Items))
}

func (e *Emulator) Expected(resource provider.Resource, externalID string) (string, string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, it := range e.items[resource] {
		if it.id == externalID {
			return it.amount, it.direction, true
		}
	}
	return "", "", false
}

// WebhookBody monta o corpo de um evento de cobrança no formato documentado.
func WebhookBody(eventID, eventType string, payment json.RawMessage) []byte {
	return []byte(fmt.Sprintf(`{"id":%q,"event":%q,"dateCreated":"2026-02-10 16:45:03","payment":%s}`, eventID, eventType, payment))
}

func (e *Emulator) Webhook(eventID string, secret []byte) (*http.Request, []byte, bool) {
	body := WebhookBody(eventID, "PAYMENT_RECEIVED", Payment("pay_webhook_0001", "2026-02-10", "150.75", "RECEIVED"))
	req, _ := http.NewRequest(http.MethodPost, "http://hermes.invalid/webhook", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("asaas-access-token", string(secret))
	return req, body, true
}

func (e *Emulator) ExpireAccess()  {}
func (e *Emulator) RevokeRefresh() {}
