package mail

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testKey = "xkeysib-0000000000000000000000000000000000000000000000000000000000000000"

func sample() Message {
	return Message{
		From:    Address{Name: "Hermes", Email: "no-reply@sylux.com.br"},
		To:      []Address{{Name: "Luis", Email: "luis@example.com"}},
		Subject: "Assunto",
		HTML:    "<p>corpo</p>",
		Text:    "corpo",
	}
}

func newServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, Sender) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	sender := NewBrevo(BrevoOptions{APIKey: testKey, BaseURL: server.URL, MaxRetries: 2, RetryBackoff: time.Millisecond})
	if sender == nil {
		t.Fatal("cliente não deveria ser nulo com chave presente")
	}
	return server, sender
}

func TestSemChaveNaoHaCliente(t *testing.T) {
	if NewBrevo(BrevoOptions{APIKey: "   "}) != nil {
		t.Fatal("sem chave o cliente precisa ser nulo, para o serviço responder indisponível em vez de simular envio")
	}
}

func TestEnvioMontaOPayloadDoBrevo(t *testing.T) {
	var got brevoPayload
	var apiKey string
	_, sender := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		apiKey = r.Header.Get("api-key")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"messageId":"<202612@brevo>"}`))
	})

	msg := sample()
	msg.ReplyTo = &Address{Email: "suporte@sylux.com.br"}
	msg.Tags = []string{"account.welcome"}

	result, err := sender.Send(context.Background(), msg)
	if err != nil {
		t.Fatalf("envio falhou: %v", err)
	}
	if result.MessageID != "<202612@brevo>" {
		t.Fatalf("identificador do provedor não foi lido: %q", result.MessageID)
	}
	if apiKey != testKey {
		t.Fatal("a chave precisa ir no cabeçalho api-key")
	}
	if got.Sender.Email != "no-reply@sylux.com.br" || got.Sender.Name != "Hermes" {
		t.Fatalf("remetente errado: %+v", got.Sender)
	}
	if len(got.To) != 1 || got.To[0].Email != "luis@example.com" {
		t.Fatalf("destinatário errado: %+v", got.To)
	}
	if got.ReplyTo == nil || got.ReplyTo.Email != "suporte@sylux.com.br" {
		t.Fatalf("endereço de resposta errado: %+v", got.ReplyTo)
	}
	if got.HTMLContent == "" || got.TextContent == "" {
		t.Fatal("as duas versões do corpo precisam viajar: cliente sem HTML lê a alternativa em texto")
	}
}

func TestMensagemInvalidaNaoSai(t *testing.T) {
	calls := int32(0)
	_, sender := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusCreated)
	})

	casos := map[string]func(*Message){
		"sem destinatário": func(m *Message) { m.To = nil },
		"destinatário sem arroba": func(m *Message) {
			m.To = []Address{{Email: "luis.example.com"}}
		},
		"assunto vazio":    func(m *Message) { m.Subject = "  " },
		"sem corpo":        func(m *Message) { m.HTML, m.Text = "", "" },
		"remetente branco": func(m *Message) { m.From = Address{Email: "no reply@sylux.com.br"} },
	}
	for nome, quebra := range casos {
		t.Run(nome, func(t *testing.T) {
			msg := sample()
			quebra(&msg)
			if _, err := sender.Send(context.Background(), msg); err == nil {
				t.Fatal("mensagem inválida precisa ser recusada antes da rede")
			}
		})
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatal("nenhuma mensagem inválida pode chegar ao provedor")
	}
}

func TestCredencialRecusadaNaoRepete(t *testing.T) {
	var calls int32
	_, sender := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"unauthorized","message":"Key not found"}`))
	})

	_, err := sender.Send(context.Background(), sample())
	var mailErr *Error
	if !errors.As(err, &mailErr) {
		t.Fatalf("erro tipado esperado, veio %v", err)
	}
	if mailErr.Type != "credential_rejected" || mailErr.Code != "unauthorized" {
		t.Fatalf("classificação errada: %+v", mailErr)
	}
	if Retryable(err) {
		t.Fatal("chave recusada não melhora com repetição")
	}
	if calls != 1 {
		t.Fatalf("esperava uma única tentativa, houve %d", calls)
	}
}

func TestLimiteDeTaxaRepeteERespeitaRetryAfter(t *testing.T) {
	var calls int32
	_, sender := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.Header().Set("retry-after", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":"too_many_requests","message":"limite"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"messageId":"<ok>"}`))
	})

	start := time.Now()
	result, err := sender.Send(context.Background(), sample())
	if err != nil {
		t.Fatalf("a segunda tentativa deveria ter passado: %v", err)
	}
	if result.MessageID != "<ok>" {
		t.Fatalf("resposta da repetição não foi lida: %+v", result)
	}
	if calls != 2 {
		t.Fatalf("esperava duas tentativas, houve %d", calls)
	}
	if elapsed := time.Since(start); elapsed < time.Second {
		t.Fatalf("retry-after de 1s foi ignorado: esperou %s", elapsed)
	}
}

func TestIndisponibilidadeDoProvedorEsgotaAsTentativas(t *testing.T) {
	var calls int32
	_, sender := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadGateway)
	})

	if _, err := sender.Send(context.Background(), sample()); err == nil {
		t.Fatal("502 constante precisa terminar em erro")
	} else if !Retryable(err) {
		t.Fatal("erro de indisponibilidade precisa continuar marcado como repetível para o job tentar de novo")
	}
	if calls != 3 {
		t.Fatalf("esperava tentativa inicial mais duas repetições, houve %d", calls)
	}
}

func TestAChaveNuncaApareceNoErro(t *testing.T) {
	_, sender := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"invalid_parameter","message":"chave ` + testKey + ` rejeitada"}`))
	})

	_, err := sender.Send(context.Background(), sample())
	if err == nil {
		t.Fatal("400 precisa virar erro")
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatal("a chave vazou na mensagem de erro, que vai para log e trilha")
	}
	if !strings.Contains(err.Error(), "[chave omitida]") {
		t.Fatalf("o trecho da chave deveria ter sido substituído: %v", err)
	}
}

func TestContextoCanceladoInterrompe(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, sender := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		w.WriteHeader(http.StatusServiceUnavailable)
	})

	if _, err := sender.Send(ctx, sample()); err == nil {
		t.Fatal("contexto cancelado precisa interromper o envio")
	}
}

type fonteFalsa struct {
	chave string
	erro  error
}

func (f fonteFalsa) Secret(context.Context, string) (string, error) { return f.chave, f.erro }

func TestCofreSemChaveRespondeIndisponivel(t *testing.T) {
	sender := NewVaultSender(fonteFalsa{}, BrevoOptions{})
	if sender.Configured(context.Background()) {
		t.Fatal("sem chave no cofre o remetente não está configurado")
	}
	if _, err := sender.Send(context.Background(), sample()); !errors.Is(err, error(ErrNotConfigured)) {
		t.Fatalf("esperava ErrNotConfigured, veio %v", err)
	}
}

func TestCofreTrocaDeChaveTrocaDeCliente(t *testing.T) {
	fonte := &fonteMutavel{chave: testKey}
	sender := NewVaultSender(fonte, BrevoOptions{})
	primeiro, err := sender.(*vaultSender).clientFor(context.Background())
	if err != nil {
		t.Fatalf("resolução da chave falhou: %v", err)
	}
	fonte.chave = testKey + "-nova"
	segundo, err := sender.(*vaultSender).clientFor(context.Background())
	if err != nil {
		t.Fatalf("resolução da chave nova falhou: %v", err)
	}
	if primeiro == segundo {
		t.Fatal("trocar a chave no cofre precisa trocar o cliente, sem reiniciar o serviço")
	}
}

type fonteMutavel struct{ chave string }

func (f *fonteMutavel) Secret(context.Context, string) (string, error) { return f.chave, nil }
