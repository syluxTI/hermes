# Runbook · ambiente local

## Subir o ambiente

```
docker compose -f infra/docker/docker-compose.yml up -d
cd services/api && go run ./cmd/hermesctl migrate up -dir ../../db/migrations
cd services/api && go run ./cmd/api
cd apps/web && npx ng serve
```

PostgreSQL responde em 5433 e Redis em 6380, ambos com health check. A API lê `.env` da raiz.
O `hermesctl` recebe o diretório de migrações por `-dir`, não por variável de ambiente.

## Usuários de desenvolvimento

Contas que existem **apenas** no PostgreSQL local. Nenhuma delas existe em `development`,
`staging` ou `production`, e nenhuma deve ser recriada fora desta máquina.

| E-mail | Papel | MFA | Para que serve |
|---|---|---|---|
| `revisao.visual@hermes.local` | `viewer` | não exige | Revisão visual do Design System sem o fluxo de TOTP |

Senha de `revisao.visual@hermes.local`: `Fase3.Catalogo.Local#2026`

Papéis `owner`, `admin` e `auditor` exigem MFA; `analyst`, `viewer` e `client_portal` não.
Para revisar interface sem passar pelo TOTP, use um papel sem MFA.

## Verificar a base legal

```
docker exec hermes-postgres psql -U hermes -d hermes -P pager=off   -c "SELECT code, domain, period_months, verified_at, next_review_at FROM legal_references ORDER BY code;"
```

Os oito dispositivos devem aparecer com `next_review_at` exatamente seis meses após `verified_at`.

## Fase 4 · worker, testes e OCR

- **Worker**: em `development` a API embute o worker de tarefas (`HERMES_WORKER_INLINE=true`), que processa importações e relatórios. Fora de desenvolvimento rode `go run ./cmd/worker` em `services/api` e deixe a variável em `false`.
- **Testes de backend**: em `services/api`, carregue o `.env`, defina `HERMES_TEST_DATABASE_URL` com o valor de `HERMES_DATABASE_URL` e rode `go test ./... -count=1`. **Pare qualquer API ou worker ligado ao mesmo banco antes**: o worker captura as tarefas criadas pelos testes e os faz falhar.
- **Migrações**: `go run ./cmd/hermesctl migrate up -dir ../../db/migrations` a partir de `services/api`.
- **OCR**: PDF digitalizado exige `tesseract` (com o idioma `por`) e `pdftoppm` no PATH. Sem eles a importação falha com motivo explícito; PDF com texto nativo funciona normalmente.
- **Usuário de revisão visual**: a tabela acima descreve `revisao.visual@hermes.local`, mas em 22/12/2026 ele não existia no banco local. Recrie-o com `hermesctl create-user` antes de usar.
