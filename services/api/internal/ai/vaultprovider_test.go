package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type fakeSecretSource struct {
	mu  sync.Mutex
	key string
	err error
}

func (f *fakeSecretSource) set(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.key = key
}

func (f *fakeSecretSource) Secret(_ context.Context, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if key != CredentialKey {
		return "", errors.New("chave inesperada: " + key)
	}
	return f.key, f.err
}

func TestVaultProviderAcompanhaOCofreSemReiniciar(t *testing.T) {
	received := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Get("x-api-key")
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","model":"m","content":[{"type":"text","text":"{}"}],
			"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()

	source := &fakeSecretSource{}
	provider := NewVaultProvider(source, AnthropicOptions{BaseURL: server.URL})
	gate, ok := provider.(ProviderGate)
	if !ok {
		t.Fatal("o provedor do cofre precisa responder Configured")
	}
	ctx := context.Background()
	req := ProviderRequest{Model: "m", MaxTokens: 1024, System: "s", User: "u", Schema: json.RawMessage(`{}`)}

	if gate.Configured(ctx) {
		t.Fatal("sem chave no cofre o provedor não pode se dizer configurado")
	}
	var perr *ProviderError
	if _, err := provider.Complete(ctx, req); !errors.As(err, &perr) || perr.Type != "credential_missing" {
		t.Fatalf("sem chave a chamada deveria falhar por credencial ausente: %v", err)
	}
	select {
	case key := <-received:
		t.Fatalf("sem chave nada pode sair para o provedor (saiu %q)", key)
	default:
	}

	source.set("sk-ant-primeira-chave-do-cofre")
	if !gate.Configured(ctx) {
		t.Fatal("com chave no cofre o provedor deveria estar configurado")
	}
	if _, err := provider.Complete(ctx, req); err != nil {
		t.Fatalf("chamada com chave falhou: %v", err)
	}
	if key := <-received; key != "sk-ant-primeira-chave-do-cofre" {
		t.Fatalf("o provedor usou %q", key)
	}

	source.set("sk-ant-segunda-chave-do-cofre")
	if _, err := provider.Complete(ctx, req); err != nil {
		t.Fatalf("chamada depois da rotação falhou: %v", err)
	}
	if key := <-received; key != "sk-ant-segunda-chave-do-cofre" {
		t.Fatalf("depois da rotação o provedor ainda usou %q", key)
	}

	source.set("")
	if gate.Configured(ctx) {
		t.Fatal("revogada a chave, o provedor deveria voltar a não configurado")
	}
}

func TestVaultProviderSemFonteUsaAChaveDeAmbiente(t *testing.T) {
	if NewVaultProvider(nil, AnthropicOptions{APIKey: ""}) != nil {
		t.Fatal("sem fonte e sem chave não pode existir provedor")
	}
	if NewVaultProvider(nil, AnthropicOptions{APIKey: "sk-ant-chave-de-ambiente"}) == nil {
		t.Fatal("sem fonte, a chave de ambiente ainda vale")
	}
}

func TestVaultProviderNaoVazaSegredoNaMensagemDeErro(t *testing.T) {
	source := &fakeSecretSource{err: errors.New("credencial do cofre não pôde ser decifrada com a chave atual")}
	source.set("sk-ant-chave-que-nao-deveria-aparecer")
	provider := NewVaultProvider(source, AnthropicOptions{})
	_, err := provider.Complete(context.Background(), ProviderRequest{Model: "m", MaxTokens: 1024})
	if err == nil {
		t.Fatal("fonte com erro deveria falhar a chamada")
	}
	if strings.Contains(err.Error(), "sk-ant-chave-que-nao-deveria-aparecer") {
		t.Fatalf("a mensagem de erro carregou o segredo: %s", err)
	}
}
