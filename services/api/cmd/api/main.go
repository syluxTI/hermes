package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/config"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/platform/logx"
	"github.com/sylux/hermes/services/api/internal/platform/migrate"
	"github.com/sylux/hermes/services/api/internal/platform/redisx"
	"github.com/sylux/hermes/services/api/internal/tenancy"
)

var buildVersion = "dev"

func main() {
	cfg, err := config.Load()
	logger := logx.New(cfg.Env)
	if err != nil {
		logger.Error("configuração inválida", slog.String("erro", err.Error()))
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	database, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("PostgreSQL indisponível", slog.String("erro", err.Error()))
		os.Exit(1)
	}
	defer database.Close()

	cache, err := redisx.Open(ctx, cfg.RedisURL)
	if err != nil {
		logger.Error("Redis indisponível", slog.String("erro", err.Error()))
		os.Exit(1)
	}
	defer func() { _ = cache.Close() }()

	cipher, err := crypto.NewCipher(cfg.EncryptionKey)
	if err != nil {
		logger.Error("chave de criptografia inválida", slog.String("erro", err.Error()))
		os.Exit(1)
	}

	issuer, err := identity.NewTokenIssuer(cfg.JWTSeed, cfg.AccessTokenTTL, cfg.MFATokenTTL)
	if err != nil {
		logger.Error("semente JWT inválida", slog.String("erro", err.Error()))
		os.Exit(1)
	}

	expectedVersion, err := migrate.Latest(cfg.MigrationsDir)
	if err != nil {
		logger.Warn("diretório de migrações não encontrado", slog.String("erro", err.Error()))
	}

	identityRepo := identity.NewRepository(database.Pool())
	identityService := identity.NewService(identityRepo, issuer, cipher, cfg.RefreshTokenTTL)
	identityService.SetLockPolicy(cfg.LoginLockLimit, cfg.LoginLockWindow)
	identityService.SetMFAEnforced(cfg.MFAEnforced)
	identityHandler := identity.NewHandler(identityService, identity.HandlerOptions{
		CookieDomain: cfg.CookieDomain,
		CookieSecure: cfg.CookieSecure,
		RefreshTTL:   cfg.RefreshTokenTTL,
		LoginLimit:   cfg.LoginRateLimit,
		LoginWindow:  cfg.LoginRateWindow,
		RedisClient:  cache,
	})
	clientHandler := tenancy.NewHandler(tenancy.NewRepository(database))

	if cfg.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	}
	router := gin.New()
	if err := router.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		logger.Error("proxies confiáveis inválidos", slog.String("erro", err.Error()))
		os.Exit(1)
	}
	router.Use(httpx.RequestIDMiddleware(), httpx.Recovery(logger), httpx.Logger(logger), httpx.SecurityHeaders())
	router.Use(cors.New(cors.Config{
		AllowOrigins:     cfg.CORSOrigins,
		AllowMethods:     []string{"GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization", "X-Request-Id", "Idempotency-Key"},
		ExposeHeaders:    []string{"X-Request-Id", "X-RateLimit-Remaining"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))

	router.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	router.GET("/readyz", func(c *gin.Context) {
		checks := gin.H{"postgres": "ok", "redis": "ok", "migrations": "ok"}
		status := http.StatusOK

		if err := database.Ping(c.Request.Context()); err != nil {
			checks["postgres"] = "falha"
			status = http.StatusServiceUnavailable
		}
		if err := cache.Ping(c.Request.Context()); err != nil {
			checks["redis"] = "falha"
			status = http.StatusServiceUnavailable
		}
		applied, err := database.SchemaVersion(c.Request.Context())
		switch {
		case err != nil:
			checks["migrations"] = "nenhuma migração aplicada"
			status = http.StatusServiceUnavailable
		case expectedVersion != "" && applied != expectedVersion:
			checks["migrations"] = "versão aplicada " + applied + " difere da esperada " + expectedVersion
			status = http.StatusServiceUnavailable
		default:
			checks["migrations"] = applied
		}
		c.JSON(status, gin.H{"status": map[bool]string{true: "ready", false: "not_ready"}[status == http.StatusOK], "checks": checks})
	})

	router.GET("/version", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"service":         "hermes-api",
			"build":           buildVersion,
			"env":             cfg.Env,
			"schema_expected": expectedVersion,
			"engine_version":  "0.0.0",
			"ruleset_version": "0.0.0",
		})
	})

	v1 := router.Group("/api/v1")
	identityHandler.RegisterPublic(v1)

	private := v1.Group("")
	private.Use(identity.Authenticate(identityService))
	identityHandler.RegisterPrivate(private)
	clientHandler.Register(private)

	server := &http.Server{
		Addr:              ":" + cfg.HTTPPort,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		logger.Info("hermes-api iniciado",
			slog.String("porta", cfg.HTTPPort),
			slog.String("env", cfg.Env),
			slog.String("build", buildVersion))
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("servidor encerrou com erro", slog.String("erro", err.Error()))
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("encerrando hermes-api")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("encerramento forçado", slog.String("erro", err.Error()))
	}
}
