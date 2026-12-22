package config

import (
	"strings"
	"testing"
)

func TestLoadRecusaCuringaEmCORS(t *testing.T) {
	t.Setenv("HERMES_ENV", "development")
	t.Setenv("HERMES_DATABASE_URL", "postgres://x")
	t.Setenv("HERMES_REDIS_URL", "redis://x")
	t.Setenv("HERMES_JWT_SEED", "x")
	t.Setenv("HERMES_ENCRYPTION_KEY", "x")
	t.Setenv("HERMES_STORAGE_ROOT", "dados")

	for _, value := range []string{"*", "https://app.exemplo.com, *", "https://*.exemplo.com"} {
		t.Setenv("HERMES_CORS_ORIGINS", value)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "HERMES_CORS_ORIGINS") {
			t.Errorf("HERMES_CORS_ORIGINS=%q: erro %v, esperado recusa de curinga", value, err)
		}
	}

	t.Setenv("HERMES_CORS_ORIGINS", "https://app.exemplo.com,https://outra.exemplo.com")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("lista fechada de origens recusada: %v", err)
	}
	if len(cfg.CORSOrigins) != 2 {
		t.Errorf("origens lidas: %v", cfg.CORSOrigins)
	}
}
