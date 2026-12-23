package ai

import (
	"context"
	"strings"
	"sync"
)

const CredentialKey = "ai.api_key"

type SecretSource interface {
	Secret(ctx context.Context, key string) (string, error)
}

type vaultProvider struct {
	source SecretSource
	opts   AnthropicOptions

	mu     sync.Mutex
	key    string
	client Provider
}

func NewVaultProvider(source SecretSource, opts AnthropicOptions) Provider {
	if source == nil {
		return NewAnthropic(opts)
	}
	return &vaultProvider{source: source, opts: opts}
}

func (p *vaultProvider) Name() string { return "anthropic" }

func (p *vaultProvider) Configured(ctx context.Context) bool {
	key, err := p.source.Secret(ctx, CredentialKey)
	return err == nil && strings.TrimSpace(key) != ""
}

func (p *vaultProvider) Complete(ctx context.Context, req ProviderRequest) (*ProviderResponse, error) {
	client, err := p.clientFor(ctx)
	if err != nil {
		return nil, &ProviderError{Type: "credential_unreadable", Message: err.Error()}
	}
	if client == nil {
		return nil, &ProviderError{Type: "credential_missing", Message: unavailableDetail}
	}
	return client.Complete(ctx, req)
}

func (p *vaultProvider) clientFor(ctx context.Context) (Provider, error) {
	key, err := p.source.Secret(ctx, CredentialKey)
	if err != nil {
		return nil, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client == nil || p.key != key {
		opts := p.opts
		opts.APIKey = key
		p.client = NewAnthropic(opts)
		p.key = key
	}
	return p.client, nil
}
