package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env                   string
	HTTPPort              string
	DatabaseURL           string
	RedisURL              string
	MigrationsDir         string
	JWTSeed               string
	EncryptionKey         string
	EncryptionKeyVersion  int
	EncryptionKeyPrevious string
	AccessTokenTTL        time.Duration
	RefreshTokenTTL       time.Duration
	MFATokenTTL           time.Duration
	CORSOrigins           []string
	LoginRateLimit        int
	LoginRateWindow       time.Duration
	MFAEnforced           bool
	TrustedProxies        []string
	CookieDomain          string
	CookieSecure          bool

	MailProvider string
	MailAPIKey   string
	MailFrom     string
	MailFromName string
	MailReplyTo  string
	MailEnabled  bool
	AppBaseURL   string

	AIProvider string
	AIAPIKey   string
	AIModel    string

	StorageRoot    string
	StorageDriver  string
	StorageMaxSize int64

	BucketEndpoint        string
	BucketName            string
	BucketAccessKeyID     string
	BucketSecretAccessKey string
	BucketRegion          string
	BucketURLStyle        string

	RetentionFiscalYears   int
	RetentionContractYears int
	RetentionPurgeEnabled  bool

	WorkerInline      bool
	WorkerConcurrency int

	// MetricsToken protege /metrics (Authorization: Bearer). Vazio desliga a rota.
	MetricsToken string
	// WorkerHTTPPort é a porta do servidor de saúde e métricas do worker; "off" desliga o servidor.
	WorkerHTTPPort string
}

func Load() (Config, error) {
	cfg := Config{
		Env:                   envOr("HERMES_ENV", "development"),
		HTTPPort:              envOr("PORT", "8080"),
		DatabaseURL:           os.Getenv("HERMES_DATABASE_URL"),
		RedisURL:              os.Getenv("HERMES_REDIS_URL"),
		MigrationsDir:         envOr("HERMES_MIGRATIONS_DIR", "db/migrations"),
		JWTSeed:               os.Getenv("HERMES_JWT_SEED"),
		EncryptionKey:         os.Getenv("HERMES_ENCRYPTION_KEY"),
		EncryptionKeyVersion:  intOr("HERMES_ENCRYPTION_KEY_VERSION", 1),
		EncryptionKeyPrevious: os.Getenv("HERMES_ENCRYPTION_KEY_PREVIOUS"),
		AccessTokenTTL:        durationOr("HERMES_ACCESS_TOKEN_TTL", 15*time.Minute),
		RefreshTokenTTL:       durationOr("HERMES_REFRESH_TOKEN_TTL", 720*time.Hour),
		MFATokenTTL:           durationOr("HERMES_MFA_TOKEN_TTL", 5*time.Minute),
		CORSOrigins:           listOr("HERMES_CORS_ORIGINS", []string{"http://localhost:4200"}),
		LoginRateLimit:        intOr("HERMES_LOGIN_RATE_LIMIT", 10),
		LoginRateWindow:       durationOr("HERMES_LOGIN_RATE_WINDOW", 15*time.Minute),
		MFAEnforced:           boolOr("HERMES_MFA_ENFORCED", true),
		TrustedProxies:        listOr("HERMES_TRUSTED_PROXIES", nil),
		CookieDomain:          os.Getenv("HERMES_COOKIE_DOMAIN"),
		CookieSecure:          boolOr("HERMES_COOKIE_SECURE", true),

		MailProvider: envOr("HERMES_MAIL_PROVIDER", "brevo"),
		MailAPIKey:   os.Getenv("HERMES_BREVO_API_KEY"),
		MailFrom:     envOr("HERMES_MAIL_FROM", "no-reply@sylux.com.br"),
		MailFromName: envOr("HERMES_MAIL_FROM_NAME", "Hermes"),
		MailReplyTo:  strings.TrimSpace(os.Getenv("HERMES_MAIL_REPLY_TO")),
		MailEnabled:  boolOr("HERMES_MAIL_ENABLED", true),
		AppBaseURL:   envOr("HERMES_APP_BASE_URL", "http://localhost:4200"),

		AIProvider: envOr("HERMES_AI_PROVIDER", "anthropic"),
		AIAPIKey:   os.Getenv("HERMES_ANTHROPIC_API_KEY"),
		AIModel:    envOr("HERMES_AI_MODEL", "claude-sonnet-5-5"),

		StorageRoot:   envOr("HERMES_STORAGE_ROOT", "infra/docker/data/documents"),
		StorageDriver: envOr("HERMES_STORAGE_DRIVER", "volume"),

		BucketEndpoint:        strings.TrimSpace(os.Getenv("BUCKET_ENDPOINT")),
		BucketName:            strings.TrimSpace(os.Getenv("BUCKET_NAME")),
		BucketAccessKeyID:     strings.TrimSpace(os.Getenv("BUCKET_ACCESS_KEY_ID")),
		BucketSecretAccessKey: strings.TrimSpace(os.Getenv("BUCKET_SECRET_ACCESS_KEY")),
		BucketRegion:          envOr("BUCKET_REGION", "auto"),
		BucketURLStyle:        envOr("BUCKET_URL_STYLE", "virtual-host"),
		StorageMaxSize:        int64(intOr("HERMES_STORAGE_MAX_UPLOAD_MB", 64)) << 20,

		RetentionFiscalYears:   intOr("HERMES_RETENTION_FISCAL_YEARS", 5),
		RetentionContractYears: intOr("HERMES_RETENTION_CONTRACT_YEARS", 10),
		RetentionPurgeEnabled:  boolOr("HERMES_RETENTION_PURGE_ENABLED", true),

		WorkerInline:      boolOr("HERMES_WORKER_INLINE", envOr("HERMES_ENV", "development") == "development"),
		WorkerConcurrency: intOr("HERMES_WORKER_CONCURRENCY", 4),

		MetricsToken:   strings.TrimSpace(os.Getenv("HERMES_METRICS_TOKEN")),
		WorkerHTTPPort: envOr("HERMES_WORKER_HTTP_PORT", "8090"),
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
	if cfg.EncryptionKeyVersion < 1 {
		return cfg, errors.New("HERMES_ENCRYPTION_KEY_VERSION deve ser 1 ou maior")
	}
	if cfg.EncryptionKeyPrevious != "" && cfg.EncryptionKeyVersion < 2 {
		return cfg, errors.New("HERMES_ENCRYPTION_KEY_PREVIOUS exige HERMES_ENCRYPTION_KEY_VERSION 2 ou maior")
	}
	if cfg.EncryptionKeyPrevious != "" && cfg.EncryptionKeyPrevious == cfg.EncryptionKey {
		return cfg, errors.New("HERMES_ENCRYPTION_KEY_PREVIOUS não pode ser igual a HERMES_ENCRYPTION_KEY")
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
	for _, origin := range cfg.CORSOrigins {
		// A API responde com credenciais: a lista de origens é fechada, sem curinga.
		if strings.Contains(origin, "*") {
			return cfg, errors.New("HERMES_CORS_ORIGINS não aceita curinga: liste as origens exatas")
		}
	}
	switch cfg.MailProvider {
	case "brevo", "none":
	default:
		return cfg, errors.New("HERMES_MAIL_PROVIDER deve ser brevo ou none")
	}
	if cfg.MailEnabled && cfg.MailProvider != "none" && !strings.Contains(cfg.MailFrom, "@") {
		return cfg, errors.New("HERMES_MAIL_FROM deve ser um endereço de e-mail do domínio autenticado")
	}
	if cfg.MailReplyTo != "" && !strings.Contains(cfg.MailReplyTo, "@") {
		return cfg, errors.New("HERMES_MAIL_REPLY_TO deve ser um endereço de e-mail")
	}
	cfg.AppBaseURL = strings.TrimRight(strings.TrimSpace(cfg.AppBaseURL), "/")
	if cfg.AppBaseURL == "" {
		return cfg, errors.New("HERMES_APP_BASE_URL não pode ser vazio: é a base dos links do e-mail")
	}
	if !cfg.IsDevelopment() && !strings.HasPrefix(cfg.AppBaseURL, "https://") {
		return cfg, errors.New("HERMES_APP_BASE_URL deve ser https fora de development")
	}
	switch cfg.StorageDriver {
	case "volume", "bucket", "auto":
	default:
		return cfg, errors.New("HERMES_STORAGE_DRIVER deve ser volume, bucket ou auto")
	}
	if cfg.StorageDriver == "bucket" {
		var ausentes []string
		if cfg.BucketEndpoint == "" {
			ausentes = append(ausentes, "BUCKET_ENDPOINT")
		}
		if cfg.BucketName == "" {
			ausentes = append(ausentes, "BUCKET_NAME")
		}
		if cfg.BucketAccessKeyID == "" {
			ausentes = append(ausentes, "BUCKET_ACCESS_KEY_ID")
		}
		if cfg.BucketSecretAccessKey == "" {
			ausentes = append(ausentes, "BUCKET_SECRET_ACCESS_KEY")
		}
		if len(ausentes) > 0 {
			return cfg, fmt.Errorf("HERMES_STORAGE_DRIVER=bucket exige: %s", strings.Join(ausentes, ", "))
		}
	}
	if cfg.StorageDriver != "bucket" {
		if cfg.StorageRoot == "" {
			return cfg, errors.New("HERMES_STORAGE_ROOT não pode ser vazio")
		}
		if !cfg.IsDevelopment() && !filepath.IsAbs(cfg.StorageRoot) {
			return cfg, errors.New("HERMES_STORAGE_ROOT deve ser caminho absoluto do volume fora de development")
		}
	}
	if cfg.MetricsToken != "" && len(cfg.MetricsToken) < 32 {
		return cfg, errors.New("HERMES_METRICS_TOKEN deve ter pelo menos 32 caracteres (ou ficar vazio para desligar /metrics)")
	}
	return cfg, nil
}

func (c Config) IsProduction() bool {
	return c.Env == "production"
}

func (c Config) IsDevelopment() bool {
	return c.Env == "development"
}

func (c Config) MailEnabled() bool {
	return c.MailAPIKey != "" && c.MailFrom != ""
}

func (c Config) AIEnabled() bool {
	return c.AIAPIKey != ""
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
