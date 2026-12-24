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

### 3.3 Chave de criptografia

Resolvido em 23/12/2026. A lacuna anterior (uma chave só, sem recifragem) está fechada: o `crypto`
aceita um conjunto de chaves indexado por versão, a coluna do número de conta passou a gravar a
versão (migração `0032`) e existe o comando de recifragem.

O que está cifrado com essa chave:

| Dado | Onde | Coluna de versão |
|---|---|---|
| Segredo TOTP de cada usuário | `users.mfa_secret` | `users.mfa_key_version` |
| Credenciais e tokens de integração | `integration_credentials.encrypted_payload` | `key_version` |
| Credenciais da instância (IA, e-mail, métricas) | `instance_credentials.encrypted_value` | `key_version` |
| Número de conta bancária | `financial_accounts.account_number_encrypted` | `account_number_key_version` |

#### Como a chave é escolhida

- `HERMES_ENCRYPTION_KEY` é a chave **vigente**, e é com ela que tudo passa a ser cifrado.
- `HERMES_ENCRYPTION_KEY_VERSION` é o número da versão vigente (padrão `1`).
- `HERMES_ENCRYPTION_KEY_PREVIOUS` é a chave **anterior**, usada apenas para decifrar o que ainda
  não foi recifrado. Ela só é necessária durante a janela de rotação.

Com as duas presentes, a aplicação abre tanto o conteúdo antigo quanto o novo: é isso que permite
rotacionar sem derrubar o serviço.

#### Rotação planejada

1. Gere a chave nova e **guarde a anterior**: sem ela nada do que ainda não foi recifrado pode ser
   aberto. Perder a anterior antes do fim da rotação é perda definitiva.
2. Defina nos dois serviços, API e worker: `HERMES_ENCRYPTION_KEY` = chave nova,
   `HERMES_ENCRYPTION_KEY_PREVIOUS` = chave anterior, `HERMES_ENCRYPTION_KEY_VERSION` = versão nova.
   Reinicie. O sistema continua operando normalmente, lendo o acervo antigo pela chave anterior.
3. Ensaie antes de gravar:

   ```
   hermesctl rotate-encryption-key -dry-run
   ```

   Ele conta quantas linhas estão na versão de origem e **confere que toda linha cifrada do banco
   pode ser aberta** com alguma chave configurada. Se alguma não puder, ele para aqui, sem gravar
   nada. Esse é o momento de descobrir problema, não no meio da recifragem.
4. Execute:

   ```
   hermesctl rotate-encryption-key -actor "nome de quem executa"
   ```

   O comando recifra em lotes, cada lote em sua própria transação, e para cada linha **confere que a
   chave nova reabre exatamente o conteúdo original antes de gravar**. Ao fim, reconta: se sobrar
   qualquer linha na versão de origem, a rotação é marcada como falha.
5. Confira a trilha em `encryption_key_rotations` (append-only): versão de origem e destino, autor,
   início, fim e a contagem por tabela.
6. Só então remova `HERMES_ENCRYPTION_KEY_PREVIOUS` dos serviços e reinicie.

A operação é **reexecutável**: interrompida no meio, basta rodar de novo — o que já foi recifrado
está na versão nova e não é tocado. Só existe uma rotação em andamento por vez, garantido por índice
único no banco.

#### Ensaio executado

23/12/2026, em esquema isolado do PostgreSQL 17 local, com as 32 migrações aplicadas do zero
(`internal/platform/keyrotation`, 4 testes, 8,4 s):

| Verificação | Resultado |
|---|---|
| Segredo TOTP, número de conta e credencial recifrados da versão 1 para a 2 | passou |
| A chave nova **sozinha** abre os três, e devolve o conteúdo original | passou |
| Nenhuma linha restante na versão de origem | passou |
| Segunda execução não encontra nada pendente e não corrompe o que já foi recifrado | passou |
| Sem a chave anterior, a rotação é recusada antes de tocar no banco | passou |
| Destino diferente da versão da chave vigente é recusado | passou |
| Chave anterior na mesma versão ou em versão maior é recusada | passou |
| A trilha registra a rotação como `completed`, com a contagem por tabela | passou |

O ensaio do comando real contra o banco de desenvolvimento, em `-dry-run`, encontrou uma credencial
de integração que nenhuma chave configurada abria — massa de teste de outra execução — e **parou sem
gravar**, que é o comportamento exigido.

#### A chave é parte do backup

Um banco restaurado sem a `HERMES_ENCRYPTION_KEY` com que foi escrito tem esses quatro dados
perdidos. Guarde a chave em cofre de segredos, fora do banco e fora do backup do banco, com cópia de
recuperação. Ao restaurar um backup antigo depois de uma rotação, a chave daquele backup precisa
entrar como `HERMES_ENCRYPTION_KEY_PREVIOUS`.

#### Rotação de emergência (chave comprometida)

Com a chave anterior em mãos, use o procedimento planejado acima — é rápido e sem perda. Gire também
as credenciais nos próprios provedores: quem teve a chave antiga e uma cópia do banco já leu esses
dados, e recifrar não desfaz isso.

**Sem a chave anterior** (perdida, não só comprometida) a rotação é uma operação com perda, decidida
por um responsável humano: trocar a chave e reiniciar; depois, para cada usuário,
`hermesctl disable-mfa -email <e-mail>` (o usuário refaz a matrícula no próximo login); para cada
integração, reenviar as credenciais pela tela ou reautorizar o OAuth; os números de conta precisam
ser digitados de novo. **Esse caminho de perda segue não ensaiado.**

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

## 6. Migrar o acervo de documentos do volume para o bucket

O acervo tem dois destinos possíveis (ADR-016) e a troca de `HERMES_STORAGE_DRIVER` **não move
arquivo nenhum**: trocar o driver sem migrar faz o sistema deixar de enxergar o que já estava gravado.
Esta é a ferramenta que move.

Ela é um subcomando do `hermesctl`, e não um script, por um motivo concreto: precisa rodar **onde o
volume está montado**, isto é, dentro do serviço `hermes-api` na Railway — e lá só existe a imagem do
Hermes, que não tem cliente `aws`. O `hermesctl` já está nessa imagem, em `/app/hermesctl`.

### O que a ferramenta garante

| Garantia | Como |
|---|---|
| Nunca remove nada da origem | Não há caminho de remoção no comando. O descarte do volume é decisão humana, depois da conferência |
| Objeto já presente no destino não é reenviado | `Stat` antes de copiar. Rodar de novo é barato e seguro |
| Interrupção não perde trabalho | Como a origem não muda e o destino é conferido objeto a objeto, basta rodar de novo: o que já foi vai como "já presente" |
| Conteúdo chega íntegro | A origem é conferida contra o próprio endereço **antes** de ser lida, e o destino é conferido **depois** de gravado. Hash divergente em qualquer ponta vira falha daquele objeto |
| Um objeto ruim não derruba a migração | A falha é registrada com o motivo e a cópia segue. No fim, o comando sai com erro e diz quantos ficaram |
| Os dois acervos não se misturam | O acervo operacional (ingestão e relatórios) e o da biblioteca de documentos são migrados separadamente, para prefixos distintos no bucket |

### Procedimento

1. **Ensaie primeiro.** Não grava nada; enumera e confere a origem:

   ```
   hermesctl copy-storage -root /app/data/documents -dry-run
   ```

   A saída diz quantos objetos existem em cada acervo e quantos iriam. Se algum objeto da origem não
   corresponder ao próprio endereço, ele aparece aqui como falha — **antes** de qualquer gravação.

2. **Copie.** A origem permanece intacta:

   ```
   hermesctl copy-storage -root /app/data/documents -workers 4 -verify
   ```

   Use `-workers` maior para acervo grande (o teto é 64). Objeto grande sobe em partes (multipart), e
   isso foi verificado contra o bucket real.

3. **Compare antes de confiar.** A comparação enumera os dois lados e lista o que falta:

   ```
   hermesctl copy-storage -root /app/data/documents -compare
   ```

   O resultado tem de ser `0 objeto(s) ausente(s) no destino, 0 com tamanho divergente`, **nos dois
   acervos**.

4. **Só então troque o driver:** `HERMES_STORAGE_DRIVER=bucket` nos serviços, e reinicie.

5. **Confira a aplicação de verdade** — abra um documento pela interface e baixe um relatório — antes
   de pensar em remover qualquer coisa do volume.

6. **O volume só é liberado depois disso**, e por decisão humana registrada. Remover o volume é
   irreversível e a ferramenta não faz isso.

### Voltar atrás

O caminho inverso existe e é simétrico:

```
hermesctl copy-storage -from bucket -to volume -root /app/data/documents -verify
```

Serve tanto para desfazer a migração quanto para trazer uma cópia do acervo para um disco local.

### Opções

| Opção | Para quê |
|---|---|
| `-from` / `-to` | `volume` ou `bucket`. O padrão é `volume` para `bucket` |
| `-root` | Raiz do volume. Sem ela, usa `HERMES_STORAGE_ROOT` |
| `-realm` | `operational`, `documents` ou `all` (padrão) |
| `-workers` | Cópias simultâneas, de 1 a 64 (padrão 4) |
| `-dry-run` | Enumera e confere sem gravar |
| `-verify` | Reconfere também o que já estava no destino, lendo o conteúdo de volta |
| `-compare` | Só compara os dois acervos e lista o que falta |
| `-limit` | Para depois de N objetos por acervo, para medir custo antes de migrar tudo |
| `-max-mb` | Tamanho máximo por objeto; sem ela, usa `HERMES_STORAGE_MAX_UPLOAD_MB` |

As credenciais do bucket vêm do ambiente (`BUCKET_ENDPOINT`, `BUCKET_NAME`, `BUCKET_ACCESS_KEY_ID`,
`BUCKET_SECRET_ACCESS_KEY`, `BUCKET_URL_STYLE`), as mesmas que a aplicação usa. Nenhuma credencial é
aceita por linha de comando, para não ficar no histórico do shell.

### O que foi ensaiado, e o que não

Ensaiado em 24/12/2026 contra o **bucket `files` real** da Railway, nos dois sentidos: volume para
bucket e bucket para volume, com os dois acervos, usando massa semeada **por fora** da aplicação (para
provar que a ferramenta lê um volume que ela não escreveu), incluindo PNG, PDF, MP4, pacote OOXML, CSV,
texto com acentuação e binário opaco. O ida e volta devolveu os 8 objetos byte a byte, com cada nome de
arquivo continuando a ser o SHA-256 do próprio conteúdo. A segunda execução pulou tudo, e a comparação
fechou em zero nos dois acervos. O bucket foi conferido vazio ao final.

**Não ensaiado:** escala. A massa foi de oito objetos e poucos megabytes. Para acervo grande, meça com
`-limit` antes de migrar tudo: a medida de referência é de cerca de 64 ms por objeto desta máquina para
a região `sjc`, e de dentro da Railway, na mesma região, deve ser bem menor — **não medido**. Também não
foi ensaiada a migração com a aplicação **escrevendo ao mesmo tempo**: como a origem não é alterada e o
endereço é o conteúdo, um objeto novo que apareça durante a cópia simplesmente fica para a execução
seguinte, mas isso não foi exercitado sob concorrência real.
