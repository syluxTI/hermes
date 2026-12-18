package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env             string
	HTTPPort        string
	DatabaseURL     string
	RedisURL        string
	MigrationsDir   string
	JWTSeed         string
	EncryptionKey   string
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	MFATokenTTL     time.Duration
	CORSOrigins     []string
	LoginRateLimit  int
	LoginRateWindow time.Duration
	LoginLockLimit  int
	LoginLockWindow time.Duration
	MFAEnforced     bool
	TrustedProxies  []string
	CookieDomain    string
	CookieSecure    bool
}

func Load() (Config, error) {
	cfg := Config{
		Env:             envOr("HERMES_ENV", "development"),
		HTTPPort:        envOr("PORT", "8080"),
		DatabaseURL:     os.Getenv("HERMES_DATABASE_URL"),
		RedisURL:        os.Getenv("HERMES_REDIS_URL"),
		MigrationsDir:   envOr("HERMES_MIGRATIONS_DIR", "db/migrations"),
		JWTSeed:         os.Getenv("HERMES_JWT_SEED"),
		EncryptionKey:   os.Getenv("HERMES_ENCRYPTION_KEY"),
		AccessTokenTTL:  durationOr("HERMES_ACCESS_TOKEN_TTL", 15*time.Minute),
		RefreshTokenTTL: durationOr("HERMES_REFRESH_TOKEN_TTL", 720*time.Hour),
		MFATokenTTL:     durationOr("HERMES_MFA_TOKEN_TTL", 5*time.Minute),
		CORSOrigins:     listOr("HERMES_CORS_ORIGINS", []string{"http://localhost:4200"}),
		LoginRateLimit:  intOr("HERMES_LOGIN_RATE_LIMIT", 10),
		LoginRateWindow: durationOr("HERMES_LOGIN_RATE_WINDOW", 15*time.Minute),
		LoginLockLimit:  intOr("HERMES_LOGIN_LOCK_LIMIT", 5),
		LoginLockWindow: durationOr("HERMES_LOGIN_LOCK_WINDOW", 15*time.Minute),
		MFAEnforced:     boolOr("HERMES_MFA_ENFORCED", true),
		TrustedProxies:  listOr("HERMES_TRUSTED_PROXIES", nil),
		CookieDomain:    os.Getenv("HERMES_COOKIE_DOMAIN"),
		CookieSecure:    boolOr("HERMES_COOKIE_SECURE", true),
	}

	var missing []string
	if cfg.DatabaseURL == "" {
		missing = append(missing, "HERMES_DATABASE_URL")
	}
	if cfg.RedisURL == "" {
		missing = append(missing, "HERMES_REDIS_URL")
	}
	if cfg.JWTSeed == "" {
		missing = append(missing, "HERMES_JWT_SEED")
	}
	if cfg.EncryptionKey == "" {
		missing = append(missing, "HERMES_ENCRYPTION_KEY")
	}
	if len(missing) > 0 {
		return cfg, fmt.Errorf("configuração ausente: %s", strings.Join(missing, ", "))
	}
	if cfg.Env != "development" && cfg.Env != "staging" && cfg.Env != "production" {
		return cfg, errors.New("HERMES_ENV deve ser development, staging ou production")
	}
	return cfg, nil
}

func (c Config) IsProduction() bool {
	return c.Env == "production"
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func durationOr(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

func intOr(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func boolOr(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func listOr(key string, fallback []string) []string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
