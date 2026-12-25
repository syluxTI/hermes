# Runbook · monitoramento, métricas e alertas

## O que existe

| Peça | Onde | Estado em 24/12/2026 |
|---|---|---|
| Registro de métricas, middleware HTTP, coletores | `services/api/internal/platform/metrics` | implementado e testado (inclusive contra o banco real e com `promtool check metrics`) |
| `/healthz` e `/readyz` do worker, servidor HTTP próprio | `services/api/internal/platform/health` | implementado e testado (servidor real em porta efêmera contra o PostgreSQL local) |
| Gancho de resultado de tarefa | `jobs.RunnerOptions.Observer` | implementado; a suíte de `platform/jobs` continua passando |
| Regras de alerta | `infra/monitoring/alerts.yml` | 16 regras, validadas com `promtool check rules` |
| Exemplo de coleta na Railway | `infra/monitoring/prometheus.example.yml` | validado com `promtool check config` |
| Ligação nos dois `main.go` | `cmd/api/main.go` (linhas 199-203, 269, 313), `cmd/worker/main.go` (linhas 156-191) | **feita**: a API expõe `/metrics` e o worker sobe o servidor de saúde com `/metrics` |
| Pilha local de Prometheus + Alertmanager | `infra/monitoring/docker-compose.monitoring.yml` | **existe e foi exercitada de ponta a ponta** em 24/12/2026 (evidência abaixo) |
| Prometheus / Alertmanager **em produção** | — | **continua inexistente**: a pilha é local, de desenvolvimento; nenhum alerta chega a ninguém na Railway |

A ligação nos dois `main.go` já está feita. O token de `/metrics` deixou de ser só variável de
ambiente: ele é lido do cofre de credenciais da instância (`ops.CredentialMetricsToken`, chave
`metrics.token`), e `HERMES_METRICS_TOKEN` passou a ser a **reserva** usada quando não há credencial
ativa no cofre (`Vault.Secret`, `services/api/internal/ops/credentials.go:136-149`). Cada coleta
resolve o token de novo, então girar a credencial pela tela `/configuracoes/credenciais` vale na
coleta seguinte, sem reiniciar o serviço.

## Proteção de `/metrics`

Decisão: **token de configuração**, `Authorization: Bearer <HERMES_METRICS_TOKEN>`.

- Sem token em lugar nenhum (nem cofre, nem `HERMES_METRICS_TOKEN`) a rota responde **404** —
  desligada por padrão, nunca aberta. Com token configurado e requisição sem `Authorization`, a
  resposta é **401** com `WWW-Authenticate: Bearer`. Conferido em 24/12/2026 contra os dois
  processos em execução: `/metrics` sem cabeçalho = 401, com `Authorization: Bearer <token>` = 200,
  na API (8081) e no worker (8090).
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

## Ligação (já aplicada)

O que segue é o registro do que foi ligado, mantido como referência de leitura do código. No código
de hoje o handler de `/metrics` não recebe mais `cfg.MetricsToken` direto: ele recebe
`metricsRegistry.HandlerFor(...)`, que resolve o token no cofre a cada requisição.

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

Validar depois de editar (as três checagens rodam em contêiner, sem instalar nada):

```bash
cd infra/monitoring

MSYS_NO_PATHCONV=1 docker run --rm --entrypoint promtool \
  -v "$(pwd):/work:ro" -w /work prom/prometheus:v3.7.3 check rules alerts.yml

MSYS_NO_PATHCONV=1 docker run --rm --entrypoint sh -v "$(pwd):/src:ro" prom/prometheus:v3.7.3 -c '
mkdir -p /etc/prometheus/secrets /etc/prometheus/targets
cp /src/prometheus.local.yml /etc/prometheus/prometheus.yml
cp /src/alerts.yml /etc/prometheus/alerts.yml
cp /src/targets/*.json /etc/prometheus/targets/
cp /src/secrets/hermes-metrics-token /etc/prometheus/secrets/
promtool check config /etc/prometheus/prometheus.yml'

MSYS_NO_PATHCONV=1 docker run --rm --entrypoint amtool \
  -v "$(pwd):/work:ro" -w /work prom/alertmanager:v0.28.1 check-config alertmanager.yml
```

O segundo comando copia os arquivos para dentro do contêiner porque `promtool check config` abre o
`credentials_file` e os arquivos de `file_sd_configs`: validar o YAML montado de fora, sem o arquivo
de token no caminho que o YAML declara, reprova por arquivo ausente, não por erro de sintaxe.

Saída obtida em 24/12/2026:

```
Checking alerts.yml
  SUCCESS: 16 rules found

Checking /etc/prometheus/prometheus.yml
  SUCCESS: 1 rule files found
 SUCCESS: /etc/prometheus/prometheus.yml is valid prometheus config file syntax

Checking /etc/prometheus/alerts.yml
  SUCCESS: 16 rules found

Checking 'alertmanager.yml'  SUCCESS
Found:
 - global config
 - route
 - 2 inhibit rules
 - 1 receivers
 - 0 templates
```

## Pilha local de observabilidade

Arquivos em `infra/monitoring/`:

| Arquivo | Para que serve |
|---|---|
| `docker-compose.monitoring.yml` | Prometheus (9090), Alertmanager (9093) e um webhook de teste (9095) |
| `prometheus.local.yml` | configuração da coleta local: regras, Alertmanager e os dois alvos por `file_sd` |
| `alertmanager.yml` | rota, agrupamento, supressões e o receptor `webhook-local` |
| `alerts.yml` | as 16 regras; é o **mesmo arquivo** usado em qualquer ambiente |
| `targets/hermes-api.json`, `targets/hermes-worker.json` | endereço de cada alvo, trocável sem mexer na configuração |
| `secrets/hermes-metrics-token` | token de `/metrics`; **não versionado** (`secrets/.gitignore` ignora tudo menos ele mesmo) |
| `prometheus.example.yml` | referência de coleta dentro da Railway |

A pilha tem **nome de projeto próprio** (`hermes-monitoring`) e fica em arquivo compose separado do
`infra/docker/docker-compose.yml`. Quem sobe o ambiente de desenvolvimento normal (`postgres` e
`redis`) não sobe a pilha junto, e derrubar uma não encosta na outra.

### Subir

```bash
printf '%s' "$HERMES_METRICS_TOKEN" > infra/monitoring/secrets/hermes-metrics-token
cd infra/monitoring && docker compose -f docker-compose.monitoring.yml up -d
```

O arquivo de token precisa ter o **mesmo valor** que a API e o worker resolvem (cofre, ou
`HERMES_METRICS_TOKEN` como reserva). Grave sem quebra de linha ao final: tanto o Prometheus quanto
o `HandlerFor` aplicam `TrimSpace`, mas um `\r` do Windows no meio do arquivo passaria a fazer parte
do token.

Os alvos saem de `targets/*.json` e apontam para `host.docker.internal`, porque a API e o worker
rodam no **host**, fora do compose. Ajuste as portas ali conforme o `PORT` da API e o
`HERMES_WORKER_HTTP_PORT` do worker; na coleta de 24/12/2026 foram `8081` e `8090` (a porta 8080 do
host já estava ocupada por outro projeto).

Para subir a API e o worker como dois processos separados, que é o que a coleta precisa:

```bash
PORT=8081 HERMES_WORKER_INLINE=false HERMES_WORKER_HTTP_PORT=off ./hermes-api
HERMES_WORKER_HTTP_PORT=8090 ./hermes-worker
```

Com `HERMES_WORKER_INLINE=true` (padrão em desenvolvimento) o worker roda dentro da API e o alvo
`hermes-worker` fica permanentemente fora — o alerta `HermesWorkerFora` dispararia sem haver
incidente nenhum. Em desenvolvimento com worker embutido, remova o alvo do worker de
`targets/hermes-worker.json`.

### Conferir

```bash
curl -s 'http://localhost:9090/api/v1/targets?state=active'
curl -s http://localhost:9090/api/v1/rules
curl -s http://localhost:9090/api/v1/alerts
curl -s http://localhost:9093/api/v2/alerts
docker logs hermes-alert-webhook
```

### Derrubar

```bash
cd infra/monitoring && docker compose -f docker-compose.monitoring.yml down -v
```

## Receptor de notificação

`alertmanager.yml` tem um receptor só, `webhook-local`, que faz POST em
`http://webhook:8080/hermes-alertas`. O contêiner `hermes-alert-webhook`
(`mendhak/http-https-echo`) responde 200 e escreve o corpo recebido no log — é por isso que a
entrega é verificável sem serviço externo nenhum. `send_resolved: true`, então a resolução também é
entregue.

Para trocar por e-mail ou Slack, troque o bloco `webhook_configs` do receptor. **Nenhum dos dois foi
exercitado aqui** — abaixo está só o formato, não evidência:

```yaml
receivers:
  - name: email
    email_configs:
      - to: operacao@sylux.com.br
        from: no-reply@sylux.com.br
        smarthost: smtp.exemplo:587
        auth_username: no-reply@sylux.com.br
        auth_password_file: /etc/alertmanager/secrets/smtp-password
  - name: slack
    slack_configs:
      - api_url_file: /etc/alertmanager/secrets/slack-webhook-url
        channel: "#hermes-alertas"
```

O `_file` nas duas é obrigatório pela mesma razão do token de `/metrics`: segredo não entra em YAML
versionado. O Resend, que o sistema já usa para e-mail, **não** fala SMTP por padrão; apontar o
Alertmanager para ele exige habilitar SMTP na conta ou um receptor `webhook` que chame a API do
Resend. Nada disso foi testado.

## Evidência do alerta de ponta a ponta (24/12/2026)

O item que o checklist de go-live cobra. A condição foi **real**, não simulada: com a pilha no ar e
os dois alvos `up`, o processo do worker foi encerrado. A regra `HermesWorkerFora`
(`up{job="hermes-worker"} == 0`, `for: 2m`) é uma das 16 do arquivo, sem limiar afrouxado.

Alvos antes de derrubar o worker (`/api/v1/targets?state=active`):

```
hermes-api     http://host.docker.internal:8081/metrics   health=up   lastError=''
hermes-worker  http://host.docker.internal:8090/metrics   health=up   lastError=''
```

Prometheus depois de dois minutos (`/api/v1/alerts`):

```json
{
  "status": "success",
  "data": {
    "alerts": [
      {
        "labels": {
          "alertname": "HermesWorkerFora",
          "instance": "host.docker.internal:8090",
          "job": "hermes-worker",
          "severity": "critical"
        },
        "annotations": {
          "runbook": "docs/runbooks/incidentes.md#fila-parada",
          "summary": "O worker do Hermes não responde: importações, conciliações e relatórios não andam"
        },
        "state": "firing",
        "activeAt": "2026-12-24T12:48:12.104748819Z",
        "value": "0e+00"
      }
    ]
  }
}
```

O mesmo alerta no Alertmanager (`/api/v2/alerts`), com o receptor que vai recebê-lo:

```json
[
  {
    "annotations": {
      "runbook": "docs/runbooks/incidentes.md#fila-parada",
      "summary": "O worker do Hermes não responde: importações, conciliações e relatórios não andam"
    },
    "endsAt": "2026-12-24T12:54:12.104Z",
    "fingerprint": "a7a805015f28c8d3",
    "receivers": [{ "name": "webhook-local" }],
    "startsAt": "2026-12-24T12:50:12.104Z",
    "status": { "inhibitedBy": [], "mutedBy": [], "silencedBy": [], "state": "active" },
    "updatedAt": "2026-12-24T12:50:20.372Z",
    "generatorURL": "http://c5d6d4c92701:9090/graph?g0.expr=up%7Bjob%3D%22hermes-worker%22%7D+%3D%3D+0&g0.tab=1",
    "labels": {
      "alertname": "HermesWorkerFora",
      "ambiente": "local",
      "instance": "host.docker.internal:8090",
      "job": "hermes-worker",
      "severity": "critical"
    }
  }
]
```

Entrega no receptor (`docker logs hermes-alert-webhook`):

```
::ffff:172.23.0.3 - - [24/Dec/2026:12:50:20 +0000] "POST /hermes-alertas HTTP/1.1" 200 3270 "-" "Alertmanager/0.28.1"
{"receiver":"webhook-local","status":"firing","alerts":[{"status":"firing","labels":{"alertname":"HermesWorkerFora","ambiente":"local","instance":"host.docker.internal:8090","job":"hermes-worker","severity":"critical"},"annotations":{"runbook":"docs/runbooks/incidentes.md#fila-parada","summary":"O worker do Hermes não responde: importações, conciliações e relatórios não andam"},"startsAt":"2026-12-24T12:50:12.104Z","endsAt":"0001-01-01T00:00:00Z","generatorURL":"http://c5d6d4c92701:9090/graph?g0.expr=up%7Bjob%3D%22hermes-worker%22%7D+%3D%3D+0&g0.tab=1","fingerprint":"a7a805015f28c8d3"}],"groupLabels":{"alertname":"HermesWorkerFora","job":"hermes-worker"},"commonLabels":{"alertname":"HermesWorkerFora","ambiente":"local","instance":"host.docker.internal:8090","job":"hermes-worker","severity":"critical"},"version":"4","truncatedAlerts":0}
```

Subindo o worker de volta, o alvo voltou a `up`, o alerta saiu do Alertmanager (0 alertas ativos) e
o receptor recebeu a resolução:

```
{"receiver":"webhook-local","status":"resolved","alerts":[{"status":"resolved","labels":{"alertname":"HermesWorkerFora","ambiente":"local","instance":"host.docker.internal:8090","job":"hermes-worker","severity":"critical"}, ...
```

### Segundo alerta, sem provocar nada

Durante a mesma coleta o `HermesTarefaEmDeadLetter` disparou **sozinho**, porque o banco local já
tinha duas tarefas paradas em `dead_letter` na fila `integrations`. Nenhum processo foi derrubado
para isso: é o caminho normal da regra.

`/api/v1/alerts`:

```json
{
  "labels": { "alertname": "HermesTarefaEmDeadLetter", "queue": "integrations", "severity": "warning" },
  "annotations": {
    "runbook": "docs/runbooks/incidentes.md#tarefas-em-dead_letter",
    "summary": "Fila integrations: 2 tarefa(s) em dead_letter aguardando decisão humana"
  },
  "state": "firing",
  "activeAt": "2026-12-24T12:48:01.98787463Z",
  "value": "2e+00"
}
```

`/api/v2/alerts`:

```
HermesTarefaEmDeadLetter  state=active  receiver=webhook-local  startsAt=2026-12-24T12:53:01.987Z
labels={'alertname': 'HermesTarefaEmDeadLetter', 'ambiente': 'local', 'queue': 'integrations', 'severity': 'warning'}
```

Entrega no receptor:

```
::ffff:172.23.0.3 - - [24/Dec/2026:12:53:20 +0000] "POST /hermes-alertas HTTP/1.1" 200 3038 "-" "Alertmanager/0.28.1"
{"receiver":"webhook-local","status":"firing","alerts":[{"status":"firing","labels":{"alertname":"HermesTarefaEmDeadLetter","ambiente":"local","queue":"integrations","severity":"warning"},"annotations":{"runbook":"docs/runbooks/incidentes.md#tarefas-em-dead_letter","summary":"Fila integrations: 2 tarefa(s) em dead_letter aguardando decisão humana"},"startsAt":"2026-12-24T12:53:01.987Z","endsAt":"0001-01-01T00:00:00Z","fingerprint":"3ab4fe0f77d52ddc"}],"groupLabels":{"alertname":"HermesTarefaEmDeadLetter"},"version":"4","truncatedAlerts":0}
```

Essas duas tarefas em `dead_letter` estavam no banco local desde antes deste trabalho e **ninguém
sabia**, justamente porque não havia alerta nenhum ligado. É o tipo de coisa que o B6 escondia.

Observação de quem repetir o teste: a máquina hibernou no meio da verificação e o relógio pulou
cerca de 8 horas. O Prometheus reiniciou a contagem do `for:` por causa do buraco na série e os dois
alertas voltaram de `firing` para `pending`; depois de dois minutos de coleta contínua o
`HermesWorkerFora` disparou de novo, com o mesmo `fingerprint`. Não é defeito das regras, mas
atrapalha a leitura do `activeAt`.

## Métricas das regras × métricas realmente expostas

Conferência feita contra a página `/metrics` dos dois processos em execução, não contra a
documentação. Os 15 nomes `hermes_*` citados em `alerts.yml` existem:

| Métrica da regra | Exposta por |
|---|---|
| `hermes_db_pool_acquire_wait_total` | API e worker |
| `hermes_db_pool_connections` | API e worker |
| `hermes_db_pool_max_connections` | API e worker |
| `hermes_housekeeping_interval_seconds` | **só o worker** |
| `hermes_housekeeping_last_success_timestamp_seconds` | **só o worker** |
| `hermes_housekeeping_runs_total` | **só o worker** |
| `hermes_http_request_duration_seconds_bucket` | **só a API** |
| `hermes_http_requests_total` | **só a API** |
| `hermes_job_failures_total` | **só o worker** |
| `hermes_metrics_collector_up` | API e worker |
| `hermes_process_start_time_seconds` | API e worker |
| `hermes_schema_up_to_date` | API e worker |
| `hermes_tasks` | API e worker |
| `hermes_tasks_oldest_queued_age_seconds` | API e worker |
| `hermes_tasks_running_expired` | API e worker |

Os valores de rótulo usados nos seletores também batem com o que sai do processo:
`hermes_tasks{status="dead_letter"}`, `hermes_housekeeping_runs_total{result="falha"}`
(o código emite `sucesso` e `falha`), `hermes_db_pool_connections{state="acquired"}` e
`hermes_http_requests_total{route="/api/v1/auth/login"}` — este último confirmado na prática: três
logins recusados produziram
`hermes_http_requests_total{route="/api/v1/auth/login",method="POST",status="401"} 3`.

As 16 regras foram avaliadas com `health=ok` e `lastError` vazio em `/api/v1/rules`.

Duas dependências que **não** são erro de nome mas quebram alerta em silêncio se o ambiente mudar:

1. `HermesApiFora` e `HermesWorkerFora` casam por `job="hermes-api"` e `job="hermes-worker"`. Se um
   dia a coleta for configurada com outro `job_name`, as duas regras ficam mudas sem avisar.
2. `hermes_housekeeping_last_success_timestamp_seconds` **só existe depois do primeiro sucesso** da
   rotina. Enquanto não houver nenhum, `HermesRotinaPeriodicaParada` não tem série para comparar e
   não dispara — exatamente no cenário em que a rotina nunca rodou. Quem cobre esse caso hoje é o
   `/readyz`, não o alerta.

## Apontar para a Railway

`infra/monitoring/prometheus.example.yml` é a referência. Em relação ao arquivo local muda só o
endereço dos alvos:

```yaml
    static_configs:
      - targets: ["hermes-api.railway.internal:8080"]
...
    static_configs:
      - targets: ["hermes-worker.railway.internal:8090"]
```

Pontos que decidem se isso funciona:

- `*.railway.internal` só resolve **de dentro** da rede privada do projeto. A pilha local do
  `docker-compose.monitoring.yml` **não alcança** staging nem produção. Coletar a Railway exige um
  Prometheus rodando como serviço dentro do mesmo projeto, ou um coletor hospedado (Grafana Cloud,
  Prometheus gerenciado) alcançando um endereço público.
- O domínio público do `hermes-web` encaminha só `/api` para a API, então `/metrics` não é alcançável
  de fora. Mantenha assim: abrir `/metrics` ao público para um coletor hospedado troca um bloqueio
  por um problema de segurança.
- O worker **não deve** ganhar domínio público. A porta 8090 serve `/healthz`, `/readyz` e
  `/metrics`.
- Um Prometheus dentro da Railway precisa de volume persistente para `/prometheus`; sem ele a série
  histórica some a cada deploy e `changes(...[30m])` e `increase(...[15m])` passam a mentir logo
  depois de cada reinício.
- O token vai em arquivo montado como segredo, nunca no YAML. Na Railway isso é uma variável do
  serviço de monitoramento escrita em arquivo no start, porque `credentials_file` lê arquivo, não
  variável de ambiente.
- Um alvo por ambiente, nunca os dois no mesmo Prometheus com o mesmo `job_name`: `up{job=...} == 0`
  não distingue staging de produção. Use `external_labels` (a pilha local usa `ambiente: local`) ou
  `job_name` separado por ambiente.

## O que continua aberto para produção

- **Não há coletor em staging nem em produção.** A pilha deste runbook é local. O bloqueio B6 do
  go-live só fecha de verdade quando houver Prometheus (ou equivalente hospedado) rodando ao lado
  dos serviços na Railway, com volume persistente e Alertmanager apontando para um destino que
  alguém lê.
- **Nenhum destino humano configurado.** O receptor exercitado é um webhook de teste. E-mail e Slack
  estão só documentados no formato; não foram exercitados.
- **Limiares sem histórico.** Os 16 limites continuam sendo pontos de partida. Nenhum foi calibrado
  contra carga real.
- **Fora do alcance da aplicação:** disco do volume de documentos e do banco, memória e CPU do
  contêiner e disponibilidade vista de fora. Isso vem da plataforma ou de uma sonda externa em
  `/readyz`, não de `/metrics`.
- **Sem painel.** Não há Grafana nem dashboard; a leitura é pela interface do Prometheus ou por
  consulta à API.

## Sem Prometheus

Onde não houver coletor, o estado das filas é visível pela própria aplicação:
`GET /api/v1/tasks/queues/status` (permissão `tasks.read`) e a tela **Tarefas**. Os logs são JSON em
stdout com `request_id`; as falhas de tarefa têm `"resultado":"dead_letter"` ou `"nova_tentativa"`.
