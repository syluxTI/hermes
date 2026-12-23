# Hermes

**Plataforma Enterprise de Gestão, Inteligência, Auditoria, Conciliação e Recuperação Financeira**
Sylux Technologies · instância da LF Gestão Financeira

Hermes centraliza dados financeiros de múltiplas fontes, concilia movimentações, audita cobranças contra evidência documental, detecta vazamento de receita e produz fundamentação técnica para contestação e recuperação de valores.

---

## Documentação

| Documento | Conteúdo |
|---|---|
| [ARCHITECTURE.md](ARCHITECTURE.md) | Diagnóstico, arquitetura, ADRs, riscos, pendências |
| [DESIGN_SYSTEM.md](DESIGN_SYSTEM.md) | Design System Sylux aplicado ao Hermes |
| [DATABASE_SCHEMA.md](DATABASE_SCHEMA.md) | Modelagem PostgreSQL, regras financeiras, RLS |
| [INTEGRATIONS.md](INTEGRATIONS.md) | Adaptadores de provedor e matriz de investigação |
| [SECURITY.md](SECURITY.md) | Autenticação, RBAC, isolamento, criptografia, LGPD |
| [BUSINESS_RULES.md](BUSINESS_RULES.md) | Regras numeradas BR-001 a BR-115 |
| [API_SPECIFICATION.md](API_SPECIFICATION.md) | Contrato REST |
| [IMPLEMENTATION_PLAN.md](IMPLEMENTATION_PLAN.md) | Dez fases, critérios de aceite |
| [PROGRESS.md](PROGRESS.md) | Acompanhamento contínuo |

---

## Stack

Angular 22 · TypeScript · Go 1.27 · Gin · PostgreSQL 17 · Redis 7 · Railway · Docker

---

## Ambiente local

### Requisitos

Go 1.24+, Node 22+, Docker.

### Subir infraestrutura

```bash
docker compose -f infra/docker/docker-compose.yml up -d
```

PostgreSQL em `localhost:5433`, Redis em `localhost:6380`.

### Configurar variáveis

```bash
cp .env.example .env
```

Preencher, no mínimo:

- `HERMES_JWT_SEED` — 32 bytes em base64
- `HERMES_ENCRYPTION_KEY` — 32 bytes em base64
- `HERMES_DB_APP_PASSWORD` — senha do papel `hermes_app`
- `HERMES_DATABASE_URL` — conexão da aplicação (papel `hermes_app`)
- `HERMES_MIGRATION_URL` — conexão administrativa (papel `hermes`)

Gerar segredos:

```bash
openssl rand -base64 32
```

### Migrar e preparar o banco

```bash
cd services/api && go build -o bin/hermesctl ./cmd/hermesctl && cd ../..

./services/api/bin/hermesctl migrate up        -dir db/migrations -url "$HERMES_MIGRATION_URL"
./services/api/bin/hermesctl set-app-password  -password "$HERMES_DB_APP_PASSWORD" -url "$HERMES_MIGRATION_URL"
./services/api/bin/hermesctl create-user       -email voce@empresa.com -name "Seu Nome" -password "sua-senha-de-12+" -role owner -url "$HERMES_MIGRATION_URL"
```

O papel `owner` exige MFA: o primeiro login devolve um token de matrícula e a interface conduz a configuração do TOTP.

### Executar

```bash
cd services/api && go run ./cmd/api
cd apps/web && npm install && npm start
```

Frontend em `http://localhost:4200`, API em `http://localhost:8080`. O dev server encaminha `/api` para a API, mantendo mesma origem e o cookie de refresh `SameSite=Strict`.

---

## Testes

```bash
cd services/api
export HERMES_TEST_DATABASE_URL="$HERMES_DATABASE_URL"
go test ./... -race

cd apps/web
npx ng test --watch=false
```

Os testes de `internal/tenancy` verificam o isolamento entre clientes direto no PostgreSQL e são ignorados sem `HERMES_TEST_DATABASE_URL`. No CI eles são obrigatórios.

---

## Comandos administrativos

```
hermesctl migrate up | down -steps N | status
hermesctl create-user -email -name -password [-role owner]
hermesctl set-app-password -password [-role hermes_app]
```

---

## Princípios que o código precisa respeitar

1. Nenhum dado financeiro inventado: toda movimentação aponta para o registro bruto que a originou.
2. Nenhuma integração é apresentada como conectada sem comunicação real validada.
3. Diferença não é irregularidade: classificação definitiva exige evidência e revisão humana.
4. Valor estimado nunca é exibido como valor recuperado.
5. Valores monetários em `NUMERIC(20,6)`, decimal em Go e string no JSON. `float` é proibido.
6. Isolamento entre clientes em duas camadas: repositório e Row Level Security.
7. Interface não é funcionalidade concluída: ver os critérios de aceite da Seção 24 da especificação.

---

## Ambiente na nuvem

Railway, projeto `hermes`, ambiente `development`:

- Frontend: https://hermes-web-development.up.railway.app
- API: https://hermes-api-development.up.railway.app

Operação, variáveis e migrações em [docs/runbooks/railway.md](docs/runbooks/railway.md).

## Operação e produção

Documentação operacional escrita na Fase 10. Nenhum deploy foi feito nessa fase; o que não foi verificado em ambiente remoto está marcado como tal em cada documento.

| Documento | Conteúdo |
|---|---|
| [docs/runbooks/operacao.md](docs/runbooks/operacao.md) | Subir API e worker, migrações, rotação de segredos (e a lacuna da chave de criptografia) |
| [docs/runbooks/incidentes.md](docs/runbooks/incidentes.md) | Fila parada, `dead_letter`, importação presa, integração em erro, OCR, banco cheio, restauração |
| [docs/runbooks/deploy.md](docs/runbooks/deploy.md) | Roteiro de deploy na Railway com verificação real de disponibilidade e rollback |
| [docs/runbooks/backup-restore.md](docs/runbooks/backup-restore.md) | Scripts de backup, ensaios de restauração executados, RPO/RTO observados |
| [docs/runbooks/monitoramento.md](docs/runbooks/monitoramento.md) | `/metrics`, `/readyz` do worker, alertas e as linhas de ligação pendentes |
| [docs/runbooks/go-live.md](docs/runbooks/go-live.md) | Checklist de entrada em produção com o estado real de cada critério |
| [docs/testing/matriz-secao-24.md](docs/testing/matriz-secao-24.md) | Cada teste exigido pela Seção 24 e o teste que o comprova |
| [docs/performance/indices.md](docs/performance/indices.md) | Medições das consultas quentes e os índices da migração `0027` |

```bash
infra/backup/restore-test.sh                                   # backup → restauração em banco novo → verificação → remoção
infra/ci/scan-frontend-secrets.sh <dir do dist> --env-file .env   # nenhum segredo no build do frontend
```

---

© 2026 Sylux Technologies
