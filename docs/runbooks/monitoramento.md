# Runbook · monitoramento, métricas e alertas

## O que existe

| Peça | Onde | Estado em 22/12/2026 |
|---|---|---|
| Registro de métricas, middleware HTTP, coletores | `services/api/internal/platform/metrics` | implementado e testado (inclusive contra o banco real e com `promtool check metrics`) |
| `/healthz` e `/readyz` do worker, servidor HTTP próprio | `services/api/internal/platform/health` | implementado e testado (servidor real em porta efêmera contra o PostgreSQL local) |
| Gancho de resultado de tarefa | `jobs.RunnerOptions.Observer` | implementado; a suíte de `platform/jobs` continua passando |
| Regras de alerta | `infra/monitoring/alerts.yml` | 16 regras, validadas com `promtool check rules` |
| Exemplo de coleta | `infra/monitoring/prometheus.example.yml` | validado com `promtool check config` |
| **Ligação nos dois `main.go`** | `cmd/api/main.go`, `cmd/worker/main.go` | **não feita** — arquivos reservados ao coordenador; linhas abaixo |
| Prometheus / Alertmanager em algum ambiente | — | **não existe**; nenhum alerta está ativo em lugar nenhum |

Enquanto a ligação não for feita, a API não tem `/metrics` e o worker não expõe porta. Enquanto não
houver um coletor instalado, as regras de alerta são um arquivo, não um alarme.

## Proteção de `/metrics`

Decisão: **token de configuração**, `Authorization: Bearer <HERMES_METRICS_TOKEN>`.

- Sem `HERMES_METRICS_TOKEN` a rota responde **404** — desligada por padrão, nunca aberta.
- O token tem no mínimo 32 caracteres (`config.Load` recusa menos) e é comparado em tempo constante.
- Token em vez de restrição por rede porque a API é alcançada pelo proxy público do `hermes-web`
  (`/api` → API) e pela rede privada da Railway ao mesmo tempo; um filtro por IP de origem atrás de
  proxy é frágil. Recomendação adicional: o nginx do `hermes-web` só encaminha `/api`, então
  `/metrics` da API já não é alcançável pelo domínio público — mantenha assim.
- O worker serve `/metrics` na porta de saúde (`HERMES_WORKER_HTTP_PORT`, 8090), que não deve
  receber domínio público.

**Nenhuma métrica carrega dado de cliente.** Não há rótulo por cliente, usuário, empresa, conta ou
valor financeiro; a rota da requisição é a rota *registrada* (`/api/v1/clients/:id`), nunca o
caminho bruto; requisição que não casa com rota nenhuma vira `route="nao_mapeada"`. Isso é
verificado por teste (`TestMiddlewareUsesRegisteredRouteNeverRawPath`,
`TestTasksPoolAndSchemaCollectorsAgainstDatabase`).

## Métricas

| Métrica | Tipo | Rótulos | Significado |
|---|---|---|---|
| `hermes_build_info` | gauge | `service`, `build`, `go_version` | sempre 1; identifica versão/build |
| `hermes_process_start_time_seconds` | gauge | — | instante de início do processo |
| `hermes_go_goroutines`, `hermes_go_heap_alloc_bytes` | gauge | — | sinais do processo |
| `hermes_http_requests_total` | counter | `route`, `method`, `status` | requisições por rota registrada, método e status |
| `hermes_http_request_duration_seconds` | histogram | `route`, `method` | latência |
| `hermes_http_requests_in_flight` | gauge | — | requisições em atendimento |
| `hermes_tasks` | gauge | `queue`, `status` | tarefas de máquina por fila e estado (`queued`, `running`, `succeeded`, `failed`, `dead_letter`) |
| `hermes_tasks_oldest_queued_age_seconds` | gauge | `queue` | espera da tarefa enfileirada e vencida mais antiga; 0 se não há |
| `hermes_tasks_running_expired` | gauge | `queue` | tarefas em execução com a trava vencida |
| `hermes_jobs_total` | counter | `queue`, `type`, `outcome` | execuções por resultado (`sucesso`, `nova_tentativa`, `dead_letter`, `devolvida`, `trava_perdida`) |
| `hermes_job_failures_total` | counter | `queue`, `type` | execuções que falharam (`nova_tentativa` + `dead_letter`) |
| `hermes_job_duration_seconds` | histogram | `queue`, `type` | duração das execuções |
| `hermes_housekeeping_runs_total` | counter | `routine`, `result` | execuções das rotinas periódicas |
| `hermes_housekeeping_changed_total` | counter | `routine` | registros alterados pelas rotinas |
| `hermes_housekeeping_last_success_timestamp_seconds` | gauge | `routine` | último sucesso; ausente se nunca concluiu |
| `hermes_housekeeping_interval_seconds` | gauge | `routine` | intervalo configurado |
| `hermes_db_pool_connections` | gauge | `state` | conexões `acquired`, `idle`, `constructing` |
| `hermes_db_pool_max_connections` | gauge | — | teto do pool (20) |
| `hermes_db_pool_acquire_total`, `_wait_total`, `_canceled_total`, `_duration_seconds_total` | counter | — | aquisições; `_wait_total` > 0 crescente = pool esgotado |
| `hermes_schema_info` | gauge | `applied`, `expected` | migração aplicada × esperada |
| `hermes_schema_up_to_date` | gauge | — | 1 se iguais |
| `hermes_metrics_collector_up` | gauge | `collector` | 0 quando um coletor falha — as medidas dele ficam **ausentes**, não zeradas |

As contagens de fila vêm de uma consulta agregada em `tasks` (escopo irrestrito, sem identificador
de cliente na saída), reaproveitada por 15 segundos para que a coleta não pese no banco.
`hermes_jobs_total` e os contadores HTTP são por processo: zeram no reinício (use `rate`/`increase`).

O que **não** é medido pela aplicação e precisa vir da plataforma: uso de disco do volume de
documentos e do banco, memória e CPU do contêiner, disponibilidade vista de fora (sonda externa em
`/readyz`).

## Ligação

Linhas para o coordenador. Compilam contra o código atual (os testes `TestFullPageAgainstDatabase`
e `TestServeAnswersReadyzAgainstRealDatabaseAndShutsDown` montam exatamente estas peças).

### `cmd/api/main.go`

```go
import "github.com/sylux/hermes/services/api/internal/platform/metrics"

// depois de `expectedVersion` e de `queue`:
allQueues := []string{reports.QueueName, ingestion.QueueName, documents.QueueName, reconciliation.QueueName,
	integrations.QueueName, audits.QueueName, leakage.QueueName}
metricsRegistry := metrics.NewRegistry()
metrics.RegisterProcess(metricsRegistry, "hermes-api", buildVersion)
metrics.RegisterPool(metricsRegistry, database.Pool())
metrics.RegisterSchema(metricsRegistry, database, expectedVersion)
metrics.RegisterTasks(metricsRegistry, database, allQueues, 15*time.Second)

// no worker embutido:
runner := jobs.NewRunner(queue, jobs.RunnerOptions{
	Queues:      allQueues,
	Concurrency: cfg.WorkerConcurrency,
	Observer:    metrics.JobObserver(metricsRegistry),
})
// ...
housekeeping.Run(ctx, logger, metrics.InstrumentRoutines(metricsRegistry,
	housekeeping.Routine{ /* as mesmas rotinas de hoje */ },
)...)

// o middleware de métricas é o PRIMEIRO, para contar também o que os demais rejeitam:
router.Use(metrics.Middleware(metricsRegistry), httpx.RequestIDMiddleware(), httpx.Recovery(logger),
	httpx.Logger(logger), httpx.SecurityHeaders())

// junto de /healthz, /readyz e /version:
router.GET("/metrics", gin.WrapH(metricsRegistry.Handler(cfg.MetricsToken)))
```

`/version`: trocar `"engine_version": "0.0.0"` (linha 256 do `main.go` atual) pela versão real do
motor de regras — ver o relatório da Fase 10 para a constante exata.

### `cmd/worker/main.go`

```go
import (
	"github.com/sylux/hermes/services/api/internal/platform/health"
	"github.com/sylux/hermes/services/api/internal/platform/metrics"
	"github.com/sylux/hermes/services/api/internal/platform/migrate"
)

expectedVersion, err := migrate.Latest(cfg.MigrationsDir)
if err != nil {
	logger.Warn("diretório de migrações não encontrado", slog.String("erro", err.Error()))
}
queues := []string{ingestion.QueueName, reports.QueueName, documents.QueueName, reconciliation.QueueName,
	integrations.QueueName, audits.QueueName, leakage.QueueName}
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

// rotinas: housekeeping.Run(ctx, logger, metrics.InstrumentRoutines(metricsRegistry, <rotinas de hoje>...)...)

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
		health.Routes{"/metrics": metricsRegistry.Handler(cfg.MetricsToken)})
	if err := health.Serve(ctx, cfg.WorkerHTTPPort, mux, logger); err != nil {
		logger.Error("servidor de saúde do worker encerrou com erro", slog.String("erro", err.Error()))
		stop()
	}
}()
// antes de sair do main: <-healthDone
```

A imagem do worker (`infra/docker/worker.Dockerfile`) passou a levar `db/migrations` e
`HERMES_MIGRATIONS_DIR`, para que o `/readyz` do worker compare a migração aplicada com a esperada.

Variáveis novas (acrescentar ao `.env.example`, reservado ao coordenador):

```
HERMES_METRICS_TOKEN=          # 32+ caracteres; vazio desliga /metrics
HERMES_WORKER_HTTP_PORT=8090   # "off" desliga o servidor de saúde do worker
```

## Alertas

Arquivo: `infra/monitoring/alerts.yml`. Os limites são pontos de partida, sem histórico de produção.

| Alerta | Dispara quando | Severidade | O que fazer |
|---|---|---|---|
| `HermesApiFora` | a coleta da API falha por 2 min | crítica | [API fora do ar](incidentes.md#api-fora-do-ar) |
| `HermesWorkerFora` | a coleta do worker falha por 2 min | crítica | [Fila parada](incidentes.md#fila-parada) |
| `HermesReiniciando` | mais de 2 reinícios em 30 min | aviso | [API fora do ar](incidentes.md#api-fora-do-ar) |
| `HermesEsquemaDivergente` | migração aplicada ≠ esperada por 5 min | crítica | [Deploy · migrações](deploy.md#migrações) |
| `HermesColetorDeMetricasFalhando` | um coletor falha por 5 min | aviso | [Banco indisponível ou cheio](incidentes.md#banco-indisponível-ou-cheio) |
| `HermesErrosNoServidor` | mais de 2% de respostas 5xx por 10 min | crítica | [API fora do ar](incidentes.md#api-fora-do-ar) |
| `HermesLatenciaAlta` | p95 acima de 2 s por 10 min | aviso | [Banco indisponível ou cheio](incidentes.md#banco-indisponível-ou-cheio) |
| `HermesLoginRecusadoEmVolume` | mais de 1 login recusado por segundo por 10 min | aviso | [Tentativas de login em volume](incidentes.md#tentativas-de-login-em-volume) |
| `HermesTarefaEmDeadLetter` | alguma tarefa em `dead_letter` por 5 min | aviso | [Tarefas em dead_letter](incidentes.md#tarefas-em-dead_letter) |
| `HermesFilaParada` | tarefa esperando há mais de 10 min | crítica | [Fila parada](incidentes.md#fila-parada) |
| `HermesTravaDeTarefaExpirada` | trava vencida há mais de 10 min | aviso | [Fila parada](incidentes.md#fila-parada) |
| `HermesFalhasDeTarefa` | mais de 5 falhas do mesmo tipo em 15 min | aviso | [Importação presa ou falhando](incidentes.md#importação-presa-ou-falhando) |
| `HermesRotinaPeriodicaFalhando` | rotina falha mais de 3 vezes em 30 min | aviso | [Rotina periódica parada](incidentes.md#rotina-periódica-parada) |
| `HermesRotinaPeriodicaParada` | rotina sem sucesso há mais de 3 intervalos | aviso | [Rotina periódica parada](incidentes.md#rotina-periódica-parada) |
| `HermesPoolDeConexoesNoLimite` | mais de 90% do pool em uso por 5 min | aviso | [Banco indisponível ou cheio](incidentes.md#banco-indisponível-ou-cheio) |
| `HermesEsperaPorConexao` | requisições esperando conexão | aviso | [Banco indisponível ou cheio](incidentes.md#banco-indisponível-ou-cheio) |

Validar depois de editar:

```bash
docker run --rm -i --entrypoint sh prom/prometheus:latest -c \
  'cd /tmp && tar -xf - && promtool check rules alerts.yml' < <(tar -C infra/monitoring -cf - alerts.yml)
```

## Sem Prometheus

Até existir um coletor, o estado das filas é visível pela própria aplicação:
`GET /api/v1/tasks/queues/status` (permissão `tasks.read`) e a tela **Tarefas**. Os logs são JSON em
stdout com `request_id`; as falhas de tarefa têm `"resultado":"dead_letter"` ou `"nova_tentativa"`.
