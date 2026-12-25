package provider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

const (
	maxResponseBytes = 16 << 20
	maxDetailRunes   = 300
	// UserAgent identifica o Hermes nas chamadas aos provedores.
	UserAgent = "Hermes/1.0 (LF Gestão Financeira; integracoes)"
)

// Doer é o subconjunto de http.Client que os adaptadores usam.
type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// DefaultHTTPClient é o cliente usado quando o adaptador não recebe outro. Não segue redirecionamento:
// uma credencial nunca é reenviada a um host que o adaptador não escolheu.
func DefaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Response é a resposta de um provedor já lida.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Call executa a requisição e classifica o resultado nos erros do contrato:
// 401/403 → ErrUnauthorized, 429 → *RateLimitedError, 5xx e rede → *TransientError,
// demais 4xx → *ProtocolError. secrets são removidos de qualquer texto que vá para o erro.
func Call(client Doer, req *http.Request, secrets ...string) (*Response, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", UserAgent)
	}
	res, err := client.Do(req)
	if err != nil {
		if ctxErr := req.Context().Err(); ctxErr != nil {
			return nil, ctxErr
		}
		// A mensagem do net/http cita a URL; ela é substituída por uma descrição sem endereço nem credencial.
		return nil, &TransientError{Detail: describeNetError(err)}
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil {
		return nil, &TransientError{Detail: "a resposta foi interrompida durante a leitura"}
	}
	if len(body) > maxResponseBytes {
		return nil, &ProtocolError{Status: res.StatusCode, Detail: "resposta maior que o limite aceito"}
	}
	out := &Response{Status: res.StatusCode, Header: res.Header, Body: body}
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return out, nil
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return out, ErrUnauthorized
	case res.StatusCode == http.StatusTooManyRequests:
		return out, &RateLimitedError{RetryAfter: RetryAfter(res.Header, time.Now()), Detail: Excerpt(body, secrets...)}
	case res.StatusCode >= 500:
		return out, &TransientError{Status: res.StatusCode, Detail: Excerpt(body, secrets...)}
	default:
		return out, &ProtocolError{Status: res.StatusCode, Detail: Excerpt(body, secrets...)}
	}
}

func describeNetError(err error) string {
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return "tempo de resposta esgotado"
	}
	return "não foi possível completar a chamada (rede, DNS ou TLS)"
}

// RetryAfter lê quanto o provedor pediu para esperar: Retry-After (segundos ou data HTTP) e, na
// falta dele, RateLimit-Reset (segundos). Zero significa que o provedor não informou.
func RetryAfter(h http.Header, now time.Time) time.Duration {
	for _, name := range []string{"Retry-After", "RateLimit-Reset"} {
		value := strings.TrimSpace(h.Get(name))
		if value == "" {
			continue
		}
		if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
			return time.Duration(seconds * float64(time.Second))
		}
		if at, err := http.ParseTime(value); err == nil {
			if wait := at.Sub(now); wait > 0 {
				return wait
			}
			return 0
		}
	}
	return 0
}

// Redact troca por "[redigido]" toda ocorrência dos segredos informados.
func Redact(text string, secrets ...string) string {
	for _, secret := range secrets {
		if len(secret) >= 4 {
			text = strings.ReplaceAll(text, secret, "[redigido]")
		}
	}
	return text
}

// Excerpt devolve um trecho curto e de uma linha do corpo de erro do provedor, sem os segredos.
func Excerpt(body []byte, secrets ...string) string {
	text := strings.Join(strings.Fields(Redact(string(bytes.ToValidUTF8(body, []byte("?"))), secrets...)), " ")
	if text == "" {
		return "sem detalhe no corpo da resposta"
	}
	if utf8.RuneCountInString(text) > maxDetailRunes {
		text = string([]rune(text)[:maxDetailRunes]) + "…"
	}
	return text
}

// DecodeJSON decodifica preservando a grafia dos números (json.Number): valor monetário nunca passa por float.
func DecodeJSON(body []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(target); err != nil {
		return &ProtocolError{Detail: "corpo não é o JSON esperado"}
	}
	return nil
}

// Amount converte o número como veio do provedor em magnitude decimal (texto) e sinal.
// Ausente devolve ok=false: o chamador decide se o campo é obrigatório; nunca vira zero.
func Amount(n json.Number) (magnitude string, negative bool, ok bool, err error) {
	text := strings.TrimSpace(n.String())
	if text == "" {
		return "", false, false, nil
	}
	value, err := decimal.NewFromString(text)
	if err != nil {
		return "", false, false, Reject("valor numérico ilegível: %q", text)
	}
	if value.Exponent() < -6 {
		return "", false, false, Reject("valor %s tem mais de 6 casas decimais e não é arredondado em silêncio", text)
	}
	if value.Abs().GreaterThanOrEqual(decimal.New(1, 14)) {
		return "", false, false, Reject("valor %s excede a precisão aceita", text)
	}
	return value.Abs().String(), value.IsNegative(), true, nil
}

// SignHMAC devolve a assinatura hexadecimal de "<timestamp>.<corpo>" com HMAC-SHA256.
func SignHMAC(secret []byte, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyHMAC confere a assinatura HMAC-SHA256 de "<timestamp>.<corpo>" em tempo constante e recusa
// carimbo fora da tolerância: uma requisição capturada não pode ser reapresentada depois.
func VerifyHMAC(secret []byte, timestamp, signature string, body []byte, now time.Time, tolerance time.Duration) error {
	if len(secret) == 0 {
		return ErrCredentialMissing
	}
	seconds, err := strconv.ParseInt(strings.TrimSpace(timestamp), 10, 64)
	if err != nil {
		return ErrInvalidSignature
	}
	given, err := hex.DecodeString(strings.TrimSpace(signature))
	if err != nil {
		return ErrInvalidSignature
	}
	expected, _ := hex.DecodeString(SignHMAC(secret, strings.TrimSpace(timestamp), body))
	if !hmac.Equal(given, expected) {
		return ErrInvalidSignature
	}
	if age := now.Sub(time.Unix(seconds, 0)); age > tolerance || age < -tolerance {
		return ErrReplay
	}
	return nil
}

// VerifySharedToken compara em tempo constante o token que o provedor envia com o segredo configurado.
// É o esquema dos provedores que autenticam o webhook por token fixo em cabeçalho, sem HMAC.
func VerifySharedToken(secret []byte, given string) error {
	if len(secret) == 0 {
		return ErrCredentialMissing
	}
	a, b := sha256.Sum256(secret), sha256.Sum256([]byte(given))
	if subtle.ConstantTimeCompare(a[:], b[:]) != 1 {
		return ErrInvalidSignature
	}
	return nil
}

// Wait bloqueia por d ou até o contexto encerrar.
func Wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// CivilDate interpreta uma data civil AAAA-MM-DD no fuso informado e devolve o instante do início do dia.
// O provedor que só informa a data não informa a hora: o início do dia é a convenção do núcleo para data sem hora.
func CivilDate(text string, loc *time.Location) (time.Time, error) {
	text = strings.TrimSpace(text)
	if at, err := time.Parse(time.RFC3339, text); err == nil {
		local := at.In(loc)
		return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc), nil
	}
	civil := text
	if len(civil) > 10 {
		civil = civil[:10]
	}
	at, err := time.ParseInLocation(time.DateOnly, civil, loc)
	if err != nil {
		return time.Time{}, Reject("data ilegível: %q", text)
	}
	return at, nil
}

// StringPtr devolve nil para texto vazio.
func StringPtr(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}
