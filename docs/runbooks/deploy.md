# Runbook · deploy na Railway

> **Estado em 23/12/2026: o ambiente `development` foi publicado pela primeira vez.**
> Este roteiro deixou de ser teórico. O que está escrito abaixo foi executado; as duas armadilhas
> encontradas estão registradas na seção "Primeira execução real". Os ambientes `staging` e
> `production` continuam sem serviços, e deploy de produção segue exigindo aprovação e backup.

## Primeira execução real · 23/12/2026, ambiente `development`

Duas armadilhas que o roteiro não previa, ambas corrigidas no código:

### 1. Volume da Railway × usuário não-root: a API não sobe

Sintoma: o serviço responde **502 `Application failed to respond`** logo após o deploy. O log diz a causa:

```
[ERRO] armazenamento de documentos indisponível
erro="criação do diretório de armazenamento falhou:
      mkdir /app/data/documents/tmp: permission denied"
```

Causa: as duas imagens rodam como usuário não-root (uid 10001), e o volume da Railway é montado
como root. **`chown` em tempo de build não resolve** — o ponto de montagem substitui o que o build
tenha criado. A aplicação se recusa a subir, o que é o comportamento correto: sem armazenamento ela
não opera.

Correção aplicada: entrypoint que roda como root apenas para criar o diretório e ajustar o dono, e
então troca para uid 10001 antes de executar o binário — `su-exec` no Alpine da API
(`services/api/entrypoint.sh`), `setpriv` no Debian do worker
(`infra/docker/worker-entrypoint.sh`). O processo continua rodando como não-root.

### 2. `BUILD_VERSION`: deploy rotulado com um commit que não contém

O rótulo entra na imagem por `ARG` em tempo de build (`-ldflags -X main.buildVersion`). Alterar a
variável do serviço **não** reconstrói: a Railway apenas **redistribui a imagem existente** com o
ambiente novo. Resultado observado: `/version` passou a dizer `build: 9038001b2d0d` enquanto
`schema_expected` ainda era `0008` — ou seja, o código antigo com o rótulo do commit novo.

Ordem correta, sem exceção: **primeiro** `railway variable set BUILD_VERSION=<commit>`,
**depois** `railway deployment up`. Conferir sempre que `/version` traga `build` **e**
`schema_expected` coerentes entre si antes de declarar o deploy concluído.

**Correção de 25/12/2026.** Esta ordem dependia de alguém lembrar dela, e não foi lembrada: em
25/12 os três serviços subiram e `/version` continuou dizendo `build: 1a04d928ef65`, de três dias
antes, porque a variável ficou com o valor que alguém digitou uma vez. O endpoint não estava
atrasado, estava **mentindo com cara de certo**, e o critério de conclusão do deploy que depende
dele era impossível de cumprir.

Passou a existir `infra/railway/deploy.sh`, que carimba e publica num passo só. Ele **recusa**
publicar com a árvore suja, porque `railway up` envia o diretório de trabalho e não o commit: com
alteração não registrada, o carimbo descreveria um código que não é o que vai ao ar. E avisa
quando o commit não está no remoto.

### Verificação de disponibilidade obtida de fora

| Verificação | Resultado |
|---|---|
| `GET /healthz` | **200** |
| `GET /readyz` | `postgres ok`, `redis ok`; `not_ready` só pela versão de migração, até o passo 3 rodar |
| `GET /version` | `engine_version 1.0.0`, `ruleset_version 2026.12.1`, `schema_expected 0029` |
| `GET /` do `hermes-web` | **200** |
| `GET /api/v1/auth/me` pelo proxy do `hermes-web` | **401** — a API responde pelo proxy e exige autenticação |
| `GET /metrics` sem token | **404** — a rota está desligada por não haver `HERMES_METRICS_TOKEN`; nunca 200 |

### Volume

`hermes-api-volume` criado em `/app/data/documents` e anexado ao `hermes-api`. A decisão de
arquitetura descrita abaixo (API e worker precisam do mesmo diretório, e um volume monta em um
serviço só) **continua aberta**: em `development` o worker roda embutido na API
(`HERMES_WORKER_INLINE` é `true` por padrão), e como a imagem da API **não tem Tesseract**, o OCR
responde indisponível com motivo explícito. Importação de PDF com texto nativo funciona; PDF
digitalizado, não.

## Regra que não tem exceção

**Um deploy só está concluído depois de verificado de fora, no ambiente, com as respostas reais
registradas.** "O comando terminou sem erro", "o build ficou verde" e "o painel mostra ativo" não
são verificação. Se a verificação não pôde ser feita, o estado é "não verificado" — e é isso que se
escreve.

## Serviços por ambiente

| Serviço | Imagem | Porta | Saúde | Volume |
|---|---|---|---|---|
| `Postgres` | template Railway (`postgres-ssl:18` em development) | 5432 | da plataforma | dados |
| `Redis` | template Railway | 6379 | da plataforma | — |
| `hermes-api` | `services/api/Dockerfile` | `PORT` (8080) | `GET /readyz` | documentos (`HERMES_STORAGE_ROOT`) — ver nota |
| `hermes-worker` | `infra/docker/worker.Dockerfile` | `HERMES_WORKER_HTTP_PORT` (8090), sem domínio público | `GET /readyz` | **o mesmo** volume de documentos |
| `hermes-web` | `apps/web/Dockerfile` | 8080 | `GET /` | — |

**Nota sobre o volume — resolvida em 23/12/2026.** API e worker precisam ler e gravar o mesmo acervo (o
upload grava pela API; a leitura, o OCR e os relatórios rodam no worker), e um volume da Railway monta em
**um** serviço. A solução adotada foi a opção (b): o acervo vive em **bucket nativo da Railway**,
acessado por HTTP, sem disputa de montagem (ADR-016). `HERMES_STORAGE_DRIVER=bucket` e as cinco
variáveis `BUCKET_*` substituem o volume. Cada ambiente tem o seu bucket, com credencial própria:
`files` em development, `files-staging` em staging e `files-production` em production.

Trocar o driver **não move arquivo**: a migração do acervo é operação explícita, pelo
`hermesctl copy-storage` (ver [`operacao.md` §6](operacao.md#6-migrar-o-acervo-de-documentos-do-volume-para-o-bucket)).

Duas observações do modelo da Railway, medidas e não supostas:

- **Nome de serviço e nome de bucket são únicos no projeto inteiro**, não por ambiente. Um "serviço" é
  entidade do projeto com uma instância por ambiente — por isso não se *cria* `hermes-api` em produção,
  se **implanta** o serviço existente naquele ambiente. E por isso os buckets precisaram de nomes
  distintos por ambiente.
- **Renomear um bucket não altera o nome S3 real.** O nome de exibição e o nome do bucket S3 são
  independentes; `BUCKET_NAME` sai sempre de `railway bucket credentials`, nunca do que foi digitado.

O `/readyz` e o `/metrics` do worker, e o `/metrics` da API, só existem depois da ligação descrita
em [`monitoramento.md`](monitoramento.md#ligação).

## Variáveis

Além das de [`railway.md`](railway.md#variáveis-do-hermes-api), por ambiente:

| Variável | API | Worker | Observação |
|---|---|---|---|
| `HERMES_ENV` | ✔ | ✔ | `development`, `staging` ou `production` |
| `HERMES_DATABASE_URL` | ✔ | ✔ | papel `hermes_app` — **nunca** o superusuário (ignora RLS) |
| `HERMES_MIGRATION_URL` | só para `hermesctl` | — | superusuário; não usado pelo processo da API |
| `HERMES_REDIS_URL` | ✔ | ✔ | |
| `HERMES_JWT_SEED` | ✔ | — | distinto por ambiente |
| `HERMES_ENCRYPTION_KEY` | ✔ | ✔ | **a mesma** nos dois; distinta por ambiente; guardada em cofre (ver [`operacao.md`](operacao.md#33-chave-de-criptografia--lacuna-declarada)) |
| `HERMES_STORAGE_ROOT` | ✔ | ✔ | caminho absoluto do volume (a configuração recusa relativo fora de development) |
| `HERMES_WORKER_INLINE` | `false` | — | fora de development |
| `HERMES_WORKER_CONCURRENCY` | — | ✔ | padrão 4 |
| `HERMES_WORKER_HTTP_PORT` | — | ✔ | 8090; apontar o health check da Railway para `/readyz` nessa porta |
| `HERMES_METRICS_TOKEN` | ✔ | ✔ | 32+ caracteres; vazio desliga `/metrics` |
| `HERMES_CORS_ORIGINS` | ✔ | — | domínio exato do `hermes-web`; curinga é recusado |
| `HERMES_COOKIE_SECURE` | `true` | — | |
| `HERMES_TRUSTED_PROXIES` | ✔ | — | faixa do proxy da Railway |
| `HERMES_MFA_ENFORCED` | `true` | — | |
| `HERMES_BREVO_API_KEY` | ✔ | ✔ | chave da API do Brevo, restrita a e-mails transacionais. Pode ficar só no cofre da instância |
| `HERMES_RETENTION_*` | ✔ | ✔ | iguais nos dois |

## Roteiro

Execute na ordem, em `development` → `staging` → `production`. Não avance de ambiente com um passo
vermelho. Em `production`, os passos 2 e 3 exigem aprovação registrada.

### 0. Antes de começar

- [ ] CI verde no commit que será publicado: Backend Go, Frontend Angular, Imagens Docker e
      Varredura de segredos ("Vulnerabilidades" é informativa enquanto estiver marcada assim no workflow).
- [ ] Anote o commit: `git rev-parse --short=12 HEAD`. Ele vira `BUILD_VERSION` e aparece em `/version`.
- [ ] `railway whoami` e `railway status` mostram o projeto `hermes` e **o ambiente certo**.
- [ ] Leia as migrações novas desde o último deploy do ambiente. Alguma apaga coluna, tabela ou dado?
      Alguma cria índice em tabela grande (bloqueia escrita; ver [`operacao.md`](operacao.md#2-migrações))?

### 1. Estado atual (linha de base para rollback)

```bash
curl -s https://<api>/version      # guarde: build e schema_expected atuais
curl -s https://<api>/readyz
railway ssh --service hermes-api /app/hermesctl migrate status -dir /app/db/migrations
```

Anote o identificador do deployment atual de cada serviço (painel da Railway → Deployments): é para
ele que se volta no rollback.

### 2. Backup verificado

Obrigatório em `production` e em qualquer ambiente com dado real; antes de qualquer migração.

```bash
# numa máquina de operação com cliente PostgreSQL da MESMA versão maior do servidor (18 na Railway):
export HERMES_BACKUP_MODE=direct PGHOST=... PGPORT=... PGUSER=postgres PGPASSWORD=... PGDATABASE=railway
infra/backup/backup.sh --dest <destino cifrado> --no-documents
infra/backup/restore.sh --from <backup> --database hermes_restore_test_<data>
infra/backup/verify.sh  --from <backup> --database hermes_restore_test_<data>     # precisa terminar em "todas as verificações passaram"
```

Remova o banco temporário depois. O backup dos documentos do volume está descrito em
[`backup-restore.md`](backup-restore.md#o-que-muda-na-railway). **O modo `direct` e todo este passo
nunca foram executados contra a Railway.**

### 3. Migrações

```bash
railway ssh --service hermes-api /app/hermesctl migrate status -dir /app/db/migrations
railway ssh --service hermes-api /app/hermesctl migrate up     -dir /app/db/migrations
railway ssh --service hermes-api /app/hermesctl migrate status -dir /app/db/migrations   # tudo "aplicada"
```

O `hermesctl` que roda é o do contêiner **em execução**, com as migrações da imagem em execução. Para
aplicar migrações novas é preciso que a imagem nova já esteja no serviço — daí a ordem:

- **migração compatível com o código antigo** (só acrescenta tabela, coluna anulável, índice): publique
  a API nova (passo 4); o `/readyz` dela fica **vermelho** ("versão aplicada X difere da esperada Y")
  até o `migrate up` — rode-o imediatamente e confira que o `/readyz` fica verde. Com health check
  configurado na Railway, a troca de tráfego só acontece depois do verde: o deployment antigo continua
  atendendo enquanto isso, e o `migrate up` precisa então ser disparado por um contêiner da imagem
  nova (um serviço de migração de execução única com a mesma imagem e o comando
  `/app/hermesctl migrate up -dir /app/db/migrations`). Em vez de um serviço separado, a saída adotada é o **comando de pré-deploy** do próprio serviço,
descrito abaixo.

### Impasse de primeiro boot, e o comando de pré-deploy

Num ambiente novo o banco nasce vazio, e o papel da aplicação **não existe ainda** — ele é criado
pela migração `0001`. A API então não sobe (`failed SASL auth: password authentication failed for
user "hermes_app"`), e como o contêiner não fica de pé, `railway ssh` responde
`Your service's container is not running (status: exited)`. É um ciclo: a migração precisa do
contêiner, e o contêiner precisa da migração.

Detalhe que fecha a armadilha: a `0001` cria o papel com **`NOLOGIN` e sem senha**
(`db/migrations/0001_foundation.up.sql:6`). Migrar sozinho **não** destrava o boot. Quem concede o
acesso é `set-app-password`, que executa `ALTER ROLE hermes_app WITH LOGIN PASSWORD ...`
(`cmd/hermesctl/main.go:428`). Os dois passos são necessários, nessa ordem.

Configure no painel da Railway, por ambiente, em **Settings → Deploy → Pre-deploy Command** do
serviço `hermes-api`:

```
sh -c '/app/hermesctl migrate up -dir /app/db/migrations && /app/hermesctl set-app-password -password "$HERMES_DB_APP_PASSWORD"'
```

**O `sh -c` não é enfeite.** A Railway executa o pré-deploy **sem shell**: sem ele, o `&&` e o
`$HERMES_DB_APP_PASSWORD` não são interpretados, o segundo comando vira argumento ignorado do
primeiro, e o resultado é traiçoeiro — as migrações aplicam, o deploy parece ter dado certo, e a
API continua sem subir com `failed SASL auth` porque a senha nunca foi definida. Verificado em
23/12/2026: a mesma linha sem `sh -c` aplicou as 29 migrações e **não** executou o
`set-app-password`.

O comando roda num contêiner da **imagem nova**, antes de o processo principal subir, e usa
`HERMES_MIGRATION_URL` (superusuário) — que é exatamente o uso para o qual essa URL existe. Os dois
passos são idempotentes: `migrate up` não faz nada quando não há pendência, e `set-app-password`
apenas reafirma a senha, de modo que rotacionar `HERMES_DB_APP_PASSWORD` passa a se propagar
sozinho no deploy seguinte.

### Não confunda com o Custom Start Command

No painel os dois campos ficam lado a lado em **Settings → Deploy**, e o de pré-deploy **só aparece
depois de clicar no link "+ Add pre-deploy step"** — não existe campo visível esperando valor.

Pôr o comando de migração no **Custom Start Command** derruba o serviço: ele **substitui o processo
principal**, então o contêiner roda a migração, imprime `nenhuma migração pendente` e **encerra**. O
sintoma é o deployment com estado **`Completed`** em vez de `Online`, e 502 no domínio. Aconteceu em
`development` em 23/12/2026. O Custom Start Command deve ficar **vazio**, para o `ENTRYPOINT` da
imagem assumir — é ele que prepara o volume e troca para o usuário não-root.

Confira também a fila de mudanças antes de aplicar: o painel acumula alterações pendentes entre
sessões, e uma mudança de "Start Command" com valor novo vazio pode estar enfileirada sem que
ninguém a tenha criado nesta sessão.

Isso resolve o primeiro boot de qualquer ambiente novo e elimina o passo manual de migração nos
deploys seguintes.

### Segredos ao duplicar um ambiente

`railway environment new <nome> --duplicate <origem>` copia **os valores das variáveis**, inclusive
os segredos. O ambiente novo nasce com `HERMES_JWT_SEED`, `HERMES_ENCRYPTION_KEY` e
`HERMES_DB_APP_PASSWORD` **idênticos aos da origem**, o que a tabela de variáveis deste runbook
proíbe. Rotacione os três **antes de qualquer dado entrar** — trocar a chave de criptografia depois
significa perder o que foi cifrado com a anterior (não há rotação de chave implementada; ver
[`operacao.md`](operacao.md#33-chave-de-criptografia--lacuna-declarada)).

Os dois primeiros são base64 de **32 bytes exatos**: `HERMES_ENCRYPTION_KEY` vira a chave AES-256
(`crypto.go:77`) e `HERMES_JWT_SEED` é a semente Ed25519 (`tokens.go:40`). Valor de outro tamanho
falha o boot.
- **migração incompatível com o código antigo**: janela de manutenção — pare o worker, aplique, publique.

No Git Bash do Windows, prefixe `railway ssh` com `MSYS_NO_PATHCONV=1`.

### 4. Publicar

```bash
railway link --project hermes --environment <ambiente>
infra/railway/deploy.sh hermes-api    <ambiente>
infra/railway/deploy.sh hermes-worker <ambiente>
infra/railway/deploy.sh hermes-web    <ambiente>
```

O script carimba `BUILD_VERSION` com o commit de `HEAD` antes de publicar, para que `/version`
identifique o que está no ar, e recusa publicar com a árvore suja. Publique a API e o worker do
**mesmo** commit: os dois compartilham esquema e formato de tarefa. O `hermes-web` não consome
`BUILD_VERSION` (o Dockerfile dele não declara o `ARG`), e o script diz isso em vez de carimbar à
toa.

### 5. Verificação real de disponibilidade

De fora da Railway, depois de o deployment aparecer como ativo. Copie as respostas para o registro
do deploy.

```bash
curl -sS -o /dev/null -w '%{http_code}\n' https://<api>/healthz     # 200
curl -sS https://<api>/readyz                                       # {"status":"ready","checks":{"postgres":"ok","redis":"ok","migrations":"<versão>"}}
curl -sS https://<api>/version                                      # "build" = commit publicado; "schema_expected" = última migração
curl -sSI https://<web>/ | head -n 1                                # 200
curl -sS -o /dev/null -w '%{http_code}\n' https://<web>/api/v1/auth/me    # 401 — a API responde pelo proxy e exige autenticação
railway ssh --service hermes-worker curl -sS http://127.0.0.1:8090/readyz    # worker: postgres, redis, migrations, storage
curl -sS -o /dev/null -w '%{http_code}\n' https://<api>/metrics     # 401 sem token (ou 404 se desligado) — nunca 200
```

Critérios, todos obrigatórios:

- [ ] `/readyz` da API: 200, `status: ready`, `migrations` igual à última migração do repositório.
- [ ] `/readyz` do worker: 200, com `storage: ok` (o volume está montado e gravável).
- [ ] `/version`: `build` é o commit que você publicou — não o anterior.
- [ ] Login real de um usuário pelo `hermes-web`, com MFA, e abertura do painel.
- [ ] Uma operação que atravessa a fila: gerar um relatório pequeno e baixá-lo (prova API → fila →
      worker → storage → API). Em `production`, com um cliente de verificação combinado.
- [ ] Log dos três serviços sem erro nos 5 minutos seguintes; nenhuma tarefa nova em `dead_letter`.
- [ ] Cabeçalhos: `curl -sSI https://<web>/api/v1/auth/me` traz `Strict-Transport-Security`,
      `Content-Security-Policy`, `X-Content-Type-Options`.

**`/readyz` nos três ambientes** é critério de aceite da Fase 10 e hoje é: `development` — último
registro em `railway.md`, de antes das Fases 4–10, não reverificado; `staging` — ambiente sem
serviços; `production` — ambiente sem serviços. **Não atendido.**

### 6. Rollback

Decida em minutos, não em horas: se a verificação do passo 5 falhar e a causa não for óbvia, volte.

1. **Código:** painel da Railway → serviço → Deployments → o deployment anotado no passo 1 →
   *Redeploy* (ou *Rollback*). Faça para API e worker juntos.
2. **Esquema:** se a migração aplicada só acrescentou (o caso normal), **não reverta o banco**: o
   binário antigo acusará `/readyz` vermelho por divergência de versão. Nesse caso o rollback de
   código exige também `migrate down` das migrações novas — só depois de conferir que o `.down.sql`
   não destrói dado gravado desde o deploy. Se destrói, o caminho é corrigir para a frente.
3. **Dado:** restauração de backup é o último recurso e perde o que foi gravado desde o backup:
   [`backup-restore.md`](backup-restore.md#restauração-de-verdade-passo-a-passo).
4. Repita **todo** o passo 5 depois do rollback. Rollback não verificado é outro deploy não verificado.

`migrate down` nunca foi ensaiado nesta base para as migrações `0015`–`0028` em ambiente com dado;
os arquivos `.down.sql` existem e são validados pelo coordenador na integração.

### 7. Registro

Para cada deploy: data, ambiente, commit, quem executou, quem aprovou (produção), backup usado,
migrações aplicadas, saída dos comandos do passo 5, resultado. Sem a saída do passo 5 colada, o
deploy não está concluído.

## Primeira publicação de `staging` e `production`

Ainda não feita. Além do roteiro acima: criar os serviços (mesmos nomes do `development`), o volume,
gerar segredos **novos** por ambiente (nunca copiar os de outro ambiente), criar o papel de aplicação
(`hermesctl set-app-password`), criar o primeiro usuário `owner` (`hermesctl create-user`), configurar
o health check da Railway para `/readyz` nos serviços `hermes-api` e `hermes-worker`, e configurar o
backup automático do Postgres na plataforma. Os bloqueios conhecidos estão no
[checklist de go-live](go-live.md).

## Primeiro deploy de produção · estado em 24/12/2026

O ambiente `production` foi provisionado nesta data, com autorização do produto. O que já está feito e
o que falta:

### Já provisionado

| Item | Estado |
|---|---|
| `Postgres` (serviço `Postgres-hM4y`) | **online**, região `sfo`, imagem `postgres-ssl:18`, volume de dados próprio |
| `Redis` (serviço `Redis-yqJz`) | **online**, região `sfo`, imagem `redis:8.2` |
| Bucket do acervo | `files-production`, região `sjc`, **vazio** |
| Variáveis não secretas do `hermes-api` | `HERMES_ENV=production`, `HERMES_MFA_ENFORCED=true`, `HERMES_COOKIE_SECURE=true`, `HERMES_LOGIN_RATE_LIMIT=10`, `HERMES_LOGIN_LOCK_LIMIT=5`, `HERMES_STORAGE_DRIVER=bucket`, `HERMES_ENCRYPTION_KEY_VERSION=1`, `HERMES_WORKER_INLINE=true`, `RAILWAY_DOCKERFILE_PATH`, `BUCKET_ENDPOINT`, `BUCKET_NAME`, `BUCKET_REGION`, `BUCKET_URL_STYLE` |
| Referências de conexão | `HERMES_MIGRATION_URL` e `HERMES_REDIS_URL`, por variável de referência aos serviços do próprio ambiente |

Nenhum volume foi criado em `production`, de propósito: o acervo vive no bucket.

### Duas condições antes de implantar, e a ordem importa

O produto pediu em 24/12/2026 que **tudo seja migrado para `production` e que `development` e `staging`
sejam excluídos**. A ordem da própria instrução é a correta, e por um motivo concreto: **não existe
backup possível no plano atual** (PITR, backup manual e agendamento são exclusivos de workspace Pro).
Apagar os dois ambientes antes de `production` estar de pé deixaria o projeto **sem nenhum ambiente
funcional e sem rede de proteção**.

Portanto a exclusão é o **último** passo, depois da verificação de disponibilidade obtida de fora.

Duas condições precisam ser satisfeitas antes do primeiro `railway up` em produção:

1. **Os seis segredos** (abaixo). Sem eles a API não sobe: a configuração é validada na partida.
2. **O código commitado.** `railway up` envia o diretório local, incluindo alteração não commitada. Se
   houver trabalho pendente, o build sai com o código novo mas **rotulado com um commit que não o
   contém** — a armadilha nº 2 deste runbook. Confira `git status` limpo e `BUILD_VERSION` igual ao
   commit que vai ao ar.

Sobre o que seria perdido na exclusão, verificado em 24/12/2026 até onde foi possível:

| Evidência | Resultado |
|---|---|
| Buckets de todos os ambientes | **0 objetos, 0 B** nos três |
| Volume de documentos de `development` e `staging` | 0,1 GB cada — compatível com estrutura de diretório vazia |
| Volume do PostgreSQL de `development` e `staging` | 0,2 GB cada — compatível com esquema sem dado de negócio |
| Usuário cadastrado em `development` ou `staging` | **nenhum**, pelo registro do `PROGRESS` |
| Inspeção direta do conteúdo dos volumes | **não foi possível**: `railway volume files list` falhou duas vezes com `Failed to initialize SFTP session: Timeout`, mesmo com o serviço `Online` |

Como documento só entra por upload autenticado e nunca houve usuário nesses ambientes, não há caminho
pelo qual um original de cliente tenha chegado lá. Mas a inspeção direta não foi obtida, e isso fica
dito em vez de arredondado.

### Limite da CLI: instância de serviço em ambiente novo

Medido em 24/12/2026, tentando levar `hermes-api` e `hermes-web` para `production`:

- `railway add --service hermes-api` responde **"A service named 'hermes-api' already exists in this
  project"** — nome de serviço é único no projeto inteiro.
- `railway up --service hermes-web --environment production` responde **`Failed to upload code with
  status code 404 Not Found`**, porque não existe instância do serviço naquele ambiente.
- Definir variáveis para o par serviço+ambiente **funciona** mesmo sem a instância existir, o que torna o
  404 ainda menos óbvio: a configuração parece pronta e o deploy falha.

Ou seja: **a CLI não cria instância de um serviço existente em outro ambiente.** Os caminhos são:

| Caminho | Observação |
|---|---|
| **Painel da Railway** (recomendado) | Adicionar `hermes-api` e `hermes-web` ao ambiente `production`. Mantém os nomes consistentes entre ambientes, que é do que dependem o DNS interno (`hermes-api.railway.internal`) e as variáveis de referência |
| `railway environment new production --duplicate staging` | Exige apagar o `production` atual primeiro, e **herda os segredos do staging** — a armadilha que já mordeu este projeto uma vez. Se for por aqui, rotacione os três segredos antes de qualquer dado entrar |
| Criar com outro nome (`hermes-api-prod`) | Contorna a unicidade, mas quebra a convenção: o `API_UPSTREAM` passaria a apontar para `hermes-api-prod.railway.internal`, e os nomes deixariam de bater entre ambientes |

### Falta: os seis segredos, que só uma pessoa define

Segredo de produção não é definido por automação. Estes seis precisam ser criados **por um humano**, no
painel da Railway (serviço `hermes-api`, ambiente `production`) ou por `railway variables --set`
executado por quem tem a responsabilidade:

| Variável | Como gerar |
|---|---|
| `HERMES_JWT_SEED` | `openssl rand -base64 32` |
| `HERMES_ENCRYPTION_KEY` | `openssl rand -base64 32` — **guarde em cofre, fora do banco e fora do backup do banco, com cópia de recuperação** |
| `HERMES_DB_APP_PASSWORD` | `openssl rand -base64 30` (sem `/`, `+` e `=`, para não complicar a URL) |
| `HERMES_DATABASE_URL` | `postgres://hermes_app:<a senha acima>@postgres-hm4y.railway.internal:5432/railway?sslmode=require` |
| `BUCKET_ACCESS_KEY_ID` | `railway bucket credentials -b files-production --json`, campo `accessKeyId` |
| `BUCKET_SECRET_ACCESS_KEY` | o campo `secretAccessKey` da mesma saída |

Três regras que já custaram caro neste projeto:

1. **Nenhum destes valores pode ser copiado de outro ambiente.** O `staging` nasceu duplicando o
   `development` e herdou os três segredos; foi preciso rotacionar antes de qualquer dado entrar.
2. **Perder a `HERMES_ENCRYPTION_KEY` é perda definitiva** do segredo de MFA, das credenciais de
   integração e dos números de conta. Banco restaurado sem a chave com que foi escrito não devolve esses
   quatro dados. Existe rotação (`hermesctl rotate-encryption-key`), mas ela exige a chave antiga.
3. **`sslmode=require` é o que está recomendado acima e ainda não foi verificado contra este banco.** Se
   o `/readyz` acusar falha de TLS no primeiro boot, troque para `sslmode=disable` (tráfego interno da
   rede privada da Railway) e registre a troca aqui, com o erro que a motivou. Não presuma: leia o log.

### Depois dos segredos, nesta ordem

1. **Pré-deploy** no `hermes-api`, envolvido em `sh -c` — sem isso o `&&` e o `$` não são interpretados,
   as migrações aplicam, o deploy parece dar certo e a API nunca sobe com `failed SASL auth`:

   ```
   sh -c './hermesctl migrate up -dir db/migrations && ./hermesctl set-app-password -password "$HERMES_DB_APP_PASSWORD"'
   ```

   O `set-app-password` é obrigatório: a migração `0001` cria `hermes_app` com `NOLOGIN` e sem senha, de
   modo que migrar sozinho nunca destrava o primeiro boot.

2. **Deixe o Custom Start Command vazio.** Ele substitui o processo principal: o contêiner roda o comando,
   encerra, o deployment fica `Completed` em vez de `Online` e o domínio responde 502. Quem prepara o
   ambiente é o `ENTRYPOINT` da imagem.

3. **Defina `BUILD_VERSION` ANTES do `railway up`.** O rótulo entra na imagem por `ARG` em tempo de
   build; alterar a variável depois **não reconstrói**, e o deploy fica rotulado com um commit que não
   contém. Confira que `/version` devolve `build` e `schema_expected` coerentes entre si.

4. **Implante os dois serviços.** `hermes-api` e `hermes-web` já existem como serviços do projeto; em
   produção eles são implantados, não criados:

   ```
   railway environment link production
   railway up --service hermes-api
   railway up --service hermes-web
   ```

5. **`HERMES_CORS_ORIGINS`** só pode ser definida depois que o domínio público do `hermes-web` existir.
   Use o domínio exato, nunca curinga — a configuração recusa curinga com credenciais.

6. **Primeiro usuário:** `hermesctl create-user -email ... -name ... -password ... -role owner`, e
   matricule o MFA no primeiro login. `HERMES_MFA_ENFORCED=true` já está definido, então o papel `owner`
   exige segundo fator.

7. **Verificação de disponibilidade obtida de fora**, como a regra sem exceção deste runbook exige:
   `/healthz` 200, `/readyz` `ready` com a migração esperada, `/version` coerente, `GET /` do web 200,
   `/api/v1/auth/me` pelo proxy do web devolvendo 401, e `/metrics` sem token devolvendo 404.

### O que continua aberto para produção, declarado

- **OCR não funciona com a configuração atual.** `HERMES_WORKER_INLINE=true` faz a API processar a fila,
  mas a imagem da API **não tem Tesseract** — quem tem é a imagem do worker. Importação de PDF digitalizado
  vai falhar com erro claro, não em silêncio. Resolver exige subir `hermes-worker` como quinto serviço (o
  bucket já removeu o impedimento do volume compartilhado, que era o motivo original de não haver worker).
- **`HERMES_TRUSTED_PROXIES=0.0.0.0/0`** não foi restringido. Consequência real: o IP registrado na
  trilha de auditoria e usado no limite de tentativas vem de `X-Forwarded-For`, que um cliente pode
  forjar. A Railway não publica faixa fixa do proxy; restringir exige descobrir e fixar essa faixa.
- **Backup não está agendado** em nenhum ambiente, e a restauração nunca foi ensaiada contra a Railway.
- **Nenhuma integração foi exercitada contra provedor real** (Q-05).
- **Não existe teste de ponta a ponta no navegador** (B12).
