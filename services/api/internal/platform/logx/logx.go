package logx

import (
	"context"
	"log/slog"
	"os"
	"strings"
)

type contextKey string

const (
	requestIDKey contextKey = "request_id"
	userIDKey    contextKey = "user_id"
	clientIDKey  contextKey = "client_id"
)

var redacted = []string{
	"password", "senha", "token", "secret", "segredo", "authorization", "cookie",
	"api_key", "apikey", "access_token", "refresh_token", "mfa_secret", "credential",
	"encrypted_payload", "account_number", "card", "cpf", "cnpj",
}

func New(env string) *slog.Logger {
	level := slog.LevelDebug
	if env != "development" {
		level = slog.LevelInfo
	}
	handler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: redact,
	})
	return slog.New(handler)
}

func redact(groups []string, a slog.Attr) slog.Attr {
	key := strings.ToLower(a.Key)
	for _, forbidden := range redacted {
		if strings.Contains(key, forbidden) {
			return slog.String(a.Key, "[redigido]")
		}
	}
	return a
}

func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

func WithUserID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, userIDKey, id)
}

func WithClientID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, clientIDKey, id)
}

func RequestID(ctx context.Context) string {
	return stringValue(ctx, requestIDKey)
}

func From(ctx context.Context, base *slog.Logger) *slog.Logger {
	attrs := make([]any, 0, 6)
	if v := stringValue(ctx, requestIDKey); v != "" {
		attrs = append(attrs, slog.String("request_id", v))
	}
	if v := stringValue(ctx, userIDKey); v != "" {
		attrs = append(attrs, slog.String("user_id", v))
	}
	if v := stringValue(ctx, clientIDKey); v != "" {
		attrs = append(attrs, slog.String("client_id", v))
	}
	if len(attrs) == 0 {
		return base
	}
	return base.With(attrs...)
}

func stringValue(ctx context.Context, key contextKey) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(key).(string); ok {
		return v
	}
	return ""
}
