# Runbook · incidentes

Cada seção: como reconhecer, o que verificar, o que fazer, o que **não** fazer. Regra geral: nenhum
registro financeiro, bruto ou de trilha é apagado para "destravar" o sistema — o que está preso é
encerrado com motivo e reprocessado.

Consultas SQL abaixo usam a conexão administrativa (`HERMES_MIGRATION_URL`): o papel `hermes_app`
é sujeito a RLS e não enxerga nada sem escopo. Localmente:
`docker exec -it hermes-postgres psql -U hermes -d hermes`.

Estado: procedimentos escritos a partir do código e dos testes; **nenhum foi ensaiado em ambiente
remoto**. O de restauração foi executado localmente ([`backup-restore.md`](backup-restore.md)).

## API fora do ar

**Sinais:** alerta `HermesApiFora`, `HermesErrosNoServidor` ou `HermesReiniciando`; `/readyz` com 503.

1. `curl -s <api>/readyz` — a resposta diz qual verificação falhou: `postgres`, `redis` ou `migrations`.
   - `postgres: falha` → [Banco indisponível ou cheio](#banco-indisponível-ou-cheio).
   - `redis: falha` → a API não sobe sem Redis (limite de tentativas de login e despertar das filas).
     Verifique o serviço Redis; a fila em si é durável no PostgreSQL e nada se perde.
   - `migrations: versão aplicada X difere da esperada Y` → o binário e o banco estão
     descasados: [Deploy · migrações](deploy.md#migrações).
2. Se `/healthz` não responde: o processo não subiu. Leia o log de partida — as mensagens são
   explícitas: `configuração ausente: ...`, `chave de criptografia inválida`,
   `HERMES_STORAGE_ROOT deve ser caminho absoluto do volume fora de development`,
   `armazenamento de documentos indisponível` (volume não montado).
3. Erros 5xx com `/readyz` verde: procure `"msg":"requisição falhou"` e `"panic capturado"` no log,
   pelo `request_id` devolvido no cabeçalho `X-Request-Id` da resposta com erro.

Não reinicie em laço: se o processo cai na partida, a causa está na configuração ou numa dependência.

## Fila parada

**Sinais:** `HermesFilaParada`, `HermesWorkerFora`, `HermesTravaDeTarefaExpirada`; usuários relatam
importação, conciliação ou relatório "processando" sem fim; tela **Tarefas** com fila crescendo.

1. O worker está no ar? `curl -s <worker>:8090/readyz` (ou o estado do serviço na plataforma). Fora
   de `development` a API **não** processa fila: sem worker, tudo acumula.
2. Estado das filas:
   ```sql
   SELECT queue, status, count(*), min(scheduled_for) AS mais_antiga
     FROM tasks WHERE assigned_to_user_id IS NULL GROUP BY 1, 2 ORDER BY 1, 2;
   ```
   - muitas `queued` com `scheduled_for` no passado e nenhuma `running` → worker parado ou sem
     conseguir reivindicar (veja o log por `reivindicação de tarefa falhou`);
   - `running` com `scheduled_for` no passado → trava vencida: o worker que executava morreu. Um
     worker saudável reassume sozinho (a tarefa volta a ser elegível quando a trava vence); se
     ninguém reassume, não há worker saudável.
3. Subir/reiniciar o worker. Não é preciso mexer nas tarefas: a entrega é "ao menos uma vez" e os
   handlers são idempotentes (testado: `platform/jobs` `TestRecuperaTarefaComTravaExpirada`).
4. Redis fora do ar **não** para a fila: sem notificação, o worker consulta o banco a cada 5 segundos.

Não faça `UPDATE tasks SET status = ...` à mão para "liberar" tarefa em execução: outro worker pode
estar de fato executando.

## Tarefas em dead_letter

**Sinais:** `HermesTarefaEmDeadLetter`; tela **Tarefas** com itens "falha definitiva".

Uma tarefa vai para `dead_letter` quando esgota as tentativas (5 por padrão, com espera exponencial),
quando o erro é permanente (arquivo ilegível, payload inválido) ou quando a trava expirou com as
tentativas esgotadas. A entidade dona (ingestão, relatório, auditoria, execução de conciliação,
sincronização, leitura de documento) é encerrada como falha, com motivo, pela rotina de
reconciliação — em até 1 minuto.

1. Leia o motivo: tela **Tarefas** ou
   ```sql
   SELECT id, queue, task_type, attempts, last_error, finished_at
     FROM tasks WHERE status = 'dead_letter' ORDER BY finished_at DESC LIMIT 50;
   ```
   (`last_error` é higienizado: não traz credencial.)
2. Decida:
   - **causa transitória já resolvida** (provedor voltou, volume remontado, OCR reinstalado):
     reprocesse pela tela **Tarefas** ou `POST /api/v1/tasks/{id}/retry` (permissão `tasks.manage`).
     A tarefa volta a `queued` com as tentativas zeradas;
   - **causa no dado** (arquivo corrompido, formato não suportado): não reprocesse a tarefa; oriente
     o usuário a reenviar o arquivo correto. A ingestão/relatório falho permanece como histórico;
   - **defeito de código**: não reprocesse em laço; abra a correção e reprocesse depois do deploy.
3. `POST /api/v1/tasks/{id}/cancel` encerra uma tarefa que não deve mais rodar.

Reprocessar é seguro: a idempotência impede duplicar transação, achado ou relatório (ver
`docs/testing/matriz-secao-24.md`, linha "Reprocessamento de filas").

## Importação presa ou falhando

**Sinais:** `HermesFalhasDeTarefa` com `type` `ingestion.*`; ingestão parada em `uploaded`, `parsing`
ou `validating`.

1. A ingestão tem tarefa viva?
   ```sql
   SELECT i.id, i.status, i.file_name, i.updated_at, i.failure_reason
     FROM ingestions i WHERE i.status IN ('uploaded', 'parsing', 'validating') ORDER BY i.updated_at;
   ```
   Com o worker no ar, a rotina "reconciliação de ingestões presas" encerra como `failed`, com
   motivo, toda ingestão em estado transitório cuja tarefa morreu. Se a lista não esvazia, o worker
   não está rodando: [Fila parada](#fila-parada).
2. Ingestão `failed` → o usuário usa **Reprocessar** na tela de importação
   (`POST /api/v1/ingestions/{id}/reprocess`): relê o arquivo original guardado e refaz o staging.
   Nada do que já foi promovido é tocado.
3. Falha em massa de PDF → [OCR indisponível](#ocr-indisponível).
4. `awaiting_mapping` e `staged` **não são** estados presos: aguardam ação humana (mapear colunas,
   confirmar a importação).

O arquivo original nunca é perdido por falha de leitura: é gravado no storage (imutável, com
SHA-256) antes de qualquer interpretação.

## Integração em erro

**Sinais:** integração com estado de erro na tela; `HermesFalhasDeTarefa` com `type` `integrations.*`.

1. Tela **Integrações** → a conexão mostra o último erro e o histórico de sincronizações
   (`GET /api/v1/integrations/{id}/syncs`), sem credencial nem token no texto.
2. **Autenticação / token expirado:** *Testar conexão* (`POST .../test-connection`); se falhar,
   reenviar a credencial (`PUT .../credentials/{kind}`) ou refazer a autorização OAuth
   (`POST .../authorize`). O token OAuth é renovado sozinho enquanto o refresh for válido.
3. **Provedor fora / limite de requisições:** nada a fazer além de esperar; a sincronização é
   retomada do ponto em que parou (cursor persistido), sem perda nem duplicação (testado contra
   servidores de teste: `TestInterruptedSyncResumesWithoutLossOrDuplication`). Para parar as
   tentativas: *Suspender* (`POST .../suspend`), depois *Retomar*.
4. **Registro rejeitado:** um registro inválido é rejeitado sozinho, com o bruto preservado; os
   demais entram. Veja `GET .../records` filtrando os rejeitados.
5. **Webhook:** eventos com assinatura inválida ou repetidos são recusados e ficam listados em
   `GET .../webhook-events`.

Limite conhecido: os conectores foram provados só contra servidores de teste locais; **nenhuma
integração foi exercitada contra o provedor real** (faltam credenciais).

## OCR indisponível

**Sinais:** PDFs digitalizados falham com motivo explícito; log do worker na partida:
`motor de OCR indisponível: PDFs digitalizados serão recusados` com o motivo.

1. O OCR (Tesseract + `pdftoppm`) só existe na imagem do **worker**
   (`infra/docker/worker.Dockerfile`: `tesseract-ocr`, `tesseract-ocr-por`, `poppler-utils`). Se a
   fila está sendo processada pelo worker embutido da API (imagem Alpine, sem Tesseract), todo PDF
   digitalizado falha: confirme `HERMES_WORKER_INLINE=false` na API e o serviço do worker no ar.
2. No contêiner do worker: `tesseract --list-langs` deve listar `por`; `pdftoppm -v` deve responder.
3. Enquanto o OCR não volta: PDF com texto (não digitalizado), OFX, CSV e planilhas continuam
   funcionando. PDFs digitalizados ficam `failed` com o motivo — **nunca** são importados com valor
   inventado. Depois de corrigir, *Reprocessar* cada ingestão falha.
4. A indisponibilidade é reavaliada sozinha (a sonda negativa expira); não é preciso reiniciar
   depois de instalar o pacote, mas trocar a imagem é o caminho normal.

## Banco indisponível ou cheio

**Sinais:** `/readyz` com `postgres: falha`; `HermesPoolDeConexoesNoLimite`, `HermesEsperaPorConexao`,
`HermesLatenciaAlta`, `HermesColetorDeMetricasFalhando`; erros `could not extend file` ou
`No space left on device` no log do PostgreSQL.

**Indisponível:** verifique o serviço do banco na plataforma. API e worker reconectam sozinhos (o
pool refaz as conexões); tarefas interrompidas voltam à fila quando a trava vence.

**Pool esgotado** (20 conexões por processo): procure consultas longas e transações abertas:
```sql
SELECT pid, usename, state, now() - xact_start AS transacao, wait_event_type, left(query, 120)
  FROM pg_stat_activity WHERE state <> 'idle' ORDER BY xact_start;
```
Uma transação `idle in transaction` antiga segura conexão e impede o vacuum; encerre-a com
`SELECT pg_terminate_backend(<pid>)` depois de identificar a origem.

**Disco cheio:**
1. Não apague nada do banco para abrir espaço: `raw_records`, `activity_logs` e os documentos são
   prova. Aumente o volume (na Railway, redimensionar o volume do serviço Postgres).
2. O que ocupa espaço:
   ```sql
   SELECT relname, pg_size_pretty(pg_total_relation_size(oid))
     FROM pg_class WHERE relkind = 'r' AND relnamespace = 'public'::regnamespace
    ORDER BY pg_total_relation_size(oid) DESC LIMIT 15;
   ```
3. Espaço recuperável sem perda: inchaço de tuplas mortas (`VACUUM (ANALYZE)`; `VACUUM FULL` reescreve
   a tabela, exige espaço livre e bloqueia — só com janela) e o histórico de tarefas concluídas em
   `tasks` (`status = 'succeeded'` antigas podem ser removidas pela conexão administrativa; não são
   trilha de auditoria — a trilha é `activity_logs`).
4. Disco do **volume de documentos** cheio: uploads passam a falhar com erro de gravação; o
   `/readyz` do worker reprova em `storage`. Aumente o volume. O expurgo de retenção
   (`HERMES_RETENTION_PURGE_ENABLED`) só remove o que a política de retenção permite.

O uso de disco não é medido pela aplicação: configure o alerta na plataforma.

## Rotina periódica parada

**Sinais:** `HermesRotinaPeriodicaFalhando`, `HermesRotinaPeriodicaParada`; log `rotina periódica falhou`
com o nome da rotina.

As rotinas rodam dentro do worker. Parada geral → worker fora: [Fila parada](#fila-parada). Uma
rotina específica falhando → o log traz o erro; as demais continuam. Efeito de cada uma parada:
entidades presas em estado transitório não são encerradas (ingestões, relatórios, auditorias,
conciliações, integrações, documentos), relatórios vencidos não são removidos do storage,
sincronizações agendadas não são enfileiradas, regras tributárias vencidas não são marcadas.

## Tentativas de login em volume

**Sinais:** `HermesLoginRecusadoEmVolume`.

O login tem limite por IP (`HERMES_LOGIN_RATE_LIMIT` tentativas por `HERMES_LOGIN_RATE_WINDOW`,
contado no Redis) e a resposta passa a ser 429. Verifique no log as requisições a
`/api/v1/auth/login` com status 401/429 e o campo `ip`. A API confia no cabeçalho de IP só dos
proxies listados em `HERMES_TRUSTED_PROXIES`: se o IP registrado for sempre o do proxy, o limite
está sendo aplicado ao proxy inteiro — corrija a variável. Contas não são bloqueadas por tentativa
errada. Papéis `owner`, `admin` e `auditor` exigem MFA.

## Restauração

Perda ou corrupção do banco ou do volume de documentos: siga
[`backup-restore.md`](backup-restore.md#restauração-de-verdade-passo-a-passo). Resumo do que nunca
muda: restaura-se **em banco novo**, confere-se com `verify.sh`, e só então a aplicação é apontada
para ele. Nunca por cima do banco existente.

## Depois de qualquer incidente

Registre: o que aconteceu, quando foi percebido e por qual sinal, o que foi feito, o que o sistema
não avisou e deveria ter avisado. Ajuste o alerta ou este runbook no mesmo dia.
