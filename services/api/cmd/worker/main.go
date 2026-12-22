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
	"syscall"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/ingestion/pdfocr"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/config"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/housekeeping"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/logx"
	"github.com/sylux/hermes/services/api/internal/platform/redisx"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
	"github.com/sylux/hermes/services/api/internal/reports"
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

	store, err := storage.New(cfg.StorageRoot, cfg.StorageMaxSize)
	if err != nil {
		logger.Error("armazenamento de documentos indisponível", slog.String("erro", err.Error()))
		os.Exit(1)
	}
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
	reportService := reports.NewService(reports.NewRepository(database), store, queue)

	runner := jobs.NewRunner(queue, jobs.RunnerOptions{
		Queues:      []string{ingestion.QueueName, reports.QueueName},
		Concurrency: cfg.WorkerConcurrency,
	})
	ingestionService.RegisterJobs(runner)
	runner.Handle(reports.TaskType, func(ctx context.Context, job jobs.Job) error {
		return reportService.HandleJob(ctx, job.Payload, job.Attempt, job.MaxAttempts)
	})

	// Rotinas periódicas: expiração de relatórios e encerramento de ingestões e relatórios cuja
	// tarefa morreu, falhou ou foi cancelada (sem isso eles ficariam presos em estado transitório).
	expireDone := make(chan struct{})
	go func() {
		defer close(expireDone)
		housekeeping.Run(ctx, logger,
			housekeeping.Routine{Name: "expiração de relatórios", Interval: expireInterval, Run: reportService.ExpireDue},
			housekeeping.Routine{Name: "reconciliação de ingestões presas", Interval: reconcileInterval, Run: ingestionService.ReconcileStuck},
			housekeeping.Routine{Name: "reconciliação de relatórios presos", Interval: reconcileInterval, Run: reportService.ReconcileStuck})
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
		os.Exit(1)
	}
	<-expireDone
	logger.Info("hermes-worker encerrado")
}
