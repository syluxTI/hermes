// Comando worker: processo separado que executa as tarefas das filas de ingestão e de relatórios.
//
// Usa a mesma configuração da API (config.Load). Em desenvolvimento a API já embute um worker
// (HERMES_WORKER_INLINE); este binário é o que roda em produção, na imagem que traz o Tesseract.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sylux/hermes/services/api/internal/ai"
	"github.com/sylux/hermes/services/api/internal/audits"
	"github.com/sylux/hermes/services/api/internal/documents"
	"github.com/sylux/hermes/services/api/internal/ingestion"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/ingestion/pdfocr"
	"github.com/sylux/hermes/services/api/internal/integrations"
	"github.com/sylux/hermes/services/api/internal/leakage"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/config"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/health"
	"github.com/sylux/hermes/services/api/internal/platform/housekeeping"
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
)

var buildVersion = "dev"

const (
	expireInterval    = time.Hour
	reconcileInterval = time.Minute
)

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

	ocr := pdfocr.NewTesseract(pdfocr.TesseractOptions{})
	if available, reason := ocr.Status(); available {
		logger.Info("motor de OCR disponível", slog.String("motor", ocr.Name()), slog.String("idioma", ocr.Language()))
	} else {
		// Sem OCR o worker segue: PDF digitalizado falha com motivo explícito, nunca com valor inventado.
		logger.Warn("motor de OCR indisponível: PDFs digitalizados serão recusados", slog.String("motivo", reason))
	}
	parser := parsers.New(pdfocr.NewPDF(ocr, pdfocr.Options{}))

	ingestionService := ingestion.NewService(ingestion.NewRepository(database), store, queue, parser, settings)
	reportRepo := reports.NewRepository(database)
	reportService := reports.NewService(reportRepo, store, queue)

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
		documentStore, queue, parser)
	taxService := tax.NewService(tax.NewRepository(database))
	reconciliationService := reconciliation.NewService(reconciliation.NewRepository(database), settings, queue)
	auditsService := audits.NewService(database, settings, queue)
	leakageService := leakage.NewService(database, settings, queue)

	// A mesma chave da API: o worker decifra as credenciais de integração para sincronizar.
	previousKeys := map[int]string{}
	if cfg.EncryptionKeyPrevious != "" {
		previousKeys[cfg.EncryptionKeyVersion-1] = cfg.EncryptionKeyPrevious
	}
	cipher, err := crypto.NewVersionedCipher(cfg.EncryptionKey, cfg.EncryptionKeyVersion, previousKeys)
	if err != nil {
		logger.Error("chave de criptografia inválida", slog.String("erro", err.Error()))
		os.Exit(1)
	}
	ingestionService.UseSealer(cipher)
	integrationsService := integrations.NewService(database, cipher, queue, integrations.DefaultRegistry(), settings, logger)
	vault := ops.NewVault(database, cipher)

	expectedVersion, err := migrate.Latest(cfg.MigrationsDir)
	if err != nil {
		logger.Warn("diretório de migrações não encontrado", slog.String("erro", err.Error()))
	}
	aiService := ai.NewService(database, settings, queue, ai.NewVaultProvider(vault, ai.AnthropicOptions{}),
		ai.Options{Model: cfg.AIModel, Documents: documentService, Reconciliation: reconciliationService})
	mailSender := mail.NewVaultSender(vault, mail.BrevoOptions{})
	notifyService := notify.NewService(database, queue, mailSender, notify.Options{
		From:    mail.Address{Name: cfg.MailFromName, Email: cfg.MailFrom},
		ReplyTo: replyTo(cfg.MailReplyTo),
		BaseURL: cfg.AppBaseURL,
		Enabled: cfg.MailEnabled && cfg.MailProvider != "none",
	}, logger)
	ingestionService.UseMailer(notifyService)
	reportRepo.UseMailer(notifyService)
	reconciliationService.UseMailer(notifyService)
	auditsService.UseMailer(notifyService)
	leakageService.UseMailer(notifyService)
	integrationsService.UseMailer(notifyService)
	taxService.UseMailer(notifyService)
	queues := []string{ingestion.QueueName, reports.QueueName, documents.QueueName, reconciliation.QueueName, integrations.QueueName, audits.QueueName, leakage.QueueName, ai.QueueName, notify.QueueName}
	metricsRegistry := metrics.NewRegistry()
	metrics.RegisterProcess(metricsRegistry, "hermes-worker", buildVersion)
	metrics.RegisterPool(metricsRegistry, database.Pool())
	metrics.RegisterSchema(metricsRegistry, database, expectedVersion)
	metrics.RegisterTasks(metricsRegistry, database, queues, 15*time.Second)

	runner := jobs.NewRunner(queue, jobs.RunnerOptions{
		Queues:      queues,
		Concurrency: cfg.WorkerConcurrency,
		Observer:    metrics.JobObserver(metricsRegistry),
	})

	// Saúde e métricas do worker: sem isto a plataforma não tem como saber se ele está pronto.
	healthDone := make(chan struct{})
	go func() {
		defer close(healthDone)
		if !health.Enabled(cfg.WorkerHTTPPort) {
			return
		}
		mux := health.Mux(logger,
			[]health.Check{
				health.Ping("postgres", database),
				health.Ping("redis", cache),
				health.Migrations(database, expectedVersion),
				health.WritableDir("storage", cfg.StorageRoot),
			},
			health.Routes{"/metrics": metricsRegistry.HandlerFor(func(ctx context.Context) string {
				token, err := vault.Secret(ctx, ops.CredentialMetricsToken)
				if err != nil {
					logger.Error("token de métricas do cofre ilegível", slog.String("erro", err.Error()))
					return ""
				}
				return token
			})})
		if err := health.Serve(ctx, cfg.WorkerHTTPPort, mux, logger); err != nil {
			logger.Error("servidor de saúde do worker encerrou com erro", slog.String("erro", err.Error()))
			stop()
		}
	}()
	ingestionService.RegisterJobs(runner)
	documentService.RegisterJobs(runner)
	notifyService.RegisterJobs(runner)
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
	runner.Handle(reports.TaskType, func(ctx context.Context, job jobs.Job) error {
		return reportService.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
	})

	// Rotinas periódicas: expiração de relatórios e encerramento de ingestões e relatórios cuja
	// tarefa morreu, falhou ou foi cancelada (sem isso eles ficariam presos em estado transitório).
	expireDone := make(chan struct{})
	go func() {
		defer close(expireDone)
		housekeeping.Run(ctx, logger, metrics.InstrumentRoutines(metricsRegistry,
			housekeeping.Routine{Name: "expiração de relatórios", Interval: expireInterval, Run: reportService.ExpireDue},
			housekeeping.Routine{Name: "reconciliação de ingestões presas", Interval: reconcileInterval, Run: ingestionService.ReconcileStuck},
			housekeeping.Routine{Name: "encerramento de auditorias presas", Interval: reconcileInterval, Run: auditsService.ReconcileStuck},
			housekeeping.Routine{Name: "encerramento de detecções de vazamento presas", Interval: reconcileInterval, Run: leakageService.ReconcileStuck},
			housekeeping.Routine{Name: "encerramento de análises de IA presas", Interval: reconcileInterval, Run: aiService.ReconcileStuck},
			housekeeping.Routine{Name: "reconciliação de integrações presas", Interval: reconcileInterval, Run: integrationsService.ReconcileStuck},
			housekeeping.Routine{Name: "agendamento de sincronizações", Interval: reconcileInterval, Run: integrationsService.ScheduleDue},
			housekeeping.Routine{Name: "encerramento de execuções de conciliação presas", Interval: reconcileInterval, Run: reconciliationService.ReconcileStuck},
			housekeeping.Routine{Name: "reconciliação de leituras de documento presas", Interval: reconcileInterval, Run: documentService.ReconcileStuck},
			housekeeping.Routine{Name: "expurgo de retenção de documentos", Interval: 24 * time.Hour, Run: documentService.PurgeExpired},
			housekeeping.Routine{Name: "expiração de regras tributárias", Interval: time.Hour, Run: taxService.DetectExpired},
			housekeeping.Routine{Name: "reconciliação de relatórios presos", Interval: reconcileInterval, Run: reportService.ReconcileStuck})...)
	}()

	logger.Info("hermes-worker iniciado",
		slog.String("env", cfg.Env),
		slog.String("build", buildVersion),
		slog.Int("concorrencia", cfg.WorkerConcurrency))
	// Run só retorna depois de esperar os handlers em curso e devolver à fila o que não terminou.
	if err := runner.Run(ctx); err != nil {
		logger.Error("worker encerrou com erro", slog.String("erro", err.Error()))
		stop()
		<-expireDone
		<-healthDone
		os.Exit(1)
	}
	<-expireDone
	<-healthDone
	logger.Info("hermes-worker encerrado")
}

func replyTo(address string) *mail.Address {
	if strings.TrimSpace(address) == "" {
		return nil
	}
	return &mail.Address{Email: address}
}
