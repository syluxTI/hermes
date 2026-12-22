package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	anthropicBaseURL = "https://api.anthropic.com"
	// anthropicVersion é a versão da API enviada no cabeçalho anthropic-version.
	anthropicVersion    = "2026-10-21"
	maxResponseBytes    = 8 << 20
	defaultMaxRetries   = 2
	defaultRetryBackoff = 2 * time.Second
	maxRetryAfter       = 60 * time.Second
)

// AnthropicOptions configura o cliente. Só APIKey é obrigatória.
type AnthropicOptions struct {
	APIKey  string
	BaseURL string
	// Timeout vale para cada requisição HTTP, não para a soma das repetições.
	Timeout    time.Duration
	MaxRetries int
	// RetryBackoff é a espera antes da primeira repetição; dobra a cada nova tentativa.
	RetryBackoff time.Duration
	HTTPClient   *http.Client
}

// Anthropic é o cliente da Messages API (POST /v1/messages) com a biblioteca padrão.
type Anthropic struct {
	key     string
	baseURL string
	client  *http.Client
	retries int
	backoff time.Duration
}

// NewAnthropic devolve nil quando não há chave: sem credencial não existe provedor, e o serviço
// responde "indisponível" em vez de simular qualquer resposta.
func NewAnthropic(opts AnthropicOptions) Provider {
	key := strings.TrimSpace(opts.APIKey)
	if key == "" {
		return nil
	}
	a := &Anthropic{key: key, baseURL: strings.TrimRight(opts.BaseURL, "/"), client: opts.HTTPClient,
		retries: opts.MaxRetries, backoff: opts.RetryBackoff}
	if a.baseURL == "" {
		a.baseURL = anthropicBaseURL
	}
	if a.client == nil {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = 5 * time.Minute
		}
		a.client = &http.Client{Timeout: timeout}
	}
	if a.retries < 0 {
		a.retries = 0
	} else if opts.MaxRetries == 0 {
		a.retries = defaultMaxRetries
	}
	if a.backoff <= 0 {
		a.backoff = defaultRetryBackoff
	}
	return a
}

func (a *Anthropic) Name() string { return "anthropic" }

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicFormat struct {
	Type   string          `json:"type"`
	Schema json.RawMessage `json:"schema"`
}

type anthropicOutputConfig struct {
	Format anthropicFormat `json:"format"`
}

// anthropicBody é o corpo da requisição. Sem tools, sem tool_choice e sem parâmetros de amostragem:
// a versão 2026-10-21 da API recusa temperature, top_p e top_k.
type anthropicBody struct {
	Model        string                `json:"model"`
	MaxTokens    int                   `json:"max_tokens"`
	System       string                `json:"system"`
	Messages     []anthropicMessage    `json:"messages"`
	OutputConfig anthropicOutputConfig `json:"output_config"`
}

type anthropicResponse struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Model   string `json:"model"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string `json:"stop_reason"`
	Usage      struct {
		InputTokens              int64 `json:"input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	} `json:"usage"`
}

type anthropicError struct {
	Type  string `json:"type"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Details struct {
			ErrorCode string `json:"error_code"`
		} `json:"details"`
	} `json:"error"`
	RequestID string `json:"request_id"`
}

// Complete envia uma requisição e repete, com recuo, apenas falhas transitórias (rede, 408, 409, 429
// e 5xx). O teto mensal de gasto (429 com enforced_spend_limit_reached) não é transitório.
func (a *Anthropic) Complete(ctx context.Context, req ProviderRequest) (*ProviderResponse, error) {
	body, err := json.Marshal(anthropicBody{
		Model: req.Model, MaxTokens: req.MaxTokens, System: req.System,
		Messages:     []anthropicMessage{{Role: "user", Content: req.User}},
		OutputConfig: anthropicOutputConfig{Format: anthropicFormat{Type: "json_schema", Schema: req.Schema}},
	})
	if err != nil {
		return nil, &ProviderError{Message: "requisição não serializável"}
	}
	var last *ProviderError
	for attempt := 0; attempt <= a.retries; attempt++ {
		resp, perr := a.send(ctx, body)
		if perr == nil {
			resp.SentBody, resp.Calls = body, attempt+1
			return resp, nil
		}
		perr.SentBody, perr.Calls = body, attempt+1
		last = perr
		if !perr.Transient || attempt == a.retries {
			break
		}
		wait := a.backoff << attempt
		if perr.retryAfter > 0 {
			wait = perr.retryAfter
		}
		select {
		case <-ctx.Done():
			last.Message = "cancelado enquanto aguardava para repetir"
			return nil, last
		case <-time.After(wait):
		}
	}
	return nil, last
}

func (a *Anthropic) send(ctx context.Context, body []byte) (*ProviderResponse, *ProviderError) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, &ProviderError{Message: "endereço do provedor inválido"}
	}
	httpReq.Header.Set("content-type", "application/json")
	httpReq.Header.Set("x-api-key", a.key)
	httpReq.Header.Set("anthropic-version", anthropicVersion)

	res, err := a.client.Do(httpReq)
	if err != nil {
		// A mensagem do erro de transporte nunca carrega cabeçalhos; ainda assim a chave é redigida.
		return nil, &ProviderError{Message: a.redact(transportMessage(err)), Transient: !errors.Is(err, context.Canceled)}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	requestID := res.Header.Get("request-id")
	if err != nil || len(raw) > maxResponseBytes {
		return nil, &ProviderError{Status: res.StatusCode, Type: "unreadable_response", RequestID: requestID,
			Message: "resposta ilegível ou grande demais", Transient: err != nil}
	}
	if res.StatusCode != http.StatusOK {
		perr := &ProviderError{Status: res.StatusCode, Type: "http_error", RequestID: requestID,
			Message: http.StatusText(res.StatusCode)}
		var parsed anthropicError
		if json.Unmarshal(raw, &parsed) == nil && parsed.Error.Type != "" {
			perr.Type, perr.Code, perr.Message = parsed.Error.Type, parsed.Error.Details.ErrorCode, a.redact(parsed.Error.Message)
			if perr.RequestID == "" {
				perr.RequestID = parsed.RequestID
			}
		}
		perr.Transient = transientStatus(res.StatusCode) && perr.Code != "enforced_spend_limit_reached"
		// Quando o provedor diz explicitamente se vale repetir, a palavra dele prevalece.
		switch res.Header.Get("x-should-retry") {
		case "true":
			perr.Transient = perr.Code != "enforced_spend_limit_reached"
		case "false":
			perr.Transient = false
		}
		if seconds, err := strconv.Atoi(strings.TrimSpace(res.Header.Get("retry-after"))); err == nil && seconds > 0 {
			perr.retryAfter = min(time.Duration(seconds)*time.Second, maxRetryAfter)
		}
		return nil, perr
	}
	var parsed anthropicResponse
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Type != "message" {
		return nil, &ProviderError{Status: res.StatusCode, Type: "unreadable_response", RequestID: requestID,
			Message: "resposta fora do contrato da Messages API"}
	}
	out := &ProviderResponse{MessageID: parsed.ID, RequestID: requestID, Model: parsed.Model, StopReason: parsed.StopReason,
		InputTokens:  parsed.Usage.InputTokens + parsed.Usage.CacheCreationInputTokens + parsed.Usage.CacheReadInputTokens,
		OutputTokens: parsed.Usage.OutputTokens, Raw: raw}
	// Blocos de raciocínio (thinking) e quaisquer outros tipos são ignorados: só o texto é saída.
	for _, block := range parsed.Content {
		if block.Type == "text" {
			out.Text += block.Text
		}
	}
	return out, nil
}

func transientStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusConflict ||
		status == http.StatusTooManyRequests || status >= 500
}

func transportMessage(err error) string {
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "tempo limite esgotado"
	}
	if errors.Is(err, context.Canceled) {
		return "requisição cancelada"
	}
	return "falha de conexão"
}

func (a *Anthropic) redact(text string) string {
	return strings.ReplaceAll(text, a.key, "[redigido]")
}
