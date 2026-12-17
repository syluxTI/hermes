# PROGRESS.md

**Hermes · Acompanhamento de progresso**
Exigido pela Seção 26 da especificação. Atualizado continuamente, nunca apenas ao final de uma fase.
Última atualização: 17 de dezembro de 2026.

---

## Estado geral

| Fase | Situação | Observação |
|---|---|---|
| 1 — Diagnóstico | **Concluída** | 8 documentos entregues |
| 2 — Fundação | **Concluída** | Local e Railway `development` no ar |
| 3 — Design System | Não iniciada | Próxima |
| 4 — Núcleo financeiro | Não iniciada | — |
| 5 — Integrações | Não iniciada | — |
| 6 — Conciliação | Não iniciada | — |
| 7 — Auditoria e vazamento | Não iniciada | — |
| 8 — Documentos e tributação | Não iniciada | — |
| 9 — Inteligência artificial | Não iniciada | — |
| 10 — Produção | Não iniciada | — |

---

## Fase 1 — Diagnóstico · concluída

Inventário da raiz (4 arquivos), versionamento sem commits, ambiente local levantado, Design System Sylux v1.0 extraído integralmente (12 páginas), duas versões da marca analisadas, oito documentos mestres redigidos.

Decisão de produto registrada em 17/12/2026: **Hermes é instância única da LF Gestão Financeira** (Q-07). Consequência aplicada em ARCHITECTURE ADR-004, DATABASE_SCHEMA §0 e §13, SECURITY §3 e API_SPECIFICATION §1: não existe camada de organização e a chave de isolamento é `client_id`.

---

## Fase 2 — Fundação · concluída

### O que foi implementado

**Infraestrutura local** — `docker-compose` com PostgreSQL 17 (porta 5433) e Redis 7 (porta 6380), ambos com health check.

**Banco de dados** — 7 migrações versionadas com checksum e reversão:

| Migração | Conteúdo |
|---|---|
| `0001_foundation` | extensões, papel de aplicação `hermes_app`, privilégios padrão, `instance_settings`, funções de escopo |
| `0002_identity` | `users`, `mfa_recovery_codes`, `roles`, `permissions`, `role_permissions`, `user_roles`, `sessions` |
| `0003_clients` | `clients`, `companies` |
| `0004_activity_logs` | `activity_logs` (append-only), `tasks`, `notifications` |
| `0005_rls` | Row Level Security com `FORCE` em todas as tabelas com `client_id` |
| `0006_seed_rbac` | 44 permissões, 6 papéis, 153 vínculos |
| `0007_grants` | leitura de `schema_migrations` pelo papel de aplicação |

**Backend Go 1.27 / Gin** — configuração validada na partida, logger JSON com redação obrigatória, pool PostgreSQL, cliente Redis, middlewares (request-id, recovery, log, cabeçalhos de segurança, CORS), Argon2id, AES-256-GCM, JWT EdDSA com propósito declarado, TOTP, rate limit por IP no Redis, `/healthz`, `/readyz` (verifica PostgreSQL, Redis e versão de migração) e `/version`.

**Identidade e acesso** — login, matrícula e verificação de MFA, refresh com rotação e detecção de reuso (revoga a família), logout, sessões listáveis e revogáveis, bloqueio por tentativas, RBAC com 44 permissões, concessão de papel com escopo de carteira, trilha em `activity_logs`.

**Isolamento** — duas camadas: escopo no repositório e RLS no PostgreSQL via `app.client_scope`. A aplicação conecta como `hermes_app`, papel sem privilégio de superusuário, de modo que a política realmente se aplica.

**Frontend Angular 22** — CLI oficial, build `@angular/build:application`, rotas com `authGuard`/`guestGuard`, verificação de permissão por rota, interceptor com refresh automático em 401, dev server com proxy `/api` (mesma origem preserva o cookie `SameSite=Strict`), tela de login com os três passos (credenciais, matrícula de MFA, segundo fator), visão geral, carteira de clientes, página 403, tokens do Design System e alternância Ink/Paper.

**Entrega e operação** — `hermesctl` (migrate up/down/status, create-user, set-app-password), Dockerfile da API e do frontend com nginx, CI com job de backend (fmt, vet, build, migrações, testes com `-race`), job de frontend (testes e build) e varredura de segredos versionados.

### O que está funcional e verificado

Verificação end-to-end executada em 17/12/2026 contra a API real: **24 de 24 checagens passaram.**

| Verificação | Resultado |
|---|---|
| Login de papel com MFA exige matrícula antes de emitir sessão | passou |
| Matrícula devolve segredo TOTP e 10 códigos de recuperação | passou |
| Código TOTP inválido rejeitado na ativação | passou |
| Ativação com TOTP válido emite access token | passou |
| Login seguinte exige segundo fator | passou |
| Verificação TOTP conclui o login | passou |
| Senha incorreta retorna 401 | passou |
| Perfil traz escopo e as 44 permissões | passou |
| Rota privada sem token retorna 401 | passou |
| Token adulterado retorna 401 | passou |
| Criação de clientes pelo owner | passou |
| CNPJ inválido rejeitado com 422 | passou |
| Revogação e concessão de papel com escopo | passou |
| Analista faz login sem MFA | passou |
| **RLS: analista enxerga apenas o cliente da sua carteira** | passou |
| **RLS: cliente fora da carteira retorna 404** | passou |
| RBAC: analista não cria cliente (403) | passou |
| RBAC: analista não lista usuários (403) | passou |
| Token de matrícula não reutilizável após MFA ativo | passou |

Suíte automatizada: **Go — 4 pacotes com testes, todos verdes, incluindo 3 testes de isolamento contra o PostgreSQL real.** Frontend — 3 testes passando no Vitest.

Validação visual no Chrome: login, visão geral e carteira renderizam nos dois temas, sem erro de console. O analista vê um cliente; o segundo cliente não aparece.

### O que depende de credenciais

Nada na Fase 2. A Fase 5 inteira depende de credenciais de provedor (Q-05).

### Deploy Railway · ambiente development no ar

Projeto `hermes` criado no workspace Sylux em 17/12/2026, ambiente `development`. Detalhes em [docs/runbooks/railway.md](docs/runbooks/railway.md).

| Serviço | Estado |
|---|---|
| `Postgres` | online, 7 migrações aplicadas |
| `Redis` | online |
| `hermes-api` | online — https://hermes-api-development.up.railway.app |
| `hermes-web` | online — https://hermes-web-development.up.railway.app |

Verificado na nuvem: `healthz` ok, `readyz` **ready** (postgres ok, redis ok, migração 0007), `version` reportando ambiente `development`, frontend servindo o SPA e o proxy `/api` chegando à API (401 para credencial inválida, como esperado).

Decisão de segurança aplicada no provisionamento: o PostgreSQL da Railway entrega um papel **superusuário** em `DATABASE_URL`, e superusuário **ignora Row Level Security**. Usar essa URL na aplicação desligaria silenciosamente o isolamento entre clientes. A aplicação conecta como `hermes_app`; a URL de superusuário fica restrita ao passo de migração.

Não provisionado de propósito: `hermes-worker` (não existe código de worker até a Fase 4) e os ambientes `staging` e `production` (Fase 10). O ambiente `production` existe vazio, sem serviços e sem custo.

### Problemas encontrados e resolvidos

1. **MFA obrigatório impedia o primeiro login.** Papel `owner` exige MFA, mas sem sessão não havia como matricular. Resolvido com token de matrícula de propósito restrito (`mfa_setup`), aceito apenas em duas rotas, invalidado quando o MFA já está ativo.
2. **`create-user` não era transacional.** Uma falha após o `INSERT` deixava usuário sem papel. Resolvido com transação única.
3. **`readyz` reportava "nenhuma migração aplicada".** O papel de aplicação não tinha leitura em `schema_migrations`. Resolvido na migração `0007`.
4. **Autofill do Chrome quebrava o campo.** O rótulo flutuante não subia e o navegador pintava o fundo de azul, violando o Design System. Resolvido com tratamento de `:-webkit-autofill`.
5. **Chave primária inválida em `user_roles`.** `scope_client_id` é nulável e não podia compor a PK. Resolvido com `id` próprio e índice único sobre `coalesce(scope_client_id, uuid zero)`.

### Pendências

| Pendência | Bloqueia |
|---|---|
| Criar o primeiro usuário no ambiente development | uso da aplicação na nuvem |
| Health check nativo da Railway apontando para `/readyz` | — |
| Q-02 armazenamento de documentos | Fase 4 |
| Q-04 motor de OCR | Fase 4 |
| Q-05 credenciais de provedor | Fase 5 |
| Q-06 vetor da marca | Fase 3 |
| Q-08 prazo de retenção documental | Fase 4 |
| Q-03 provedor de IA | Fase 9 |

### Próxima etapa

**Fase 3 — Design System.** Biblioteca de componentes Sylux, navegação dos 19 módulos, motion com GSAP, Anime.js e Three.js, catálogo de componentes para revisão visual.

---

## Registro de limitações declaradas

Conforme a Seção 2 da especificação, limitações são registradas explicitamente e nunca escondidas atrás de interface simulada.

| Data | Limitação | Impacto |
|---|---|---|
| 2026-12-17 | Nenhuma documentação oficial de provedor consultada | Matriz de integrações é plano de investigação, não levantamento concluído |
| 2026-12-17 | Nenhuma credencial de provedor disponível | Nenhuma integração pode ser declarada funcional |
| 2026-12-17 | Marca apenas em raster | Conformidade visual total com o Design System ainda não é possível; a nav usa marca textual provisória |
| 2026-12-17 | Repositório `sylux` original indisponível | O PDF é a autoridade vigente do Design System |
| 2026-12-17 | Ambiente development sem usuário cadastrado | A aplicação na nuvem só é utilizável após `create-user`; nenhuma credencial foi definida por terceiros |
| 2026-12-17 | Dashboard sem indicadores | Proposital: nenhum número é exibido antes de existir registro real (BR-110) |

---

## Resolvidos

| Data | Item | Como |
|---|---|---|
| 2026-12-17 | R-01 Go ausente | Go 1.27.5 instalado |
| 2026-12-17 | Q-01 conta Railway | Conta Sylux criada e liberada; CLI autenticada |
| 2026-12-17 | Q-07 modelo de tenancy | Instância única da LF (ADR-004) |
