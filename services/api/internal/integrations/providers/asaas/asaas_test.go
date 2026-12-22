package asaas_test

import (
	"encoding/json"
	"testing"

	"github.com/sylux/hermes/services/api/internal/integrations/provider"
	"github.com/sylux/hermes/services/api/internal/integrations/provider/contracttest"
	"github.com/sylux/hermes/services/api/internal/integrations/providers/asaas"
	"github.com/sylux/hermes/services/api/internal/integrations/providers/asaas/asaastest"
)

func TestContract(t *testing.T) {
	contracttest.Run(t, contracttest.Harness{
		NewEmulator: func(t *testing.T) contracttest.Emulator { return asaastest.New(t) },
		NewAdapter:  func(baseURL string) provider.Adapter { return asaas.New(asaas.Options{BaseURL: baseURL}) },
	})
}

func normalize(t *testing.T, resource provider.Resource, payload string) (map[string]any, error) {
	t.Helper()
	n, err := asaas.New(asaas.Options{}).Normalize(provider.RawRecord{Resource: resource, ExternalID: "x", Payload: json.RawMessage(payload)})
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(n)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

// Estados e campos da cobrança, como a documentação os descreve.
func TestPaymentNormalization(t *testing.T) {
	cases := []struct{ status, want string }{
		{"PENDING", "pending"}, {"OVERDUE", "pending"}, {"CONFIRMED", "pending"},
		{"RECEIVED", "settled"}, {"RECEIVED_IN_CASH", "settled"}, {"REFUNDED", "refunded"},
		{"CHARGEBACK_REQUESTED", "disputed"}, {"CHARGEBACK_DISPUTE", "disputed"},
	}
	for _, c := range cases {
		n, err := normalize(t, provider.ResourceCharges,
			`{"id":"pay_1","dateCreated":"2026-02-03","value":1500.10,"netValue":1498.11,"status":"`+c.status+
				`","paymentDate":"2026-02-05","installmentNumber":2,"externalReference":"PED-9","description":" Mensalidade "}`)
		if err != nil {
			t.Fatalf("%s: %v", c.status, err)
		}
		if n["status"] != c.want {
			t.Fatalf("%s: estado %v, esperado %s", c.status, n["status"], c.want)
		}
		// 1500.10 chega como número JSON; a magnitude não pode virar 1500.1000000000001 nem perder o centavo.
		if n["amount"] != "1500.1" || n["net_amount"] != "1498.11" {
			t.Fatalf("valores %v / %v", n["amount"], n["net_amount"])
		}
		if n["occurred_at"] != "2026-02-03T03:00:00Z" || n["settled_at"] != "2026-02-05T03:00:00Z" {
			t.Fatalf("datas %v / %v", n["occurred_at"], n["settled_at"])
		}
		if n["installment_number"] != float64(2) || n["external_reference"] != "PED-9" || n["description"] != "Mensalidade" {
			t.Fatalf("campos complementares divergentes: %v", n)
		}
		if _, has := n["fee_amount"]; has {
			t.Fatal("a cobrança não declara a tarifa: fee_amount tem de ficar desconhecido, não calculado")
		}
	}

	n, err := normalize(t, provider.ResourceCharges, `{"id":"pay_1","dateCreated":"2026-02-03","value":10,"status":"PENDING","deleted":true}`)
	if err != nil || n["status"] != "canceled" {
		t.Fatalf("cobrança removida deveria ficar canceled: %v %v", n, err)
	}
	if _, has := n["net_amount"]; has {
		t.Fatal("valor líquido ausente não pode virar zero")
	}
	if _, has := n["settled_at"]; has {
		t.Fatal("data de pagamento ausente não pode ser preenchida")
	}

	for name, payload := range map[string]string{
		"estado desconhecido": `{"id":"pay_1","dateCreated":"2026-02-03","value":10,"status":"NOVO_ESTADO"}`,
		"sem valor":           `{"id":"pay_1","dateCreated":"2026-02-03","status":"PENDING"}`,
		"valor negativo":      `{"id":"pay_1","dateCreated":"2026-02-03","value":-5,"status":"PENDING"}`,
		"sete casas":          `{"id":"pay_1","dateCreated":"2026-02-03","value":1.0000001,"status":"PENDING"}`,
		"sem data":            `{"id":"pay_1","value":10,"status":"PENDING"}`,
	} {
		if _, err := normalize(t, provider.ResourceCharges, payload); err == nil {
			t.Fatalf("%s: deveria ser recusado", name)
		}
	}
}

func TestStatementNormalization(t *testing.T) {
	n, err := normalize(t, provider.ResourceStatements,
		`{"id":"ftn_1","value":-5.99,"balance":-12.50,"type":"TRANSFER_FEE","date":"2026-03-10","description":"Taxa","paymentId":"pay_7"}`)
	if err != nil {
		t.Fatal(err)
	}
	if n["direction"] != "outflow" || n["amount"] != "5.99" || n["balance_after"] != "-12.5" ||
		n["movement_type"] != "TRANSFER_FEE" || n["external_reference"] != "pay_7" || n["target"] != "bank_statement" {
		t.Fatalf("lançamento normalizado divergente: %v", n)
	}
	n, err = normalize(t, provider.ResourceStatements, `{"id":"ftn_2","value":10,"type":"PAYMENT_RECEIVED","date":"2026-03-10"}`)
	if err != nil || n["direction"] != "inflow" {
		t.Fatalf("crédito: %v %v", n, err)
	}
	if _, has := n["balance_after"]; has {
		t.Fatal("saldo ausente não pode virar zero")
	}
}

func TestWebhookWithoutPaymentYieldsNoRecord(t *testing.T) {
	events, err := asaas.New(asaas.Options{}).ParseWebhook([]byte(`{"id":"evt_1","event":"TRANSFER_DONE","transfer":{"id":"tra_1"}}`))
	if err != nil || len(events) != 1 || len(events[0].Records) != 0 {
		t.Fatalf("evento sem cobrança deveria ser aceito sem registros: %+v %v", events, err)
	}
}

func TestEnvironmentIsRequired(t *testing.T) {
	_, err := asaas.New(asaas.Options{}).TestConnection(t.Context(), provider.Session{
		Secrets: map[string]string{provider.SecretAPIKey: "chave-qualquer-de-teste-000000"}})
	if err == nil {
		t.Fatal("sem ambiente definido o adaptador não pode escolher um endereço por conta própria")
	}
}
