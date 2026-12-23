# Runbook · operação

Procedimentos do dia a dia: subir os processos, migrar, girar segredos. Incidentes estão em
[`incidentes.md`](incidentes.md), deploy em [`deploy.md`](deploy.md), backup em
[`backup-restore.md`](backup-restore.md), métricas e alertas em [`monitoramento.md`](monitoramento.md).

Estado deste documento: os comandos locais foram executados em 22 de dezembro de 2026. O que depende
de ambiente remoto (Railway) está marcado como **não executado**.

## 1. Processos

| Processo | Binário | Porta | Papel |
|---|---|---|---|
| API | `cmd/api` | `PORT` (8080) | HTTP, autenticação, regras; em `development` embute o worker |
| Worker | `cmd/worker` | `HERMES_WORKER_HTTP_PORT` (8090; `off` desliga) — só saúde e métricas | filas `ingestion`, `reports`, `documents`, `reconciliation`, `integrations`, `audits`, `leakage` + rotinas periódicas |
| `hermesctl` | `cmd/hermesctl` | — | migrações, usuário inicial, senha do papel de aplicação |

Fora de `development`, `HERMES_WORKER_INLINE` é `false` e **o worker precisa estar no ar**: sem ele
nenhuma importação, conciliação, auditoria, sincronização ou relatório anda (as requisições são
aceitas e ficam na fila). API e worker compartilham o mesmo banco, o mesmo Redis, a mesma
`HERMES_ENCRYPTION_KEY` e o mesmo volume de documentos (`HERMES_STORAGE_ROOT`).

### Subir localmente

```bash
docker compose -f infra/docker/docker-compose.yml up -d        # PostgreSQL 5433, Redis 6380
cd services/api
go run ./cmd/hermesctl migrate up -dir ../../db/migrations
go run ./cmd/api                                               # worker embutido em development
# para exercitar o worker separado:
HERMES_WORKER_INLINE=false go run ./cmd/api &
go run ./cmd/worker
```

Nunca rode API ou worker contra o banco em que a suíte de testes está rodando: o worker captura as
tarefas criadas pelos testes.

### Verificar que subiu

```bash
curl -s  http://localhost:8080/healthz     # processo vivo
curl -s  http://localhost:8080/readyz      # PostgreSQL, Redis e migração aplicada = esperada
curl -s  http://localhost:8080/version
curl -s  http://localhost:8090/readyz      # worker: PostgreSQL, Redis, migração e volume gravável
```

`/readyz` responde 503 com o nome da verificação que falhou. O detalhe do erro vai para o log, não
para a resposta.

> **Pendência de ligação.** O pacote `internal/platform/health` (servidor `/healthz` + `/readyz` do
> worker) e o `internal/platform/metrics` (`/metrics`) estão implementados e testados, mas só
> passam a responder depois que o coordenador acrescentar as linhas de ligação em `cmd/api/main.go`
> e `cmd/worker/main.go` (listadas em [`monitoramento.md`](monitoramento.md#ligação)). Até lá o worker
> não expõe porta nenhuma e a API não tem `/metrics`.

## 2. Migrações

```bash
go run ./cmd/hermesctl migrate status -dir ../../db/migrations   # pendente | aplicada | ALTERADA APOS APLICADA
go run ./cmd/hermesctl migrate up     -dir ../../db/migrations
```

- Usa `HERMES_MIGRATION_URL` (papel administrativo). A aplicação usa `HERMES_DATABASE_URL` (papel
  `hermes_app`, sujeito a RLS) e **nunca** o papel administrativo.
- Cada migração roda em uma transação e grava `versão, nome, checksum` em `schema_migrations`.
  Arquivo já aplicado não pode ser editado: o `migrate up` recusa com "checksum divergente".
- O checksum é calculado com finais de linha normalizados (LF). Um banco migrado a partir de um
  checkout Windows (CRLF) aceita o binário construído no Linux, e o inverso — antes da Fase 10 isso
  falhava (ver `internal/platform/migrate/eol_fase10_test.go`).
- As migrações não rodam na partida da API. `/readyz` reprova enquanto a versão aplicada difere da
  esperada pelo binário: **migre antes de trocar o binário** quando a migração é compatível com o
  código antigo, ou aceite a janela em que `/readyz` fica vermelho.
- Índices são criados sem `CONCURRENTLY` (a migração é transacional): em tabela grande, a criação
  bloqueia escrita na tabela enquanto dura. Para tabelas de produção com muitos milhões de linhas,
  crie o índice antes, à mão, com `CREATE INDEX CONCURRENTLY IF NOT EXISTS <mesmo nome>`; a migração
  então encontra o índice pronto (`IF NOT EXISTS`) e só registra a versão.
- `migrate down` reverte a migração mais alta. Em ambiente com dado real só com backup verificado
  imediatamente antes e aprovação registrada (Seção 22 da especificação).

## 3. Segredos: o que são e como girar

| Segredo | Usado por | O que acontece ao trocar |
|---|---|---|
| `HERMES_DB_APP_PASSWORD` / senha em `HERMES_DATABASE_URL` | API, worker | conexões novas falham até a variável ser atualizada |
| `HERMES_JWT_SEED` | API | tokens de acesso em circulação deixam de valer |
| `HERMES_ENCRYPTION_KEY` | API, worker | **tudo o que foi cifrado com a chave anterior fica ilegível** (ver 3.3) |
| `HERMES_METRICS_TOKEN` | API, worker, Prometheus | a coleta falha até o coletor receber o token novo |
| `HERMES_RESEND_API_KEY`, `HERMES_ANTHROPIC_API_KEY` | API, worker | envio de e-mail / IA indisponíveis até atualizar |
| Credenciais de integração (por cliente) | cofre no banco | giradas pela tela de integrações, não por variável |

Nenhum segredo vai para o repositório, para log, para resposta de API nem para o build do frontend
(o CI varre o `dist`: `infra/ci/scan-frontend-secrets.sh`).

### 3.1 Senha do papel de aplicação

```bash
go run ./cmd/hermesctl set-app-password -password '<nova senha>'      # usa HERMES_MIGRATION_URL
# atualize HERMES_DATABASE_URL (e HERMES_DB_APP_PASSWORD) no ambiente e reinicie API e worker
```

Entre o `ALTER ROLE` e o reinício, as conexões já abertas continuam válidas; as novas falham. Faça
os dois passos em sequência. A senha passa por argumento de linha de comando (visível na lista de
processos do contêiner durante a execução) — limitação conhecida do `hermesctl`.

### 3.2 Semente JWT

Gere 32 bytes aleatórios em base64, atualize `HERMES_JWT_SEED` e reinicie a API. Os tokens de acesso
emitidos antes (validade de 15 minutos) passam a ser recusados com 401; o frontend renova a sessão
com o cookie de refresh, que não depende da semente. Efeito para o usuário: nenhum, ou um novo login
se o refresh também tiver vencido. Não há suporte a duas sementes simultâneas.

### 3.3 Chave de criptografia — **lacuna declarada**

O que o código faz hoje (`internal/platform/crypto`):

- uma única chave AES-256-GCM, lida de `HERMES_ENCRYPTION_KEY`;
- `crypto.KeyVersion` é a constante `1`; ela é gravada em `users.mfa_key_version` e em
  `integration_credentials.key_version`, mas **nenhum código lê essa versão para escolher a chave**;
- não existe comando de recifragem.

O que está cifrado com essa chave:

| Dado | Onde | Se a chave for trocada sem recifrar |
|---|---|---|
| Segredo TOTP de cada usuário | `users.mfa_secret` | o usuário não consegue mais passar pelo MFA |
| Credenciais e tokens de integração | `integration_credentials.encrypted_payload` | toda integração para de sincronizar |
| Número de conta bancária | `financial_accounts.account_number_encrypted` | o número deixa de poder ser exibido — **não há como recuperá-lo** |

Consequências práticas:

1. **Rotação planejada não é possível hoje sem perda.** Antes de produção com dado real é preciso
   implementar: (a) `crypto` aceitar um conjunto de chaves indexado por versão (cifrar com a mais
   nova, decifrar pela versão gravada), (b) gravar a versão também na coluna do número de conta,
   (c) um comando `hermesctl rotate-encryption-key` que recifra em lote e é reexecutável. Isso é
   trabalho de código, não de operação, e está listado como bloqueio no
   [checklist de go-live](go-live.md).
2. **A chave é parte do backup.** Um banco restaurado sem a `HERMES_ENCRYPTION_KEY` com que foi
   escrito tem esses três dados perdidos. Guarde a chave em cofre de segredos, fora do banco e fora
   do backup do banco, com cópia de recuperação.
3. **Rotação de emergência (chave comprometida), com o código de hoje:** é uma operação com perda,
   decidida por um responsável humano. Trocar a chave e reiniciar API e worker; depois, para cada
   usuário, `hermesctl disable-mfa -email <e-mail>` (o usuário refaz a matrícula no próximo login);
   para cada integração, reenviar as credenciais pela tela (`PUT /integrations/{id}/credentials/{kind}`)
   ou reautorizar o OAuth; os números de conta precisam ser digitados de novo. Como o invasor que
   tem a chave antiga e uma cópia do banco já leu esses dados, gire também as credenciais nos
   próprios provedores. **Procedimento não ensaiado.**

### 3.4 Token de métricas

Mínimo de 32 caracteres (a configuração recusa menos). Troque a variável nos dois serviços e no
arquivo de credencial do coletor; reinicie API e worker. Vazio desliga `/metrics` (a rota responde 404).

## 4. Rotinas periódicas (worker)

| Rotina | Intervalo | O que faz |
|---|---|---|
| expiração de relatórios | 1 h | remove do storage os relatórios vencidos |
| reconciliação de ingestões / relatórios / leituras de documento presas | 1 min | encerra como `failed`, com motivo, o que ficou em estado transitório sem tarefa viva |
| encerramento de auditorias / detecções de vazamento / execuções de conciliação presas | 1 min | idem, para as execuções |
| reconciliação de integrações presas e agendamento de sincronizações | 1 min | devolve integrações presas e enfileira as sincronizações devidas |
| expurgo de retenção de documentos | 24 h | só com `HERMES_RETENTION_PURGE_ENABLED=true` |
| expiração de regras tributárias | 1 h | marca regras vencidas |

Falha de uma execução é registrada em log (`rotina periódica falhou`) e não interrompe as demais.
Com as métricas ligadas, cada rotina aparece em `hermes_housekeeping_runs_total` e
`hermes_housekeeping_last_success_timestamp_seconds`.

## 5. Manutenção do banco

- `VACUUM (ANALYZE)` é manutenção e não altera dados. Rode depois de cargas ou expurgos grandes; o
  autovacuum cobre o regime normal.
- Tabelas que crescem sem limite: `activity_logs`, `raw_records`, `tasks` (histórico de tarefas
  concluídas), `integration_*` (registros brutos e eventos de webhook). Não há expurgo automático de
  `tasks` concluídas nem de `activity_logs` (a trilha é permanente por regra de negócio). Acompanhe
  o tamanho: `SELECT relname, pg_size_pretty(pg_total_relation_size(oid)) FROM pg_class WHERE relkind = 'r' AND relnamespace = 'public'::regnamespace ORDER BY pg_total_relation_size(oid) DESC LIMIT 15;`
- Índices criados na Fase 10 e a evidência de cada um: [`../performance/indices.md`](../performance/indices.md).
