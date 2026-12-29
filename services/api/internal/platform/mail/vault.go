package mail

import (
	"context"
	"strings"
	"sync"
)

const CredentialKey = "mail.api_key"

type SecretSource interface {
	Secret(ctx context.Context, key string) (string, error)
}

type vaultSender struct {
	source SecretSource
	opts   BrevoOptions

	mu     sync.Mutex
	key    string
	client Sender
}

func NewVaultSender(source SecretSource, opts BrevoOptions) Sender {
	if source == nil {
		if sender := NewBrevo(opts); sender != nil {
			return sender
		}
		return Disabled("nenhuma chave de e-mail configurada no ambiente")
	}
	return &vaultSender{source: source, opts: opts}
}

func (v *vaultSender) Name() string { return "brevo" }

func (v *vaultSender) Configured(ctx context.Context) bool {
	key, err := v.source.Secret(ctx, CredentialKey)
	return err == nil && strings.TrimSpace(key) != ""
}

func (v *vaultSender) Send(ctx context.Context, msg Message) (Result, error) {
	client, err := v.clientFor(ctx)
	if err != nil {
		return Result{}, &Error{Type: "credential_unreadable", Message: err.Error(), Transient: true}
	}
	if client == nil {
		return Result{}, ErrNotConfigured
	}
	return client.Send(ctx, msg)
}

func (v *vaultSender) clientFor(ctx context.Context) (Sender, error) {
	key, err := v.source.Secret(ctx, CredentialKey)
	if err != nil {
		return nil, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.client == nil || v.key != key {
		opts := v.opts
		opts.APIKey = key
		v.client = NewBrevo(opts)
		v.key = key
	}
	return v.client, nil
}
