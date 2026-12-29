package mail

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Address struct {
	Name  string
	Email string
}

func (a Address) Valid() bool {
	email := strings.TrimSpace(a.Email)
	at := strings.Index(email, "@")
	return at > 0 && at < len(email)-1 && !strings.ContainsAny(email, " \t\r\n")
}

type Message struct {
	From    Address
	ReplyTo *Address
	To      []Address
	Subject string
	HTML    string
	Text    string
	Tags    []string
	Headers map[string]string
}

func (m Message) validate() error {
	if !m.From.Valid() {
		return errors.New("remetente inválido")
	}
	if len(m.To) == 0 {
		return errors.New("nenhum destinatário")
	}
	for _, to := range m.To {
		if !to.Valid() {
			return fmt.Errorf("destinatário inválido: %q", to.Email)
		}
	}
	if strings.TrimSpace(m.Subject) == "" {
		return errors.New("assunto vazio")
	}
	if strings.TrimSpace(m.HTML) == "" && strings.TrimSpace(m.Text) == "" {
		return errors.New("mensagem sem corpo")
	}
	if m.ReplyTo != nil && !m.ReplyTo.Valid() {
		return errors.New("endereço de resposta inválido")
	}
	return nil
}

type Result struct {
	MessageID string
	Provider  string
}

type Sender interface {
	Name() string
	Configured(ctx context.Context) bool
	Send(ctx context.Context, msg Message) (Result, error)
}

type Error struct {
	Status     int
	Type       string
	Code       string
	Message    string
	Transient  bool
	retryAfter time.Duration
}

func (e *Error) RetryAfter() time.Duration { return e.retryAfter }

func (e *Error) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s: %s (%s)", e.Type, e.Message, e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Type, e.Message)
}

func (e *Error) Retryable() bool { return e != nil && e.Transient }

var ErrNotConfigured = &Error{Type: "credential_missing", Message: "nenhuma chave de e-mail registrada no cofre nem no ambiente"}

func Retryable(err error) bool {
	var mailErr *Error
	if errors.As(err, &mailErr) {
		return mailErr.Transient
	}
	return false
}

type disabled struct{ reason string }

func Disabled(reason string) Sender { return disabled{reason: reason} }

func (d disabled) Name() string { return "none" }

func (d disabled) Configured(context.Context) bool { return false }

func (d disabled) Send(context.Context, Message) (Result, error) {
	return Result{}, &Error{Type: "disabled", Message: d.reason}
}
