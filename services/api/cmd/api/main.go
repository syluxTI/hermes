package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"

	"github.com/sylux/hermes/services/api/internal/accounts"
	"github.com/sylux/hermes/services/api/internal/ai"
	"github.com/sylux/hermes/services/api/internal/audits"
	auditengine "github.com/sylux/hermes/services/api/internal/audits/engine"
	"github.com/sylux/hermes/services/api/internal/contracts"
	"github.com/sylux/hermes/services/api/internal/dashboard"
	"github.com/sylux/hermes/services/api/internal/disputes"
	"github.com/sylux/hermes/services/api/internal/documents"
	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/ingestion"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/ingestion/pdfocr"
	"github.com/sylux/hermes/services/api/internal/integrations"
	"github.com/sylux/hermes/services/api/internal/leakage"
	"github.com/sylux/hermes/services/api/internal/ledger"
	"github.com/sylux/hermes/services/api/internal/legal"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/config"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/housekeeping"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/logx"
	"github.com/sylux/hermes/services/api/internal/platform/mail"
	"github.com/sylux/hermes/services/api/internal/platform/metrics"
	"github.com/sylux/hermes/services/api/internal/platform/migrate"
	"github.com/sylux/hermes/services/api/internal/platform/redisx"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
	"github.com/sylux/hermes/services/api/internal/reconciliation"
	"github.com/sylux/hermes/services/api/internal/reports"
	"github.com/sylux/hermes/services/api/internal/tax"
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

	previousKeys := map[int]string{}
	if cfg.EncryptionKeyPrevious != "" {
		previousKeys[cfg.EncryptionKeyVersion-1] = cfg.EncryptionKeyPrevious
	}
	cipher, err := crypto.NewVersionedCipher(cfg.EncryptionKey, cfg.EncryptionKeyVersion, previousKeys)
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

	legalService := legal.NewService(database, cfg.RefreshTokenTTL, logger)
	if err := legalService.EnsureSeeded(ctx); err != nil {
		logger.Error("publicação inicial dos documentos legais falhou", slog.String("erro", err.Error()))
		os.Exit(1)
	}
	legalHandler := legal.NewHandler(legalService, legal.Options{
		CookieDomain: cfg.CookieDomain,
		CookieSecure: cfg.CookieSecure,
	})

	bucketConfig := storage.BucketConfig{
		Endpoint:        cfg.BucketEndpoint,
		Bucket:          cfg.BucketName,
		AccessKeyID:     cfg.BucketAccessKeyID,
		SecretAccessKey: cfg.BucketSecretAccessKey,
		Region:          cfg.BucketRegion,
		URLStyle:        cfg.BucketURLStyle,
	}
	storeChoice, err := storage.OpenBackend(storage.Target{
		Driver: cfg.StorageDriver, Root: cfg.StorageRoot, Prefix: "operational",
		MaxSize: cfg.StorageMaxSize, Bucket: bucketConfig,
	})
	if err != nil {
		logger.Error("armazenamento de documentos indisponível", slog.String("erro", err.Error()))
		os.Exit(1)
	}
	store := storeChoice.Backend
	logger.Info("armazenamento operacional pronto",
		slog.String("driver", storeChoice.Driver),
		slog.String("raiz", store.Root()),
		slog.String("motivo", storeChoice.Reason))
	queue := jobs.NewQueue(database, cache.Raw(), logger)

	settings := ops.NewSettings(database)
	vault := ops.NewVault(database, cipher)
	opsHandler := ops.NewHandler(ops.NewRepository(database), settings)
	opsHandler.SetVault(vault)
	opsHandler.SetWaker(queue)
	accountHandler := accounts.NewHandler(accounts.NewRepository(database), cipher)
	ledgerHandler := ledger.NewHandler(ledger.NewRepository(database))
	reportRepo := reports.NewRepository(database)
	reportService := reports.NewService(reportRepo, store, queue)
	reportHandler := reports.NewHandler(reportService)
	dashboardHandler := dashboard.NewHandler(dashboard.NewRepository(database))

	ingestionParser := parsers.New(pdfocr.NewPDF(pdfocr.NewTesseract(pdfocr.TesseractOptions{}), pdfocr.Options{}))
	ingestionService := ingestion.NewService(ingestion.NewRepository(database), store, queue, ingestionParser, settings).
		UseSealer(cipher)
	ingestionHandler := ingestion.NewHandler(ingestionService)
	ingestionHandler.SetMaxRequestBytes(int64(ingestion.MaxUploadFiles)*cfg.StorageMaxSize + 1<<20)

	// Raiz própria para a biblioteca de documentos: o armazenamento é endereçado por conteúdo, e o
	// descarte de ingestão ou a expiração de relatório nunca pode alcançar o original de um documento.
	documentChoice, err := storage.OpenBackend(storage.Target{
		Driver: cfg.StorageDriver, Root: filepath.Join(cfg.StorageRoot, "documents"), Prefix: "documents",
		MaxSize: cfg.StorageMaxSize, Bucket: bucketConfig,
	})
	if err != nil {
		logger.Error("armazenamento da biblioteca de documentos indisponível", slog.String("erro", err.Error()))
		os.Exit(1)
	}
	documentStore := documentChoice.Backend
	logger.Info("armazenamento da biblioteca pronto",
		slog.String("driver", documentChoice.Driver),
		slog.String("raiz", documentStore.Root()))
	documentService := documents.NewService(
		documents.NewRepository(database, documents.RetentionPolicy{
			FiscalYears:   cfg.RetentionFiscalYears,
			ContractYears: cfg.RetentionContractYears,
			PurgeEnabled:  cfg.RetentionPurgeEnabled,
		}),
		documentStore, queue, ingestionParser)
	taxService := tax.NewService(tax.NewRepository(database))
	documentHandler := documents.NewHandler(documentService, cfg.StorageMaxSize)
	contractsService := contracts.NewService(database)
	contractHandler := contracts.NewHandler(contractsService)
	taxHandler := tax.NewHandler(taxService)
	reconciliationService := reconciliation.NewService(reconciliation.NewRepository(database), settings, queue)
	reconciliationHandler := reconciliation.NewHandler(reconciliationService)
	integrationsService := integrations.NewService(database, cipher, queue, integrations.DefaultRegistry(), settings, logger)
	integrationsHandler := integrations.NewHandler(integrationsService, logger)
	auditsService := audits.NewService(database, settings, queue)
	leakageService := leakage.NewService(database, settings, queue)
	disputesService := disputes.NewService(database)

	aiService := ai.NewService(database, settings, queue, ai.NewVaultProvider(vault, ai.AnthropicOptions{}),
		ai.Options{Model: cfg.AIModel, Documents: documentService, Reconciliation: reconciliationService})
	mailSender := mail.NewVaultSender(vault, mail.BrevoOptions{})
	notifyService := notify.NewService(database, queue, mailSender, notify.Options{
		From:    mail.Address{Name: cfg.MailFromName, Email: cfg.MailFrom},
		ReplyTo: replyTo(cfg.MailReplyTo),
		BaseURL: cfg.AppBaseURL,
		Enabled: cfg.MailEnabled && cfg.MailProvider != "none",
	}, logger)
	identityHandler.SetMailer(notifyService)
	identityService.UseMailer(notifyService)
	ingestionService.UseMailer(notifyService)
	reportRepo.UseMailer(notifyService)
	reconciliationService.UseMailer(notifyService)
	auditsService.UseMailer(notifyService)
	leakageService.UseMailer(notifyService)
	integrationsService.UseMailer(notifyService)
	disputesService.UseMailer(notifyService)
	taxService.UseMailer(notifyService)
	contractsService.UseMailer(notifyService)
	allQueues := []string{reports.QueueName, ingestion.QueueName, documents.QueueName, reconciliation.QueueName,
		integrations.QueueName, audits.QueueName, leakage.QueueName, ai.QueueName, notify.QueueName}
	metricsRegistry := metrics.NewRegistry()
	metrics.RegisterProcess(metricsRegistry, "hermes-api", buildVersion)
	metrics.RegisterPool(metricsRegistry, database.Pool())
	metrics.RegisterSchema(metricsRegistry, database, expectedVersion)
	metrics.RegisterTasks(metricsRegistry, database, allQueues, 15*time.Second)

	workerDone := make(chan struct{})
	if cfg.WorkerInline {
		runner := jobs.NewRunner(queue, jobs.RunnerOptions{
			Queues:      allQueues,
			Concurrency: cfg.WorkerConcurrency,
			Observer:    metrics.JobObserver(metricsRegistry),
		})
		runner.Handle(reports.TaskType, func(ctx context.Context, job jobs.Job) error {
			return reportService.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
		})
		notifyService.RegisterJobs(runner)
		ingestionService.RegisterJobs(runner)
		documentService.RegisterJobs(runner)
		integrationsService.RegisterJobs(runner)
		runner.Handle(ai.TaskType, func(ctx context.Context, job jobs.Job) error {
			return aiService.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
		})
		runner.Handle(audits.TaskType, func(ctx context.Context, job jobs.Job) error {
			return auditsService.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
		})
		runner.Handle(leakage.TaskType, func(ctx context.Context, job jobs.Job) error {
			return leakageService.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
		})
		runner.Handle(reconciliation.TaskType, func(ctx context.Context, job jobs.Job) error {
			return reconciliationService.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
		})
		// As mesmas rotinas periódicas do cmd/worker: sem elas, com o worker embutido, relatório
		// vencido não expira e ingestão ou relatório com tarefa morta fica preso.
		housekeepingDone := make(chan struct{})
		go func() {
			defer close(housekeepingDone)
			housekeeping.Run(ctx, logger, metrics.InstrumentRoutines(metricsRegistry,
				housekeeping.Routine{Name: "expiração de relatórios", Interval: time.Hour, Run: reportService.ExpireDue},
				housekeeping.Routine{Name: "reconciliação de ingestões presas", Interval: time.Minute, Run: ingestionService.ReconcileStuck},
				housekeeping.Routine{Name: "encerramento de auditorias presas", Interval: time.Minute, Run: auditsService.ReconcileStuck},
				housekeeping.Routine{Name: "encerramento de detecções de vazamento presas", Interval: time.Minute, Run: leakageService.ReconcileStuck},
				housekeeping.Routine{Name: "encerramento de análises de IA presas", Interval: time.Minute, Run: aiService.ReconcileStuck},
				housekeeping.Routine{Name: "reconciliação de integrações presas", Interval: time.Minute, Run: integrationsService.ReconcileStuck},
				housekeeping.Routine{Name: "agendamento de sincronizações", Interval: time.Minute, Run: integrationsService.ScheduleDue},
				housekeeping.Routine{Name: "encerramento de execuções de conciliação presas", Interval: time.Minute, Run: reconciliationService.ReconcileStuck},
				housekeeping.Routine{Name: "reconciliação de leituras de documento presas", Interval: time.Minute, Run: documentService.ReconcileStuck},
				housekeeping.Routine{Name: "expurgo de retenção de documentos", Interval: 24 * time.Hour, Run: documentService.PurgeExpired},
				housekeeping.Routine{Name: "expiração de regras tributárias", Interval: time.Hour, Run: taxService.DetectExpired},
				housekeeping.Routine{Name: "reconciliação de relatórios presos", Interval: time.Minute, Run: reportService.ReconcileStuck})...)
		}()
		go func() {
			defer close(workerDone)
			if err := runner.Run(ctx); err != nil {
				logger.Error("worker embutido encerrou com erro", slog.String("erro", err.Error()))
			}
			// As rotinas usam o banco: o pool só pode fechar depois que elas pararem.
			<-housekeepingDone
		}()
	} else {
		close(workerDone)
	}

	if cfg.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	}
	router := gin.New()
	if err := router.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		logger.Error("proxies confiáveis inválidos", slog.String("erro", err.Error()))
		os.Exit(1)
	}
	router.Use(metrics.Middleware(metricsRegistry))
	router.Use(httpx.RequestIDMiddleware(), httpx.Recovery(logger), httpx.Logger(logger), httpx.SecurityHeaders())
	router.Use(cors.New(cors.Config{
		AllowOrigins:     cfg.CORSOrigins,
		AllowMethods:     []string{"GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization", "X-Request-Id", "Idempotency-Key"},
		ExposeHeaders:    []string{"X-Request-Id", "X-RateLimit-Remaining"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))
	// Teto global de corpo: 1 MiB para JSON; envio de arquivos tem o teto do upload.
	const maxJSONBody = 1 << 20
	router.Use(httpx.BodyLimit(maxJSONBody, int64(ingestion.MaxUploadFiles)*cfg.StorageMaxSize+1<<20))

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

	router.GET("/metrics", gin.WrapH(metricsRegistry.HandlerFor(func(ctx context.Context) string {
		token, err := vault.Secret(ctx, ops.CredentialMetricsToken)
		if err != nil {
			logger.Error("token de métricas do cofre ilegível", slog.String("erro", err.Error()))
			return ""
		}
		return token
	})))

	router.GET("/version", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"service":         "hermes-api",
			"build":           buildVersion,
			"env":             cfg.Env,
			"schema_expected": expectedVersion,
			"engine_version":  auditengine.Version,
			"ruleset_version": auditengine.RulesetVersion,
		})
	})

	v1 := router.Group("/api/v1")
	identityHandler.RegisterPublic(v1)
	integrationsHandler.RegisterPublic(v1)
	legalHandler.RegisterPublic(v1)

	private := v1.Group("")
	private.Use(identity.Authenticate(identityService))
	private.Use(legal.RequireAcceptance(legalService))
	legalHandler.RegisterPrivate(private)
	identityHandler.RegisterPrivate(private)
	clientHandler.Register(private)
	accountHandler.Register(private)
	ledgerHandler.Register(private)
	reportHandler.Register(private)
	dashboardHandler.Register(private)
	opsHandler.Register(private)
	ingestionHandler.Register(private)
	documentHandler.Register(private)
	contractHandler.Register(private)
	taxHandler.Register(private)
	reconciliationHandler.Register(private)
	integrationsHandler.Register(private)
	audits.NewHandler(auditsService).Register(private)
	disputes.NewHandler(disputesService).Register(private)
	leakage.NewHandler(leakageService).Register(private)
	ai.NewHandler(aiService).Register(private)

	server := &http.Server{
		Addr:              ":" + cfg.HTTPPort,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		WriteTimeout:      5 * time.Minute,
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
	// O worker devolve à fila o que não terminou usando o banco: só depois disso o pool pode fechar.
	<-workerDone
}

func replyTo(address string) *mail.Address {
	if strings.TrimSpace(address) == "" {
		return nil
	}
	return &mail.Address{Email: address}
}
