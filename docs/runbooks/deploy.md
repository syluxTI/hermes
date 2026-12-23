# Runbook · deploy na Railway

> **Estado em 22/12/2026: nenhum deploy da Fase 10 foi feito.** Este roteiro foi escrito a partir do
> código, dos Dockerfiles e de [`railway.md`](railway.md), e **não foi executado**: a autenticação da
> CLI estava bloqueada na sessão que o escreveu e deploy de produção exige aprovação humana e
> backup. Os ambientes `staging` e `production` não têm serviços. Quem executar pela primeira vez
> deve corrigir este documento onde a realidade divergir.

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

**Nota sobre o volume (pendência de arquitetura, não resolvida):** API e worker precisam ler e
gravar o mesmo `HERMES_STORAGE_ROOT` (o upload grava pela API; a leitura, o OCR e os relatórios
rodam no worker). Um volume da Railway monta em **um** serviço. Enquanto os documentos viverem em
volume local, as opções são: (a) rodar o worker embutido na API (`HERMES_WORKER_INLINE=true`) com a
imagem do worker — que tem Tesseract — servindo também HTTP, ou (b) trocar a implementação do
storage por um bucket. **Nenhuma das duas foi implementada nem testada**; é decisão do coordenador
antes do primeiro deploy do worker (ADR-008 / ADR-014 em `ARCHITECTURE.md`).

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
| `HERMES_RESEND_API_KEY` | ✔ | ✔ | obrigatória em `production` |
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
  `/app/hermesctl migrate up -dir /app/db/migrations`). **Esse serviço de migração não existe hoje.**
- **migração incompatível com o código antigo**: janela de manutenção — pare o worker, aplique, publique.

No Git Bash do Windows, prefixe `railway ssh` com `MSYS_NO_PATHCONV=1`.

### 4. Publicar

```bash
railway link --project hermes --environment <ambiente>
railway up --service hermes-api    --detach
railway up --service hermes-worker --detach
railway up --service hermes-web    --detach
```

Passe o commit como `BUILD_VERSION` (variável de build do serviço) para que `/version` identifique
o que está no ar. Publique a API e o worker do **mesmo** commit: os dois compartilham esquema e
formato de tarefa.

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
