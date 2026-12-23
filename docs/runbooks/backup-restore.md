# Runbook · backup e restauração

Backup que nunca foi restaurado não é backup. Este documento descreve os scripts de
`infra/backup/`, o resultado **real** dos ensaios feitos em 22 de dezembro de 2026 no ambiente
local, e o que ainda **não** foi testado (tudo o que é Railway).

## O que é copiado

| Parte | Como | Por que |
|---|---|---|
| Banco PostgreSQL | `pg_dump --format=custom` dentro de uma transação `REPEATABLE READ` cujo instantâneo é exportado | despejo consistente mesmo com escrita em curso |
| Manifesto do banco | contagem **e soma de verificação do conteúdo** de cada tabela, `schema_migrations`, RLS por tabela, objetos e privilégios — tirados **do mesmo instantâneo** do despejo | é o que permite provar, depois, que a restauração devolveu exatamente o que foi despejado |
| Papéis | `pg_dumpall --roles-only --no-role-passwords` → `db/globals.sql` | `hermes_app` não faz parte do despejo de um banco; sem ele a restauração em servidor novo falha nos `GRANT` e nas políticas |
| Documentos | cópia da árvore de `HERMES_STORAGE_ROOT` (sem `tmp/`), com manifesto SHA-256 por arquivo | os originais são a prova; o volume não tem backup próprio (ADR-014) |
| Integridade do próprio backup | `SHA256SUMS` de todos os arquivos | detecta corrupção em trânsito ou em repouso |

O armazenamento de documentos é endereçado por conteúdo: o nome de cada arquivo **é** o SHA-256 do
seu conteúdo. O backup confere isso na origem e recusa-se a prosseguir se algum arquivo não
corresponder ao próprio nome (corrupção silenciosa no volume) — a lista vai para
`documents.CORROMPIDOS.txt`.

**O que não está no backup e precisa ser guardado à parte:** `HERMES_ENCRYPTION_KEY` (sem ela, um
banco restaurado não decifra segredos de MFA, credenciais de integração nem números de conta),
`HERMES_JWT_SEED`, senhas de papéis. Ficam no cofre de segredos, nunca junto do despejo.

**O backup contém dado de cliente em claro.** Guarde cifrado, com acesso restrito, fora da máquina
de origem. `infra/backup/out/` está no `.gitignore` e o CI reprova despejo versionado.

## Scripts

| Script | Faz |
|---|---|
| `infra/backup/backup.sh [--dest <dir>] [--documents <raiz>] [--no-documents]` | cria `hermes-backup-<UTC>/` e imprime o caminho |
| `infra/backup/restore.sh --from <backup> --database <banco novo> [--documents-to <dir novo>]` | restaura **só em banco novo** e diretório novo/vazio |
| `infra/backup/verify.sh --from <backup> --database <banco> [--documents <dir>]` | confere o banco restaurado contra o manifesto; sai 0 só se tudo confere |
| `infra/backup/restore-test.sh [--dest <dir>] [--documents <raiz>]` | ciclo completo: backup → restauração em `hermes_restore_test_<data>` → verificação → remoção |

Travas embutidas, todas exercitadas:

- `restore.sh` recusa restaurar no banco de origem e em qualquer banco que já exista;
- a remoção automática só aceita nomes `hermes_restore_test_*`;
- documentos só são restaurados em diretório inexistente ou vazio;
- o despejo é feito por superusuário: com RLS forçada, um papel comum despejaria só as próprias
  linhas (o `pg_dump` aborta nesse caso, em vez de gerar backup parcial).

Dois modos (`HERMES_BACKUP_MODE`):

- `docker` (padrão, **testado**): as ferramentas rodam dentro do contêiner `hermes-postgres`
  (`HERMES_PG_CONTAINER`, `HERMES_PG_USER`, `HERMES_PG_DATABASE`); os arquivos atravessam por fluxo.
- `direct` (**não testado**): as ferramentas estão na máquina (cliente PostgreSQL da mesma versão
  maior do servidor) e a conexão vem de `PGHOST`, `PGPORT`, `PGUSER`, `PGPASSWORD`, `PGDATABASE`. É
  o mesmo núcleo (`lib/db-core.sh`) que o modo `docker` executa dentro do contêiner; o que muda é
  só onde ele roda. Nesta máquina não há cliente PostgreSQL instalado para ensaiá-lo.

## Ensaios executados (ambiente local, 22/12/2026)

PostgreSQL 17.12 em Docker Desktop sobre Windows 11; scripts rodando no Git Bash.

### Ensaio A — banco com volume, sob carga

Feito enquanto outros testes rodavam no mesmo banco (carga de dezenas de milhares de linhas,
`VACUUM`, `EXPLAIN ANALYZE`) — condição pior que a normal, e por isso útil como teto.

| Medida | Valor |
|---|---|
| Tabelas / linhas no instantâneo | 66 / 549 450 |
| Tamanho do banco em disco | 543,9 MB |
| Tamanho do despejo (custom, compressão 6) | 38,4 MB |
| Backup (despejo + manifesto + documentos) | 135,9 s |
| Restauração (banco novo + `ANALYZE`) | 112,9 s |
| Verificação | 3,5 s |
| Ciclo completo | 252,3 s |
| Documentos | 0 arquivos (o diretório local estava vazio) |

Verificações, todas `OK`: SHA256SUMS do backup; contagem e soma de verificação das 66 tabelas;
`schema_migrations` idêntico (26 migrações naquele instante); RLS idêntica; objetos idênticos
(índices, restrições, gatilhos, funções, privilégios); 52 tabelas com RLS habilitada, forçada e com
política no banco restaurado. Banco temporário `hermes_restore_test_20261222_194918` removido.

### Ensaio B — banco em repouso, com documentos, e a aplicação real sobre o banco restaurado

Depois de os demais testes terminarem. O diretório de documentos foi um armazenamento de ensaio no
formato real (`sha256/ab/cd/<hash>`, na raiz e em `documents/`, mais um temporário em `tmp/`).

| Medida | Valor |
|---|---|
| Tabelas / linhas no instantâneo | 66 / 442 |
| Tamanho do banco em disco | 515,7 MB (inchado por tuplas mortas dos testes) |
| Tamanho do despejo | 524 kB |
| Documentos | 4 arquivos, 300 060 bytes (o temporário foi corretamente ignorado) |
| Backup | 10,4 s |
| Restauração | 47,1 s |
| Verificação | 2,1 s |

Verificações, todas `OK`: as mesmas do ensaio A, com `schema_migrations` idêntico em 27 migrações
(`0027` incluída), mais "documentos idênticos ao manifesto (4 arquivos)" e "conteúdo de cada
documento corresponde ao seu nome (SHA-256)".

Em seguida a **API real** (binário construído do `main.go` atual com a ligação de métricas
proposta, worker embutido desligado) foi iniciada apontando para o banco **restaurado**, com o
papel `hermes_app`:

```
healthz: 200
readyz:  {"checks":{"migrations":"0027","postgres":"ok","redis":"ok"},"status":"ready"} [200]
version: {"build":"fase10-verificacao",...,"schema_expected":"0027","service":"hermes-api"}
metrics sem token: 401          metrics token errado: 401          metrics com token: 171 linhas
hermes_schema_info{applied="0027",expected="0027"} 1
hermes_metrics_collector_up{collector="tasks"} 1        (e db_pool, http, process, schema = 1)
auth/me sem credencial: 401
erros no log da API: 0
```

Ou seja: o banco restaurado é aceito pela aplicação (versão de esquema, papel de aplicação,
privilégios e RLS presentes). Banco temporário `hermes_restore_test_20261222_201100` removido.

### Ensaio C — o backup recusa origem corrompida

Um arquivo do armazenamento de ensaio foi adulterado (conteúdo diferente do nome). Resultado:
`ERRO: documentos corrompidos NA ORIGEM (conteúdo não corresponde ao nome)`, com a lista gravada e
nenhum backup declarado válido.

### O que os ensaios revelaram

1. **O banco local não era restaurável** na primeira tentativa: o `pg_restore` parou em
   `mfa_recovery_codes_user_id_fkey` — 70 códigos de recuperação de MFA apontavam para usuários que
   não existiam mais. Causa: a limpeza de massa de teste (`dbtest.PurgeUser`) apaga usuários com as
   chaves estrangeiras desligadas e não apagava os códigos. Corrigido em `dbtest.go`; os 70
   registros órfãos (todos criados por testes naquela hora) foram removidos. É exatamente o tipo de
   defeito que só um ensaio de restauração encontra: o despejo sai sem erro, e só a restauração
   falha. Em produção não há caminho de aplicação que desligue chaves estrangeiras, mas a lição
   vale: **toda operação administrativa com `session_replication_role = replica` deve ser seguida
   de um ensaio de restauração**.
2. A restauração em banco novo leva dezenas de segundos mesmo com poucos dados neste ambiente
   (criação do banco, dos índices e das restrições no Docker Desktop).

## RPO e RTO

**Observados localmente** (não são metas nem valem para a Railway):

- **RTO** (tempo para ter um banco restaurado e conferido, sem contar a decisão humana e a troca da
  aplicação): **≈ 1 min** com o banco em repouso (47,1 s + 2,1 s) e **≈ 2 min** com 550 mil linhas
  sob carga (112,9 s + 3,5 s). Some o tempo de obter o arquivo de backup e de reapontar e reiniciar
  API e worker.
- **RPO**: é o intervalo entre backups. **Não existe backup agendado em nenhum ambiente hoje**;
  localmente o RPO é "desde a última vez que alguém rodou `backup.sh`". Com backup diário o RPO é
  de até 24 h; para menos que isso é preciso recuperação pontual (PITR/arquivamento de WAL) da
  plataforma, que estes scripts não fornecem.

As metas de RPO/RTO de produção continuam **por definir com a Sylux** (`SECURITY.md` §9).

## Restauração de verdade, passo a passo

1. **Pare a escrita.** Pare o worker e a API (ou coloque a API em manutenção). Restaurar com a
   aplicação escrevendo no banco antigo perde o que for escrito depois do backup escolhido.
2. Escolha o backup e confira-o: `sha256sum --check SHA256SUMS` dentro do diretório.
3. Em servidor novo, crie antes os papéis: `psql -f <backup>/db/globals.sql` e defina a senha do
   `hermes_app` (`hermesctl set-app-password`). As senhas não estão no backup.
4. Restaure **em banco novo**:
   `infra/backup/restore.sh --from <backup> --database hermes_<data> --documents-to <volume novo ou vazio>`
5. Verifique: `infra/backup/verify.sh --from <backup> --database hermes_<data> --documents <dir>`.
   Só prossiga com `RESULTADO: todas as verificações passaram`.
6. Aponte `HERMES_DATABASE_URL` e `HERMES_MIGRATION_URL` (e `HERMES_STORAGE_ROOT`, se os documentos
   foram restaurados em outro lugar) para o banco novo, com a **mesma** `HERMES_ENCRYPTION_KEY` do
   momento do backup. Suba a API e o worker.
7. `curl <api>/readyz` — `migrations` deve ser a versão do backup. Se o binário espera uma migração
   mais nova, rode `hermesctl migrate up`.
8. Verifique como num deploy ([`deploy.md`](deploy.md#5-verificação-real-de-disponibilidade)).
9. O banco antigo só é removido depois, por decisão registrada. Nunca se restaura por cima dele.

O que se perde: tudo o que foi gravado depois do instante do backup. As tarefas que estavam na fila
naquele instante voltam junto com o banco e são reexecutadas (os handlers são idempotentes);
sincronizações de integração retomam do cursor gravado.

## O que muda na Railway

**Nada desta seção foi testado.** É o plano, com as diferenças conhecidas.

| Ponto | Local (testado) | Railway (não testado) |
|---|---|---|
| Onde rodam as ferramentas | dentro do contêiner `hermes-postgres` | máquina de operação ou serviço de execução única com cliente PostgreSQL; modo `direct` |
| Versão do PostgreSQL | 17.12 | o template em uso é `postgres-ssl:18` — o cliente precisa ser **18 ou mais novo**; o CI e o ambiente local usam 17 (divergência a resolver) |
| Usuário do despejo | `hermes` (superusuário local) | o superusuário de `DATABASE_URL`; conferir que `pg_dumpall --roles-only --no-role-passwords` é permitido |
| Conexão | socket local, sem senha | TCP com TLS pelo proxy público do banco ou pela rede privada; `PGSSLMODE=require` |
| Documentos | diretório local | **volume montado no serviço**: não é acessível de fora. O backup precisa rodar **dentro** do serviço que monta o volume (um comando por `railway ssh`, ou uma rotina no worker) e enviar a cópia para outro lugar. Essa rotina (ADR-014) **não existe** |
| Destino do backup | diretório local | a definir: precisa estar fora do volume e do serviço de origem, cifrado. ADR-008 diz "toda a infraestrutura na Railway"; um backup no mesmo projeto não protege contra a perda do projeto |
| Agendamento | manual | a definir (cron da Railway ou rotina do worker); hoje não há |
| Backup nativo do Postgres da Railway | — | a habilitar e a ensaiar; não substitui o ensaio de restauração nem cobre os documentos |
| Banco temporário do ensaio | no mesmo servidor, removido ao final | pode faltar espaço no volume do banco para uma segunda cópia; ensaiar em serviço Postgres separado |
| Tempo | segundos a minutos | desconhecido; depende do tamanho real e da rede |

Antes de qualquer dado real em `production`: executar o ensaio completo contra o banco da Railway,
registrar aqui os tempos e as verificações, e só então declarar o critério atendido para produção.

## Periodicidade

- Ensaio de restauração: a cada backup novo de produção até haver histórico; depois, no mínimo
  trimestral (`SECURITY.md` §9) e **sempre** antes de migração destrutiva.
- O workflow de CI passou a incluir o ensaio contra o banco de serviço
  (`infra/backup/restore-test.sh`, modo `docker`), para que scripts e esquema continuem
  restauráveis a cada mudança. Esse passo **ainda não rodou no GitHub Actions** e não substitui o
  ensaio com dados de produção.
