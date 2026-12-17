# Runbook · Railway

Projeto `hermes` · workspace Sylux's Projects · criado em 17 de dezembro de 2026.

| Identificador | Valor |
|---|---|
| Project ID | `39e8455e-6f02-47c2-a418-5d2f9af1e79e` |
| Ambiente ativo | `development` (`40504f2c-f426-48d5-9ffd-32c239fd2928`) |
| Ambiente `production` | criado por padrão, **vazio e sem serviços** |

## Serviços no ambiente development

| Serviço | Origem | Endereço |
|---|---|---|
| `Postgres` | template `postgres-ssl:18`, volume 4,9 GB | interno `postgres.railway.internal:5432` |
| `Redis` | template Railway | interno |
| `hermes-api` | `services/api/Dockerfile` | https://hermes-api-development.up.railway.app |
| `hermes-web` | `apps/web/Dockerfile` (nginx) | https://hermes-web-development.up.railway.app |

`hermes-worker` **não foi provisionado**: não existe código de worker até a Fase 4. Criar um serviço vazio apenas para cumprir o diagrama produziria um serviço que não sobe.

## Topologia

O frontend serve o SPA e faz proxy de `/api` para `hermes-api` pela rede privada. Isso mantém **mesma origem**, o que preserva o cookie de refresh `SameSite=Strict` — motivo pelo qual a API não é exposta ao navegador diretamente.

O nginx resolve o upstream **em tempo de execução**: `resolver ${NGINX_LOCAL_RESOLVERS}` mais `proxy_pass $api_upstream$request_uri` em `apps/web/nginx.conf.template`, com `NGINX_ENTRYPOINT_LOCAL_RESOLVERS=1` no Dockerfile. Com `proxy_pass` apontando para um nome literal, o nginx resolve o DNS uma única vez na inicialização e guarda o IP; como a Railway atribui um novo IP privado a cada deploy, todo deploy do `hermes-api` deixava o proxy apontando para um endereço morto e `/api` passava a dar timeout até o `hermes-web` ser reiniciado. Reproduzido e corrigido em 17 de dezembro de 2026.

## Variáveis do hermes-api

| Variável | Origem |
|---|---|
| `HERMES_ENV` | `development` |
| `HERMES_MIGRATION_URL` | `${{Postgres.DATABASE_URL}}` — superusuário, usado **apenas** por migração |
| `HERMES_DATABASE_URL` | `hermes_app` montado a partir de `PGHOST`/`PGPORT`/`PGDATABASE` |
| `HERMES_DB_APP_PASSWORD` | gerada no provisionamento |
| `HERMES_JWT_SEED`, `HERMES_ENCRYPTION_KEY` | geradas no provisionamento, distintas das locais |
| `HERMES_REDIS_URL` | `${{Redis.REDIS_URL}}` |
| `HERMES_COOKIE_SECURE` | `true` |
| `HERMES_TRUSTED_PROXIES` | `0.0.0.0/0` (atrás do proxy da Railway) |
| `HERMES_CORS_ORIGINS` | domínio do `hermes-web` |
| `RAILWAY_DOCKERFILE_PATH` | `services/api/Dockerfile` |

**A aplicação nunca conecta como superusuário.** O PostgreSQL da Railway entrega um papel superusuário em `DATABASE_URL`, e superusuário **ignora Row Level Security** — o isolamento entre clientes seria silenciosamente desligado. Por isso a aplicação usa `hermes_app`, criado pela migração `0001` e sem o atributo de superusuário.

## Deploy

```bash
railway link --project hermes --environment development
railway up --service hermes-api --detach
railway up --service hermes-web --detach
```

## Migrações

Executadas por SSH no container, nunca automaticamente na partida:

```bash
railway ssh --service hermes-api /app/hermesctl migrate status -dir /app/db/migrations
railway ssh --service hermes-api /app/hermesctl migrate up     -dir /app/db/migrations
```

Antes de qualquer migração destrutiva em ambiente com dado real: backup verificado e aprovação registrada (Seção 22 da especificação).

## Primeiro usuário

Ainda **não existe usuário** no ambiente development. Criar com senha própria:

```bash
railway ssh --service hermes-api /app/hermesctl create-user \
  -email voce@empresa.com -name "Seu Nome" -password "sua-senha-de-12-ou-mais" -role owner
```

O papel `owner` exige MFA: o primeiro login devolve token de matrícula e a interface conduz a configuração do TOTP.

Gere a senha **sem caracteres ambíguos** (`0`/`O`, `1`/`l`/`I`). Senha digitada errada conta como tentativa falha, e cinco falhas consecutivas bloqueiam a conta por 15 minutos (`lockThreshold` e `lockDuration` em `services/api/internal/identity/service.go`).

## Recuperação de acesso

```bash
railway ssh --service hermes-api /app/hermesctl reset-password -email voce@empresa.com -password "nova-senha-de-12-ou-mais"
railway ssh --service hermes-api /app/hermesctl unlock-user -email voce@empresa.com
```

`reset-password` troca o hash, zera o contador de falhas, remove o bloqueio e revoga as sessões ativas. `unlock-user` apenas remove o bloqueio, sem tocar na senha. Ambos registram em `activity_logs` com ator `system`.

A senha viaja como argumento de linha de comando e fica visível na lista de processos do container durante a execução. Aceitável em `development`; antes de `production`, trocar por leitura em stdin.

No Git Bash do Windows, prefixe com `MSYS_NO_PATHCONV=1` — caso contrário `/app/hermesctl` é convertido para um caminho Windows antes de chegar ao container.

## Verificação

```bash
curl https://hermes-api-development.up.railway.app/healthz
curl https://hermes-api-development.up.railway.app/readyz
curl https://hermes-api-development.up.railway.app/version
curl -I https://hermes-web-development.up.railway.app
```

`readyz` só responde `ready` com PostgreSQL acessível, Redis acessível e a versão de migração aplicada igual à esperada pelo binário.

## Acesso SSH

A chave `~/.ssh/id_ed25519_railway_hermes` foi gerada e registrada na Railway como `hermes-deploy` (a chave pessoal preexistente já pertencia a outra conta Railway). Remover com:

```bash
railway ssh keys remove hermes-deploy
```

## Pendente

- `hermes-worker` — Fase 4.
- Ambientes `staging` e `production` — Fase 10.
- Backup com restauração testada — Fase 10, obrigatório antes de qualquer dado real.
- Health check nativo da Railway apontando para `/readyz`.
