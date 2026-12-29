package mail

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
	brevoBaseURL        = "https://api.brevo.com/v3"
	defaultTimeout      = 20 * time.Second
	defaultMaxRetries   = 2
	defaultRetryBackoff = 2 * time.Second
	maxRetryAfter       = 60 * time.Second
	maxErrorBody        = 4 << 10
)

type BrevoOptions struct {
	APIKey       string
	BaseURL      string
	Timeout      time.Duration
	MaxRetries   int
	RetryBackoff time.Duration
	HTTPClient   *http.Client
}

type Brevo struct {
	key     string
	baseURL string
	client  *http.Client
	retries int
	backoff time.Duration
}

func NewBrevo(opts BrevoOptions) Sender {
	key := strings.TrimSpace(opts.APIKey)
	if key == "" {
		return nil
	}
	b := &Brevo{
		key:     key,
		baseURL: strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/"),
		client:  opts.HTTPClient,
		retries: opts.MaxRetries,
		backoff: opts.RetryBackoff,
	}
	if b.baseURL == "" {
		b.baseURL = brevoBaseURL
	}
	if b.client == nil {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = defaultTimeout
		}
		b.client = &http.Client{Timeout: timeout}
	}
	if b.retries < 0 {
		b.retries = 0
	} else if opts.MaxRetries == 0 {
		b.retries = defaultMaxRetries
	}
	if b.backoff <= 0 {
		b.backoff = defaultRetryBackoff
	}
	return b
}

func (b *Brevo) Name() string { return "brevo" }

func (b *Brevo) Configured(context.Context) bool { return b != nil && b.key != "" }

type brevoAddress struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

type brevoPayload struct {
	Sender      brevoAddress      `json:"sender"`
	To          []brevoAddress    `json:"to"`
	ReplyTo     *brevoAddress     `json:"replyTo,omitempty"`
	Subject     string            `json:"subject"`
	HTMLContent string            `json:"htmlContent,omitempty"`
	TextContent string            `json:"textContent,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

func (b *Brevo) Send(ctx context.Context, msg Message) (Result, error) {
	if err := msg.validate(); err != nil {
		return Result{}, &Error{Type: "invalid_message", Message: err.Error()}
	}
	payload := brevoPayload{
		Sender:      brevoAddress{Name: strings.TrimSpace(msg.From.Name), Email: strings.TrimSpace(msg.From.Email)},
		Subject:     msg.Subject,
		HTMLContent: msg.HTML,
		TextContent: msg.Text,
		Tags:        msg.Tags,
		Headers:     msg.Headers,
	}
	for _, to := range msg.To {
		payload.To = append(payload.To, brevoAddress{Name: strings.TrimSpace(to.Name), Email: strings.TrimSpace(to.Email)})
	}
	if msg.ReplyTo != nil {
		payload.ReplyTo = &brevoAddress{Name: strings.TrimSpace(msg.ReplyTo.Name), Email: strings.TrimSpace(msg.ReplyTo.Email)}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return Result{}, &Error{Type: "invalid_message", Message: "mensagem não pôde ser serializada"}
	}

	wait := b.backoff
	var lastErr error
	for attempt := 0; attempt <= b.retries; attempt++ {
		if attempt > 0 {
			var mailErr *Error
			if errors.As(lastErr, &mailErr) && mailErr.retryAfter > 0 {
				wait = mailErr.retryAfter
			}
			select {
			case <-ctx.Done():
				return Result{}, &Error{Type: "canceled", Message: ctx.Err().Error()}
			case <-time.After(wait):
			}
			wait *= 2
		}
		result, err := b.post(ctx, body)
		if err == nil {
			return result, nil
		}
		lastErr = err
		if !Retryable(err) {
			return Result{}, err
		}
	}
	return Result{}, lastErr
}

func (b *Brevo) post(ctx context.Context, body []byte) (Result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.baseURL+"/smtp/email", bytes.NewReader(body))
	if err != nil {
		return Result{}, &Error{Type: "request_failed", Message: err.Error()}
	}
	req.Header.Set("api-key", b.key)
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "application/json")

	res, err := b.client.Do(req)
	if err != nil {
		return Result{}, &Error{Type: "network_error", Message: scrub(err.Error(), b.key), Transient: transientNetwork(err)}
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxErrorBody))
		_ = res.Body.Close()
	}()

	raw, err := io.ReadAll(io.LimitReader(res.Body, maxErrorBody))
	if err != nil {
		return Result{}, &Error{Status: res.StatusCode, Type: "unreadable_response",
			Message: scrub(err.Error(), b.key), Transient: true}
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		var ok struct {
			MessageID  string   `json:"messageId"`
			MessageIDs []string `json:"messageIds"`
		}
		_ = json.Unmarshal(raw, &ok)
		id := ok.MessageID
		if id == "" && len(ok.MessageIDs) > 0 {
			id = ok.MessageIDs[0]
		}
		return Result{MessageID: id, Provider: "brevo"}, nil
	}

	mailErr := &Error{Status: res.StatusCode, Type: "http_error", Message: http.StatusText(res.StatusCode)}
	var failure struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &failure) == nil {
		if failure.Code != "" {
			mailErr.Code = failure.Code
		}
		if failure.Message != "" {
			mailErr.Message = scrub(failure.Message, b.key)
		}
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		mailErr.Type = "credential_rejected"
	case res.StatusCode == http.StatusTooManyRequests:
		mailErr.Type = "rate_limited"
		mailErr.Transient = true
	case res.StatusCode >= 500:
		mailErr.Type = "provider_unavailable"
		mailErr.Transient = true
	case res.StatusCode == http.StatusRequestTimeout:
		mailErr.Transient = true
	}
	if seconds, err := strconv.Atoi(strings.TrimSpace(res.Header.Get("retry-after"))); err == nil && seconds > 0 {
		mailErr.retryAfter = min(time.Duration(seconds)*time.Second, maxRetryAfter)
	}
	return Result{}, mailErr
}

func transientNetwork(err error) bool {
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func scrub(text, secret string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[chave omitida]")
}
