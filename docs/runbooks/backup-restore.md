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
| Acervo de documentos | `backup.sh` copia a árvore de `HERMES_STORAGE_ROOT` (sem `tmp/`) com manifesto SHA-256; `documents-backup.sh` gera o pacote verificável, com manifesto de chave/SHA-256/tamanho e reaproveitamento incremental | os originais são a prova; nem o volume nem o bucket têm backup próprio (ADR-014) |
| Integridade referencial | para cada chave estrangeira do esquema, a contagem de linhas filhas cujo pai não existe, tirada **do mesmo instantâneo** do despejo, em `db/referential.tsv` | linha órfã não atrapalha o `pg_dump`, mas faz o `pg_restore` abortar ao recriar a restrição; conferir na origem é o que permite o erro aparecer com tabela, coluna e restrição nomeadas, antes de tentar restaurar |
| Integridade do próprio backup | `SHA256SUMS` de todos os arquivos | detecta corrupção em trânsito ou em repouso |

O armazenamento de documentos é endereçado por conteúdo: o nome de cada arquivo **é** o SHA-256 do
seu conteúdo. O backup confere isso na origem e recusa-se a prosseguir se algum arquivo não
corresponder ao próprio nome (corrupção silenciosa no volume) — a lista vai para
`documents.CORROMPIDOS.txt`.

A conferência de integridade referencial roda dentro da transação do despejo, no mesmo instantâneo,
e por isso descreve exatamente o que foi despejado. Se encontrar alguma coisa, o backup **é
concluído assim mesmo** (backup de banco incoerente ainda é melhor que nenhum backup) e grava
`REFERENCIAS_ORFAS.txt` no diretório, com uma linha por restrição violada: tabela, coluna(s), tabela
referenciada, nome da restrição e número de linhas órfãs. Quem recusa é a restauração: `restore.sh`
aborta antes do `pg_restore` nomeando as restrições, em vez de deixar o erro aparecer como uma falha
de `ALTER TABLE ... ADD CONSTRAINT` no meio da saída. Em janela apertada, `--no-referential-check`
pula a conferência e `backup.meta` registra que ela não foi feita.

**O que não está no backup e precisa ser guardado à parte:** `HERMES_ENCRYPTION_KEY` (sem ela, um
banco restaurado não decifra segredos de MFA, credenciais de integração nem números de conta),
`HERMES_JWT_SEED`, senhas de papéis. Ficam no cofre de segredos, nunca junto do despejo.

**O backup contém dado de cliente em claro.** Guarde cifrado, com acesso restrito, fora da máquina
de origem. `infra/backup/out/` está no `.gitignore` e o CI reprova despejo versionado.

## Scripts

| Script | Faz |
|---|---|
| `infra/backup/backup.sh [--dest <dir>] [--documents <raiz>] [--no-documents] [--no-referential-check]` | cria `hermes-backup-<UTC>/` e imprime o caminho |
| `infra/backup/restore.sh --from <backup> --database <banco novo> [--documents-to <dir novo>]` | restaura **só em banco novo** e diretório novo/vazio |
| `infra/backup/verify.sh --from <backup> --database <banco> [--documents <dir>]` | confere o banco restaurado contra o manifesto; sai 0 só se tudo confere |
| `infra/backup/restore-test.sh [--dest <dir>] [--documents <raiz>]` | ciclo completo: backup → restauração em `hermes_restore_test_<data>` → verificação → remoção |

Do acervo de documentos (seção [Acervo de documentos](#acervo-de-documentos)):

| Script | Faz |
|---|---|
| `infra/backup/documents-backup.sh [--documents <raiz>] [--dest <dir>] [--base <pacote\|auto\|nenhum>] [--full]` | cria `hermes-documents-<UTC>/` e imprime o caminho |
| `infra/backup/documents-restore.sh --from <pacote> --to <dir novo> [--chain-dir <dir>]` | restaura em diretório novo/vazio conferindo **cada arquivo** contra o manifesto |
| `infra/backup/documents-verify.sh --from <pacote> [--documents <dir>]` | confere o pacote (e, opcionalmente, um acervo restaurado) sem restaurar nada |
| `infra/backup/documents-restore-test.sh [--generate <n>] [--add <n>]` | ensaio completo sobre diretório, inclusive as recusas obrigatórias |
| `infra/backup/documents-bucket-mirror.sh pull\|push\|count\|wipe [--dir <dir>] [--prefix <p>]` | espelha o acervo entre um bucket S3-compatível e um diretório |
| `infra/backup/documents-bucket-restore-test.sh [--generate <n>] [--add <n>] [--prefix <p>]` | ensaio completo contra um bucket S3-compatível; ignorado se não houver `BUCKET_ENDPOINT` |

Os três primeiros **não** usam banco, Docker nem rede: só sistema de arquivos. É de propósito — na
Railway o pacote do volume precisa ser gerado de dentro do serviço que o monta, onde não há Docker.
Os dois do bucket exigem um cliente S3 (`aws`) na máquina onde rodam.

Travas embutidas, todas exercitadas:

- `restore.sh` recusa restaurar no banco de origem e em qualquer banco que já exista;
- `restore.sh` recusa um backup cujo despejo tenha referência órfã, nomeando tabela, coluna e
  restrição, porque o `pg_restore` falharia ao recriar a chave estrangeira;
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

## Acervo de documentos

**O despejo do PostgreSQL não contém documento nenhum.** O original mora fora do banco, em um de
dois destinos: o **volume** montado no serviço ou um **bucket S3-compatível** (o serviço `files` da
Railway, com `BUCKET_ENDPOINT`, `BUCKET_ACCESS_KEY_ID`, `BUCKET_SECRET_ACCESS_KEY` e
`BUCKET_NAME`). Perder o acervo é perder a prova: o banco guarda só o endereço (o SHA-256) e os
metadados. Por isso esta rotina é a única proteção dos originais, e por isso ela confere tudo o que
entrega.

A rotina é a mesma nos dois destinos, porque os dois são endereçados por conteúdo: o pacote é feito
sobre um **diretório**. No volume, esse diretório é o próprio acervo; no bucket, é um espelho
trazido por `documents-bucket-mirror.sh pull`. O que muda é só o espelhamento.

### O pacote verificável

`documents-backup.sh` produz um diretório `hermes-documents-<UTC>/` com:

| Arquivo | Conteúdo |
|---|---|
| `manifest.tsv` | uma linha por arquivo do acervo: **chave** (caminho relativo), **SHA-256** e **tamanho** |
| `objects/<sha256>` | o conteúdo, nomeado pelo próprio hash; só os objetos que este pacote carrega |
| `objects.tsv` | hash e tamanho dos objetos carregados neste pacote |
| `package.meta` | carimbo, raiz de origem, modo, pacote base, contagens, bytes reaproveitados e tempos |
| `SHA256SUMS` | soma dos arquivos de controle (os objetos são conferidos pelo próprio nome) |

O acervo é endereçado por conteúdo: o nome do arquivo **é** o SHA-256 do seu conteúdo. Por isso o
manifesto é verificável sem confiar no pacote — qualquer um recalcula os hashes e compara. O
backup recusa-se a prosseguir se algum arquivo da **origem** não corresponder ao próprio nome
(corrupção silenciosa no volume ou no bucket), gravando a lista em `<dest>/hermes-documents-<UTC>.CORROMPIDOS.txt`.
Os temporários (`tmp/`, `documents/tmp/`) ficam de fora: são gravações em curso, não documentos.

**Incremental.** Com `--base <pacote>` (ou `--base auto`, que pega o pacote mais recente do
destino), um objeto cujo hash já está na cadeia de pacotes anteriores **não é reenviado**: o
manifesto novo continua listando o arquivo, e a restauração busca o conteúdo no pacote base. O
`package.meta` diz quantos objetos e quantos bytes foram reaproveitados. Regras simples, para
continuar auditável:

- a cadeia é declarada em `base_package` e percorrida pelo diretório que contém o pacote (ou por
  `--chain-dir`); se um elo faltar, a restauração **recusa** em vez de devolver acervo incompleto;
- um pacote que não reaproveitou nada é gravado como `mode=full` e sem base: ele se basta;
- o pacote base é conferido (`SHA256SUMS`) antes de ser reaproveitado.

**Restauração.** `documents-restore.sh` só escreve em diretório novo ou vazio. Depois de copiar,
refaz o inventário do que ficou em disco (chave, SHA-256 e tamanho de cada arquivo) e compara com
o manifesto; qualquer divergência **recusa o pacote**, apaga o que foi escrito e sai com código
diferente de zero. É o mesmo princípio do banco: nada é declarado restaurado sem conferência.

**Agendamento.** `documents-backup.sh --base auto` é o comando do cron: cada execução produz um
incremental sobre o anterior. Faça um `--full` periódico (semanal) para limitar o comprimento da
cadeia. **Não há agendador configurado em nenhum ambiente** — nem local, nem Railway (bloqueio B4
em [`go-live.md`](go-live.md)); o script não envia o pacote para lugar nenhum, só o produz.

### Acervo em bucket S3

`documents-bucket-mirror.sh` espelha o acervo entre o bucket e um diretório, e é só isso que ele
faz — a conferência continua sendo do pacote:

| Comando | Faz |
|---|---|
| `documents-bucket-mirror.sh pull --dir <dir> [--prefix <p>]` | traz o bucket (ou um prefixo) para um diretório novo/vazio |
| `documents-bucket-mirror.sh push --dir <dir> [--prefix <p>]` | devolve o diretório ao bucket, sem subir `tmp/` |
| `documents-bucket-mirror.sh count [--prefix <p>]` | quantidade e bytes dos objetos |
| `documents-bucket-mirror.sh wipe --prefix <p>` | apaga os objetos de um prefixo; **exige `--prefix`** e por isso nunca apaga o bucket inteiro |

O ciclo de backup do bucket é: `pull` para um diretório → `documents-backup.sh` sobre ele (que
confere o conteúdo de cada arquivo contra o próprio nome, detectando qualquer corrupção no
caminho) → guardar o pacote fora do bucket. O de restauração é o inverso:
`documents-restore.sh` → `documents-bucket-mirror.sh push`.

Por que não confiar na soma do próprio bucket: o `ETag` do S3 **não é** o SHA-256 do conteúdo (é
MD5 para envio simples e nem isso para multipart). A conferência tem de ser feita sobre o conteúdo,
e é o que a rotina faz.

**Configuração do bucket da Railway**, conferida no ensaio H contra o bucket real:

| Campo | Valor |
|---|---|
| `BUCKET_ENDPOINT` | `https://t3.storageapi.dev` (o nome do bucket **não** entra no endereço) |
| `BUCKET_NAME` | o nome com sufixo que a Railway dá (`files-...`), não `files` |
| `BUCKET_REGION` | `auto` |
| `BUCKET_URL_STYLE` | **`virtual-host`** (padrão): a Railway põe o bucket no host, `https://<bucket>.t3.storageapi.dev/<objeto>`. Com `path` a assinatura não confere, porque o SigV4 cobre o host. O `path` serve só para simuladores e para servidores S3-compatíveis que o exijam. É a mesma variável que a aplicação lê em `internal/platform/storage/bucket.go` |

**Ferramentas que o espelhamento exige no ambiente onde roda:** `aws`, `tar`, `gzip`, `cmp` e `diff`.
A imagem `amazon/aws-cli` traz só o `aws` — `tar`, `gzip` e `diffutils` precisam ser instalados. Isso
foi medido em 24/12/2026, reexecutando o ensaio do bucket real depois de a variável de estilo de URL ser
renomeada para `BUCKET_URL_STYLE` (antes `BUCKET_PATH_STYLE`, com valores 0/1), de modo que script e
aplicação usem **o mesmo nome e os mesmos valores**. Ciclo completo: **34,3 s, as sete conferências
passando**, e o bucket conferido vazio antes e depois.

Vale registrar o comportamento observado quando faltavam `cmp` e `diff`: a restauração **recusou o
pacote e apagou o que tinha escrito**, em vez de declarar sucesso sem conferir. Falha fechada é o
comportamento exigido aqui.

As credenciais saem de `railway bucket credentials -b files --json` e não entram em arquivo
versionado, log nem variável de serviço.

Dependências e limites, declarados: o espelhamento exige um cliente S3 (`aws`) na máquina onde
roda — **hoje nenhuma imagem do Hermes tem esse cliente**; o script não cifra nada; e o
versionamento e as regras de ciclo de vida do bucket (que poderiam, sozinhos, cobrir parte do
risco) não estão configurados nem foram avaliados.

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

## Conferência de integridade referencial (ensaio de 29/12/2026)

Em 29/12 o CI reprovou no ensaio de restauração com a mesma classe de defeito do item 1 acima:
`email_messages_user_id_fkey`, uma linha de `email_messages` apontando para usuário já removido. A
causa foi a de sempre, por outro caminho: `dbtest.PurgeUser` apagava o usuário com
`session_replication_role = replica`, e o e-mail de segurança (`account.password_changed`) nasce sem
`client_id`, então escapava também da limpeza por cliente.

Em vez de acrescentar mais uma tabela à lista de limpeza, o `DELETE FROM users` saiu da transação em
modo `replica` e passou a rodar com as chaves estrangeiras ativas: o banco aplica sozinho o
`ON DELETE SET NULL` e o `ON DELETE CASCADE`, e não há mais lista para atualizar a cada tabela nova
que referencie `users`. A conferência na origem entrou no mesmo passo, para que um defeito desses
apareça nomeado em vez de como uma falha crua de `pg_restore`.

PostgreSQL 17.11 em Docker Desktop sobre Windows 11, scripts no Git Bash:

| Medida | Valor |
|---|---|
| Chaves estrangeiras conferidas no instantâneo | 275, sendo 120 compostas (do tipo `(id, client_id)`) |
| Tabelas / linhas no instantâneo | 72 / 1 696 |
| Despejo + manifesto + conferência | 3,0 s (1,9 s sem a conferência) |
| Ciclo completo (backup, restauração, verificação) | 15,6 s |

O que foi ensaiado:

1. **Banco coerente:** `restore-test.sh` passou em todas as verificações, com
   `referential_violations=0` em `backup.meta`.
2. **Órfã simples:** uma linha de `email_messages` apontando para usuário inexistente. O backup foi
   concluído com `ATENÇÃO` e gravou `REFERENCIAS_ORFAS.txt`; `restore.sh` recusou **antes** de criar
   o banco, imprimindo `email_messages user_id users email_messages_user_id_fkey 1` e saindo com
   código 1.
3. **Órfã composta:** `financial_accounts (company_id, client_id)` apontando para empresa
   inexistente, detectada como `financial_accounts company_id,client_id companies
   financial_accounts_company_fk 1`. É o caso que mais importa aqui: as chaves compostas são o
   isolamento por cliente.
4. **Backup sem o relatório** (feito com `--no-referential-check`, como todos os anteriores a esta
   mudança): restaura e verifica normalmente, sem a trava.

Depois da correção, a suíte completa (`go test ./...`) passou e uma varredura das 275 chaves não
encontrou nenhuma referência órfã no banco local.

## Ensaios do acervo de documentos (ambiente local, 23/12/2026)

Quatro ensaios, todos executados de fato nesta máquina (Windows 11, Docker Desktop, PostgreSQL
17.12 em `hermes-postgres`, Git Bash). O acervo de ensaio é sempre sintético, no formato real
`sha256/ab/cd/<hash>`, com uma subárvore `documents/`, um conteúdo repetido em duas chaves e um
arquivo em `tmp/` que não pode entrar no pacote. **O ensaio nunca escreve no acervo real.**

### Ensaio D — acervo em diretório (volume), massa grande, em Linux

`documents-restore-test.sh --generate 2000 --add 300`, dentro de um contêiner `ubuntu:24.04` desta
máquina (as mesmas ferramentas GNU do runner do CI, `mawk` incluído). É o ambiente que importa para
produção: a Railway roda Linux.

| Medida | Valor |
|---|---|
| Massa gerada | 2 011 arquivos, 50 458 624 B (48,1 MiB), em 13,8 s |
| Pacote completo | 2 011 arquivos no manifesto, 2 010 objetos, 50 415 616 B; pacote com 50 857 953 B |
| Tempo do pacote completo | 1,0 s (inventário 0,2 s + cópia 0,8 s) |
| Pacote incremental (300 arquivos novos) | manifesto com 2 311 arquivos / 58 049 536 B; **carregou 300 objetos / 7 595 008 B** e reaproveitou 2 010 objetos / 50 415 616 B |
| Tempo do incremental | 0,4 s; pacote com 7 960 962 B (contra 58 MB de um completo) |
| Restauração da cadeia (2 pacotes) | 2 311 arquivos / 58 049 536 B em 6,3 s (cópia 6,0 s + conferência 0,3 s) |
| Ciclo completo | 38,8 s |

Depois do pacote incremental o acervo de origem foi **destruído** (`rm -rf`) e a restauração foi
feita a partir da cadeia. Conferências, todas `OK`: pacote verificável sem restaurar; `tmp/` fora
do pacote; conteúdo repetido uma vez só; incremental declarado como incremental e carregando
exatamente os 300 objetos novos; acervo restaurado idêntico ao manifesto; **acervo restaurado
idêntico ao espelho byte a byte (`diff -r`, 2 311 arquivos)**; o pacote completo sozinho devolve a
primeira geração.

### Ensaio E — acervo em diretório (volume), a massa que roda no CI

`documents-restore-test.sh --generate 400 --add 100`, no mesmo contêiner. É o passo exato do CI.

| Medida | Valor |
|---|---|
| Massa | 411 arquivos, 10 216 448 B; depois 511 arquivos, 12 625 920 B |
| Pacote completo | 410 objetos, 10 171 392 B, em 0,4 s |
| Pacote incremental | 100 objetos, 2 413 568 B, em 0,4 s (reaproveitou 410 objetos / 10 171 392 B) |
| Restauração da cadeia | 511 arquivos em 2,3 s (cópia 2,2 s + conferência 0,1 s) |
| Ciclo completo (o que o CI gasta) | 15,4 s |

### Ensaio F — acervo em diretório (volume) no Git Bash do Windows

O mesmo `--generate 400 --add 100`, fora do contêiner. Serve para medir o custo real da máquina de
desenvolvimento, que é muito maior: cada arquivo restaurado é um `cp`, e criar processo no Windows
custa ordens de grandeza mais do que no Linux.

| Medida | Linux (ensaio E) | Git Bash no Windows |
|---|---|---|
| Pacote completo (411 arquivos / 10 247 168 B) | 0,4 s | 18,1 s (inventário 4,3 s + cópia 13,9 s) |
| Pacote incremental (100 objetos novos) | 0,4 s | 28,9 s (inventário 12,4 s + cópia 16,5 s) |
| Restauração de 511 arquivos | 2,3 s | 64,1 s (cópia 59,2 s + conferência 4,9 s) |
| Por arquivo restaurado e conferido | ≈ 4,5 ms | ≈ 125 ms |
| Ciclo completo | 15,4 s | 632,2 s |

Todas as conferências passaram também aqui, inclusive a comparação byte a byte com o espelho e as
recusas obrigatórias.

### Recusas obrigatórias (nos ensaios D, E e F)

Um pacote só vale se ele se recusa a entregar lixo. Cinco conferências de recusa são exercitadas em
todo ensaio, e o ensaio reprova se alguma delas **não** acontecer:

```
OK     restauração recusa objeto adulterado
OK     nada ficou em pé depois da recusa
OK     verificação recusa objeto adulterado
OK     restauração recusa cadeia incompleta
OK     restauração recusa manifesto adulterado
```

O objeto adulterado é um byte trocado dentro de `objects/`; o manifesto adulterado é um SHA-256
trocado em `manifest.tsv`; a cadeia incompleta é o pacote base apagado. Em todos os casos a
restauração sai com código diferente de zero e **apaga o diretório parcial**.

### Ensaio G — acervo em bucket S3 **simulado** (`moto`)

Vale como ensaio do código, não do serviço: o ponto S3 foi um simulador (`moto` 5.2.7) num
contêiner desta máquina, com o cliente `aws` 1.46.3. É o mesmo comando que roda no CI
(`documents-bucket-restore-test.sh --generate 120 --add 30`). Os números do bucket **real** estão
no ensaio H; os dois ficam aqui de propósito, para separar o que é latência de rede do que é custo
da rotina. O ensaio trabalha sob um prefixo próprio e, ao final, apaga o prefixo.

| Medida | Valor |
|---|---|
| Envio da massa ao bucket | 130 objetos, 3 248 128 B, em 1,2 s (o arquivo em `tmp/` **não** subiu) |
| Espelho do bucket para disco (`pull`) | 130 arquivos em 1,3 s |
| Pacote completo | 130 objetos, 3 248 128 B, em 0,2 s |
| Depois de +30 objetos | espelho de 160 arquivos / 4 060 160 B em 1,7 s |
| Pacote incremental | **30 objetos / 812 032 B**, reaproveitando 130 / 3 248 128 B, em 0,2 s |
| Expurgo do prefixo (`wipe`) | bucket vazio, conferido |
| Restauração do pacote | 160 arquivos em 0,4 s |
| Devolução ao bucket (`push`) | 2,5 s |
| Novo espelho para conferência (`pull`) | 2,1 s |
| Ciclo completo | 14,6 s |

Saída real:

```
OK     prefixo do ensaio vazio antes de começar
OK     temporário em tmp/ não subiu para o bucket
OK     pacote completo verificável
OK     pacote incremental carrega só os objetos novos
OK     bucket vazio depois do expurgo do ensaio
OK     acervo de volta no bucket confere com o manifesto do pacote
OK     acervo de volta no bucket idêntico ao espelho byte a byte
RESULTADO: todas as conferências passaram
```

Também foram exercitadas, à mão, as duas travas do espelhamento: `wipe` sem `--prefix` é recusado
(`ERRO: wipe exige --prefix: este comando nunca apaga o bucket inteiro`) e o ensaio sem
`BUCKET_ENDPOINT` sai dizendo `IGNORADO` com código 0.

MinIO seria o simulador mais fiel, mas não pôde ser obtido nesta máquina: `docker pull minio/minio`
e `quay.io/minio/minio` respondem `401`, o binário em `dl.min.io` responde `410` e a imagem
`localstack/localstack:latest` (2026.12.2) passou a exigir licença. Daí o `moto`.

### Ensaio H — bucket **real** da Railway (`files`, ambiente `development`)

Executado em 23/12/2026 contra o bucket de verdade (projeto `hermes`, ambiente `development`,
região `sjc`, endpoint `https://t3.storageapi.dev`, estilo `virtual-host`), a partir desta máquina,
com o cliente `aws` 1.46.3 dentro de um contêiner. Credenciais obtidas por
`railway bucket credentials -b files --json`, usadas apenas em um arquivo de ambiente temporário
fora do repositório, apagado ao final.

Comando: `documents-bucket-restore-test.sh --generate 120 --add 30 --prefix ensaio-backup`.
**Todo o ensaio ficou sob o prefixo `ensaio-backup`**; os prefixos `operational` e `documents`, do
acervo do sistema, não foram escritos nem apagados em momento nenhum (o bucket estava, de fato,
vazio: a listagem antes e depois do ensaio deu 0 objetos no bucket inteiro).

| Medida | Bucket real (ensaio H) | Simulador (ensaio G) |
|---|---|---|
| Envio da massa (130 objetos / 3 106 816 B) | 8,3 s | 1,2 s |
| Espelho do bucket para disco (`pull`, 130 arquivos) | 8,3 s | 1,3 s |
| Pacote completo | 0,1 s | 0,2 s |
| Espelho depois de +30 objetos (160 arquivos / 3 930 112 B) | 7,7 s | 1,7 s |
| Pacote incremental | **30 objetos / 823 296 B** em 0,1 s | 30 objetos / 812 032 B em 0,2 s |
| Expurgo do prefixo (`wipe`) | bucket vazio, conferido | bucket vazio, conferido |
| Restauração do pacote (160 arquivos) | 0,3 s | 0,4 s |
| Devolução ao bucket (`push`) | 9,5 s | 2,5 s |
| Espelho de conferência (`pull`) | 7,7 s | 2,1 s |
| Ciclo completo | **54,1 s** | 14,6 s |

As sete conferências saíram `OK` na primeira tentativa:

```
OK     prefixo do ensaio vazio antes de começar
OK     temporário em tmp/ não subiu para o bucket
OK     pacote completo verificável
OK     pacote incremental carrega só os objetos novos
OK     bucket vazio depois do expurgo do ensaio
OK     acervo de volta no bucket confere com o manifesto do pacote
OK     acervo de volta no bucket idêntico ao espelho byte a byte
```

Duas sondagens de compatibilidade, feitas à parte, sempre sob `ensaio-backup` e apagadas depois:

| Sondagem | Resultado |
|---|---|
| Envio **sem** `AWS_REQUEST_CHECKSUM_CALCULATION=when_required` (padrão `when_supported`) | **funcionou**: com `aws` 1.46.3 / `botocore` 1.43.62 a variável **não** é necessária. Fica registrada como contorno caso um cliente mais novo passe a mandar checksum que o endpoint recuse |
| **Multipart**: um objeto de 24 MiB (limiar padrão do `aws s3` é 8 MiB) | **funcionou**: envio em 6,5 s, volta em 10,1 s, **SHA-256 idêntico**; `ETag` voltou como `"7363489e3cc363eaa3e4f10ee7a49897-3"` — três partes |

O `-3` no `ETag` é também a prova prática do que a seção do bucket afirma: **`ETag` não é o SHA-256
do conteúdo**, nem é MD5 quando há multipart. A conferência precisa ser sobre o conteúdo, e é o que
o pacote faz.

Desempenho real, para dimensionar: ≈ 64 ms por objeto em cada sentido (130 objetos em 8,3 s), com o
paralelismo padrão do `aws s3 sync`, desta máquina para `sjc`. Para 100 mil objetos isso é da ordem
de 1,8 h por sentido; de dentro da Railway, na mesma região, deve ser bem menor — **não medido**.
Objeto grande anda a ≈ 3,9 MB/s de subida e ≈ 2,5 MB/s de descida daqui.

### O que estes ensaios revelaram

1. **O despejo do banco estava quebrado nesta máquina**, e não por culpa do PostgreSQL: os scripts
   `.sh` do diretório de trabalho estavam com CRLF (checkout Windows anterior ao `.gitattributes`,
   que normaliza `*.sh` para LF só em checkouts novos; `git ls-files --eol` mostra `i/lf w/crlf`).
   O `db-core.sh` copiado para dentro do contêiner chegava com CRLF e o `bash` do Alpine reprovava
   já no `set -euo pipefail` (`set: pipefail: invalid option name`), abortando o backup. Corrigido
   em `lib/common.sh`: a cópia para o contêiner passa por `tr -d` de CR. O defeito falhava alto, sem
   produzir backup inválido em silêncio — mas impedia qualquer backup no ambiente local.
2. **O custo do acervo é por arquivo, não por byte.** Restaurar 511 arquivos de 12 MB leva 2,3 s no
   Linux e 64,1 s no Git Bash. Para dimensionar: ≈ 4,5 ms por arquivo no Linux dá ≈ 7,5 min para
   100 mil arquivos; no Windows, ≈ 3,5 h. Produção é Linux; o Windows é só desenvolvimento.
3. **O incremental vale a pena desde o primeiro dia:** no ensaio D, 300 arquivos novos sobre 2 011
   existentes geraram um pacote de 8,0 MB em vez de 58 MB, em 0,4 s.

## Limitações declaradas do backup do acervo

1. **O volume da Railway não tem snapshot próprio e não é acessível de fora do serviço que o
   monta.** O pacote precisa ser gerado **dentro** do serviço (por isso os scripts do acervo não
   dependem de Docker nem de banco) e enviado para fora. **O envio não existe**:
   `documents-backup.sh` produz o pacote no caminho pedido e nada mais. Destino externo, cifragem
   no transporte e agendamento continuam por definir (bloqueio B4).
2. **Não há agendamento em nenhum ambiente.** O RPO do acervo é "desde a última vez que alguém
   rodou o script". O comando de cron pretendido é `documents-backup.sh --base auto`, com um
   `--full` semanal; nada disso está agendado hoje. O agendamento concreto proposto — o quê, com que
   frequência, para onde e com que retenção — está em [`rpo-rto.md`](rpo-rto.md) §9.2, junto dos três
   caminhos possíveis para executá-lo e do que cada um custa.
3. **O pacote é um diretório em claro.** Contém original de cliente. Cifrar e transportar é passo
   separado, como já vale para o despejo do banco.
4. **Expurgo não se propaga para trás.** Um documento apagado da origem some do manifesto do pacote
   seguinte (e a restauração desse pacote não o devolve), mas o conteúdo continua nos pacotes
   antigos da cadeia. Para que um documento expurgado desapareça do backup é preciso **descartar os
   pacotes antigos** — isso é política de retenção, não função do script.
5. **A cadeia incremental precisa estar inteira.** Perdido um elo, o incremental não restaura (ele
   recusa, em vez de devolver acervo incompleto). Daí o pacote completo periódico.
6. **Tamanho prático.** Medimos 2 311 arquivos / 58 MB. Não foi ensaiado acervo de centenas de
   milhares de arquivos nem de dezenas de GB; o que se sabe é o custo por arquivo medido acima e
   que o inventário é linear. O manifesto ocupa ≈ 110 B por arquivo.
7. **O bucket real foi ensaiado (ensaio H), mas vazio e pequeno.** O ciclo completo passou contra o
   bucket `files` do ambiente `development`, inclusive multipart de 24 MiB; o que **não** foi
   ensaiado é escala (o bucket tinha 0 objetos; a massa foi de 160 objetos e 3,9 MB), concorrência
   com a aplicação escrevendo durante o espelhamento e limites de taxa do provedor. `staging` e
   `production` **passaram a ter bucket próprio** (`files-staging` e `files-production`, ambos em
   `sjc`, ambos vazios em 24/12/2026), e nenhum dos dois foi ensaiado. O espelhamento também nunca
   rodou **de dentro** de um serviço da Railway, nem **entre dois buckets** — que é o que o
   agendamento proposto em [`rpo-rto.md`](rpo-rto.md) §9.2 exige.
8. **O espelhamento do bucket exige um cliente S3 (`aws`) que nenhuma imagem do Hermes tem hoje.**
   Pôr o cliente na imagem do worker (ou escolher outro cliente) é decisão em aberto.
9. **O despejo do PostgreSQL não contém documento nenhum.** Restaurar só o banco devolve os
   metadados e os endereços, e nenhum original: sem o pacote do acervo, as referências apontam para
   o vazio. Os dois precisam ser restaurados para o mesmo instante.
10. **Nada disso rodou contra a Railway.** No GitHub Actions os três ensaios (banco, acervo em
    diretório e acervo em bucket) estão no workflow, mas o workflow nunca rodou lá.

## Restauração do acervo, passo a passo

1. Pare a escrita no acervo (API e worker), como na restauração do banco.
2. Traga o pacote **e todos os pacotes base da cadeia** para o mesmo diretório.
3. Confira sem restaurar: `infra/backup/documents-verify.sh --from <pacote>`.
4. Restaure em diretório **novo**:
   `infra/backup/documents-restore.sh --from <pacote> --to <raiz nova>`. O script confere cada
   arquivo contra o manifesto e recusa o pacote em caso de divergência.
5. Aponte `HERMES_STORAGE_ROOT` para a raiz nova e suba API e worker.
6. A raiz antiga só é removida depois, por decisão registrada.

No bucket, o passo 4 vira `documents-restore.sh` para um diretório e
`documents-bucket-mirror.sh push --dir <dir>` para devolver o acervo ao bucket; o passo 5 não
existe, porque o endereço do bucket não muda.

**O banco e o acervo precisam ser restaurados para o mesmo instante.** Restaurar o banco de ontem
com o acervo de hoje deixa originais órfãos (inofensivo); restaurar o banco de hoje com o acervo de
ontem deixa referências apontando para originais que não existem — é esse o caso que machuca, e é
por isso que o pacote do acervo deve ser feito junto do backup do banco.

## RPO e RTO

As **metas** propostas, a justificativa por classe de dado, as fontes e o custo de cada nível de
proteção estão em [`rpo-rto.md`](rpo-rto.md). Esta seção guarda só o que foi **medido**.

**Observados localmente** (não são metas nem valem para a Railway):

- **RTO** (tempo para ter um banco restaurado e conferido, sem contar a decisão humana e a troca da
  aplicação): **≈ 1 min** com o banco em repouso (47,1 s + 2,1 s) e **≈ 2 min** com 550 mil linhas
  sob carga (112,9 s + 3,5 s). Some o tempo de obter o arquivo de backup e de reapontar e reiniciar
  API e worker.
- **RPO**: é o intervalo entre backups. **Não existe backup agendado em nenhum ambiente hoje**;
  localmente o RPO é "desde a última vez que alguém rodou `backup.sh`". Com backup diário o RPO é
  de até 24 h; para menos que isso é preciso recuperação pontual (PITR/arquivamento de WAL) da
  plataforma, que estes scripts não fornecem.

- **RTO do acervo no driver de volume**: medido em Linux, **2,3 s para 511 arquivos** e
  **6,3 s para 2 311 arquivos**, já com a conferência contra o manifesto (≈ 4,5 ms por arquivo).
  Some o tempo de trazer o pacote e a cadeia de pacotes base.
- **RPO do acervo**: é o intervalo entre execuções de `documents-backup.sh`, que **hoje não está
  agendado em nenhum ambiente**. Como o despejo do banco não contém documento, esse RPO é
  independente do RPO do banco, e os dois precisam andar juntos (veja o passo a passo).

As metas de RPO/RTO de produção estão **propostas e justificadas** em [`rpo-rto.md`](rpo-rto.md), e
continuam **por aprovar com a Sylux** (`SECURITY.md` §9). O que a plataforma garante hoje está na
seção seguinte, medido.

## Backup nativo da Railway — o que existe de fato (24/12/2026)

Levantado da documentação pública e conferido com a CLI 5.75.0 **somente em leitura**. **Nenhuma
restauração foi executada em ambiente nenhum da Railway** e nenhuma configuração foi alterada.

### Estado conferido

| Ambiente | Serviço PostgreSQL | PITR | Agenda de cópia de volume | Cópias existentes | Bucket |
|---|---|---|---|---|---|
| `development` | `Postgres` ● Online | desabilitado, sem bucket ligado | nenhuma | nenhuma | `files` (sjc, 0 B, 0 objetos) |
| `staging` | `Postgres` ● Online | desabilitado, sem bucket ligado | nenhuma | nenhuma | `files-staging` (sjc, 0 B, 0 objetos) |
| `production` | `Postgres-hM4y` ● Online, `ghcr.io/railwayapp-templates/postgres-ssl:18`, região `sfo`, volume `postgres-volume-yGlL` 0,0 / 4,9 GB | desabilitado, sem bucket ligado | nenhuma | nenhuma | `files-production` (sjc, 0 B, 0 objetos) |

Dois fatos novos em relação ao registro anterior: **`production` já tem PostgreSQL e Redis no ar**
(`Postgres-hM4y` e `Redis-yqJz`) e **cada ambiente tem bucket próprio**, como ADR-016 previa. Ou seja,
há banco de produção para proteger — ainda sem dado dentro, e sem nenhum backup de nenhum tipo.

### Duas coisas diferentes, que a Railway oferece

**1. Cópia de volume** ([documentação](https://docs.railway.com/volumes/backups)) — é cópia do volume,
**não** despejo lógico, e portanto não substitui o manifesto que estes scripts produzem:

- agendas combináveis: diária (guardada 6 dias), semanal (27 dias), mensal (89 dias);
- banco criado por modelo da Railway em *workspace* Pro ou Enterprise nasce com as três ligadas;
  qualquer outro caso nasce **sem nenhuma** — é o caso aqui, confirmado pela CLI;
- restauração em lugar (o volume antigo é desmontado, não apagado) ou **em serviço novo**, que é o modo
  seguro para ensaiar;
- limites: 10 cópias manuais por volume, cópia manual limitada a 50 % do tamanho do volume, apagar o
  volume apaga as cópias, e **restauração só dentro do mesmo projeto e ambiente**;
- cobrança incremental, *copy-on-write*, à tarifa de volume ($0,15/GB-mês).

**2. Recuperação a ponto no tempo (PITR)**
([documentação](https://docs.railway.com/volumes/point-in-time-recovery)) — existe para PostgreSQL, e é
bem mais do que a linha "a habilitar e a ensaiar" da tabela abaixo supunha:

- arquiva **cada segmento de WAL** num bucket da Railway, via pgBackRest, com backup base completo
  semanal e diferencial diário;
- guarda os **4 últimos completos**, o que dá janela de restauração de **cerca de 4 semanas**;
- o arquivamento **nunca bloqueia escrita**: se o bucket ficar inalcançável, o banco continua e a janela
  de restauração ganha um buraco;
- restaurar provisiona **serviço novo ao lado**, reproduz o WAL até o instante pedido e **nunca toca no
  serviço de origem**; a virada é manual;
- exige imagem oficial `postgres-ssl` com **tag de versão maior** (`:18` serve, `:18.3` não);
- a janela **não é retroativa**: começa no primeiro backup base depois de ligado;
- a credencial do bucket de arquivamento tem leitura **e** escrita, sem variante só-leitura;
- custo: bucket a $0,015/GB-mês mais egresso de serviço a $0,05/GB para o envio do WAL, comprimido com
  zstd.

**3. Bucket** ([documentação](https://docs.railway.com/storage-buckets)) — **não** tem versionamento,
**não** tem *object lock* e **não** tem backup nem instantâneo automático. Tem regra de ciclo de vida
que **apaga** por idade, e a documentação avisa que arquivo apagado não volta. Bucket excluído fica
restaurável por 52 h; objeto apagado, não. É por isso que o pacote de `documents-backup.sh` continua
sendo a **única** proteção dos originais, exatamente como ADR-014 previu.

### O que isto não resolve

- **Não mede o RTO.** Nenhuma restauração por PITR foi cronometrada contra a Railway. Enquanto isso não
  acontecer, o RTO de produção é **desconhecido**.
- **Não cobre os documentos.** Nem a cópia de volume nem o PITR alcançam o bucket do acervo.
- **Não sai do projeto.** Cópia de volume restaura só no mesmo projeto e ambiente, e o bucket de
  arquivamento do PITR vive no mesmo projeto. Não protege contra a perda do projeto ou da conta.
- **Não substitui o ensaio de restauração nem o manifesto.** Cópia de volume não prova que o banco
  restaurado tem as mesmas linhas: é `verify.sh` que prova.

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

**Só uma linha desta seção foi testada:** o bucket de documentos, no ensaio H. O resto é plano,
com as diferenças conhecidas.

| Ponto | Local (testado) | Railway (não testado) |
|---|---|---|
| Onde rodam as ferramentas | dentro do contêiner `hermes-postgres` | máquina de operação ou serviço de execução única com cliente PostgreSQL; modo `direct` |
| Versão do PostgreSQL | 17.12 | o template em uso é `postgres-ssl:18` — o cliente precisa ser **18 ou mais novo**; o CI e o ambiente local usam 17 (divergência a resolver) |
| Usuário do despejo | `hermes` (superusuário local) | o superusuário de `DATABASE_URL`; conferir que `pg_dumpall --roles-only --no-role-passwords` é permitido |
| Conexão | socket local, sem senha | TCP com TLS pelo proxy público do banco ou pela rede privada; `PGSSLMODE=require` |
| Documentos (driver de volume) | diretório local; pacote gerado e restaurado nos ensaios D, E e F | **volume montado no serviço**: não é acessível de fora. A rotina agora existe (`documents-backup.sh`, sem dependência de Docker ou banco, para rodar por `railway ssh` dentro do serviço que monta o volume), mas **o envio do pacote para fora do serviço e o agendamento continuam sem definição e sem ensaio** |
| Documentos (bucket S3) | ensaiado contra simulador `moto` (ensaio G) e **contra o bucket real `files` do ambiente `development`** (ensaio H), a partir desta máquina | o ciclo passa no bucket real, inclusive multipart; falta rodá-lo **de dentro** de um serviço (o espelhamento exige cliente `aws`, que nenhuma imagem tem) e com acervo de tamanho real. `staging` e `production` não têm bucket |
| Destino do backup | diretório local | a definir: precisa estar fora do volume e do serviço de origem, cifrado. ADR-008 diz "toda a infraestrutura na Railway"; um backup no mesmo projeto não protege contra a perda do projeto |
| Agendamento | manual | a definir (cron da Railway ou rotina do worker); hoje não há |
| Backup nativo do Postgres da Railway | — | existe em dois sabores — cópia de volume (agendas diária/semanal/mensal) e **PITR por arquivamento contínuo de WAL, com janela de ≈ 4 semanas**. **Nos três ambientes: PITR desabilitado, nenhuma agenda, nenhuma cópia** (conferido em 24/12/2026). Não substitui o ensaio de restauração nem cobre os documentos. Detalhes na seção [Backup nativo da Railway](#backup-nativo-da-railway--o-que-existe-de-fato-24122026) |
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
- O mesmo workflow (tarefa `Backend Go`) passou a incluir os dois ensaios do acervo, logo depois
  daquele:
  - `Ensaio de backup e restauração do acervo de documentos` →
    `documents-restore-test.sh --generate 400 --add 100`;
  - `Ensaio de backup e restauração do acervo em bucket S3` → sobe um ponto S3 local (`moto` em um
    ambiente virtual Python criado no próprio passo), cria o bucket e roda
    `documents-bucket-restore-test.sh --generate 120 --add 30`.

  Os dois saem com código diferente de zero — e portanto **reprovam o CI** — se a restauração não
  conferir contra o manifesto ou se uma recusa obrigatória deixar de acontecer. Também **ainda não
  rodaram no GitHub Actions**: foram exercitados com os mesmos comandos aqui (ensaios E e G),
  dentro de um contêiner `ubuntu:24.04` com as mesmas ferramentas GNU do runner (`mawk`, que é o
  `awk` do Ubuntu, inclusive) e, no caso do bucket, com o mesmo ambiente virtual Python que o
  passo do CI monta.
