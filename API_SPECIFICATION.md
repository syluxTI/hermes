# API_SPECIFICATION.md

**Hermes · Especificação da API REST**
Versão 0.1 · Fase 1 (contrato projetado, não implementado).
A especificação OpenAPI 3.1 será gerada a partir das anotações do código em `docs/openapi.yaml` e é a referência executável; este documento é o contrato de projeto.

---

## 1. Convenções

**Base:** `/api/v1`. Mudança incompatível cria `/api/v2`; a v1 permanece durante a transição anunciada.

**Autenticação:** `Authorization: Bearer <access_token>` em toda rota, exceto `/auth/*`, `/webhooks/*` e `/healthz`.

**Escopo de clientes:** derivado do token, nunca do corpo ou da query. O backend aplica `app.client_scope` por transação; informar escopo no payload é ignorado.

**Formatos:** JSON UTF-8. Datas em RFC 3339 UTC. **Valores monetários trafegam como string decimal** (`"1234.560000"`) acompanhados de `currency`, para eliminar erro de ponto flutuante em JavaScript.

**Paginação:** por cursor. `?limit=50&cursor=<opaco>`; resposta traz `data` e `page: { next_cursor, has_more }`. `limit` máximo 200.

**Filtros comuns:** `client_id`, `company_id`, `date_from`, `date_to`, `status`, `q`, `sort`.

**Idempotência:** `Idempotency-Key` obrigatório em `POST` que cria efeito financeiro ou externo. Repetição com a mesma chave retorna o resultado original.

**Erros (RFC 7807):**

```json
{
  "type": "https://hermes.sylux.com/errors/validation_failed",
  "title": "Validação falhou",
  "status": 422,
  "detail": "O campo gross_amount é obrigatório",
  "request_id": "01JF...",
  "errors": [{ "field": "gross_amount", "code": "required" }]
}
```

Códigos: 400 malformado · 401 não autenticado · 403 sem permissão · 404 inexistente ou fora da organização · 409 conflito de estado · 422 validação · 429 limite excedido · 503 dependência indisponível.
**404 em vez de 403 para recurso fora do escopo de clientes do usuário** — não confirmar existência.

**Rate limit:** cabeçalhos `X-RateLimit-Limit`, `X-RateLimit-Remaining`, `X-RateLimit-Reset`; `Retry-After` no 429.

---

## 2. Autenticação e identidade

```
POST   /auth/login                 { email, password } → tokens ou mfa_required
POST   /auth/mfa/verify            { mfa_token, code }
POST   /auth/refresh               rotação de refresh token
POST   /auth/logout                revoga a sessão
POST   /auth/password/forgot       resposta uniforme
POST   /auth/password/reset
GET    /auth/me                    usuário, papéis, permissões efetivas
GET    /auth/sessions
DELETE /auth/sessions/{id}
POST   /auth/mfa/enroll            → segredo TOTP + códigos de recuperação
POST   /auth/mfa/disable           exige senha + código
```

```
GET    /users · POST /users · GET|PATCH /users/{id}
POST   /users/{id}/suspend · /activate
GET    /roles · POST /roles · PATCH /roles/{id}
GET    /permissions
POST   /users/{id}/roles           { role_id, scope_client_id? }
DELETE /users/{id}/roles/{role_id}
```

---

## 3. Clientes, empresas e contas

```
GET|POST   /clients
GET|PATCH  /clients/{id}
DELETE     /clients/{id}                 exclusão lógica
GET        /clients/{id}/overview        visão 360° consolidada

GET|POST   /clients/{id}/companies
GET|PATCH  /companies/{id}
GET|PUT    /companies/{id}/tax-profile   nunca presumido (BR-080)

GET|POST   /financial-accounts
GET|PATCH  /financial-accounts/{id}
GET        /financial-accounts/{id}/balance-history
```

`GET /clients/{id}/overview` retorna contagens e totais **por estágio**, nunca somados (BR-062).

---

## 4. Integrações

```
GET    /integrations/catalog                 provedores + capacidades + status
GET|POST /integrations
GET|PATCH /integrations/{id}
POST   /integrations/{id}/authenticate       → authorization_url ou resultado
GET    /integrations/{id}/oauth/callback
POST   /integrations/{id}/test-connection    único caminho para o estado connected
POST   /integrations/{id}/sync               { sync_type, date_from, date_to }
GET    /integrations/{id}/syncs
GET    /integrations/syncs/{sync_id}
POST   /integrations/{id}/disconnect
DELETE /integrations/{id}
GET    /integrations/{id}/capabilities
GET    /integrations/{id}/documentation

POST   /webhooks/{provider_key}              público, assinatura verificada
```

Credenciais **nunca** são retornadas por nenhuma dessas rotas (SECURITY.md §4). `GET /integrations/{id}` expõe apenas tipo de autenticação, escopos, validade e metadados.

---

## 5. Importação e exportação

```
POST   /ingestions                      multipart, lote de arquivos
GET    /ingestions · GET /ingestions/{id}
GET    /ingestions/{id}/preview         amostra do parse
PUT    /ingestions/{id}/mapping         mapeamento de colunas
POST   /ingestions/{id}/validate
GET    /ingestions/{id}/staging         ?validation_status=invalid|duplicate|...
POST   /ingestions/{id}/commit          promove staging → núcleo (idempotente)
POST   /ingestions/{id}/reprocess
DELETE /ingestions/{id}                 descarta staging; não afeta dado já promovido

POST   /exports                         { type, format, filters }
GET    /exports/{id}                    status
GET    /exports/{id}/download           URL assinada de curta validade
```

`commit` é transacional: ou todas as linhas válidas são promovidas, ou nenhuma. Linhas inválidas permanecem em staging com o motivo.

---

## 6. Núcleo financeiro

```
GET    /transactions                    filtros ricos + cursor
GET    /transactions/{id}
GET    /transactions/{id}/source        raw_record de origem (prova)
GET    /transactions/{id}/fees
GET    /transactions/{id}/timeline      tudo que tocou a transação
PATCH  /transactions/{id}               campos editáveis, com trilha obrigatória
POST   /transactions                    lançamento manual, exige justificativa

GET    /financial-movements
GET    /bank-statements · GET /bank-statements/{id}
GET    /payment-fees                    ?has_expected=false → sem base documental
```

---

## 7. Conciliação

```
POST   /reconciliations                 { client_id, period, scope }
GET    /reconciliations · GET /reconciliations/{id}
GET    /reconciliations/{id}/items      ?status=awaiting_review
POST   /reconciliations/{id}/items/{item_id}/match     { target_id, justification }
POST   /reconciliations/{id}/items/{item_id}/unmatch   { reason }
POST   /reconciliations/{id}/items/{item_id}/review    { decision, notes }
GET    /reconciliations/{id}/suggestions/{item_id}     candidatos + confiança + critérios
```

`match` exige `justification` não-vazia (BR-029). As sugestões retornam **todos** os candidatos com pontuação; a escolha automática só ocorre sob BR-022.

---

## 8. Auditoria, vazamento e contestações

```
POST   /audits · GET /audits · GET|PATCH /audits/{id}
POST   /audits/{id}/run
GET    /audits/{id}/findings
GET    /findings/{id}
PATCH  /findings/{id}/classification    { classification, rationale }
POST   /findings/{id}/evidences         anexa evidência
DELETE /findings/{id}/evidences/{ev_id}
POST   /audits/{id}/approve             exige revisão concluída
POST   /audits/{id}/reject

GET    /leakage/findings                ?stage=identified|estimated|...
GET    /leakage/summary                 totais segregados por estágio
POST   /leakage/findings/{id}/promote   { target_stage, justification }

POST   /disputes · GET /disputes · GET|PATCH /disputes/{id}
POST   /disputes/{id}/authorize         exige permissão disputes.authorize + MFA
POST   /disputes/{id}/submit            só após authorize (BR-092)
POST   /disputes/{id}/events
POST   /disputes/{id}/recovery          { amount, evidence_document_id }
```

`PATCH /findings/{id}/classification` rejeita `irregular_confirmed` com 422 se faltar evidência ou revisão (BR-044). `GET /leakage/summary` **nunca** devolve um total agregando estágios.

---

## 9. Contratos e documentos

```
POST   /documents                       upload
GET    /documents · GET /documents/{id}
GET    /documents/{id}/download         URL assinada, acesso auditado
GET    /documents/{id}/extraction       texto e campos extraídos
POST   /documents/{id}/reprocess-ocr

POST   /contracts · GET /contracts · GET|PATCH /contracts/{id}
GET    /contracts/{id}/clauses
POST   /contracts/{id}/clauses
PATCH  /clauses/{id}                    gera versão em histórico
POST   /clauses/{id}/validate           marca validação humana
GET    /contracts/{id}/history
```

---

## 10. Tributário

```
GET    /tax/rules                       ?tax_type&scope&valid_on=2026-12-17
GET    /tax/rules/{id} · GET /tax/rules/{id}/history
POST   /tax/rules · PATCH /tax/rules/{id}
POST   /tax/rules/{id}/verify           registra verificação de vigência
GET    /tax/updates                     alterações detectadas
POST   /tax/updates/{id}/assess         avaliação de impacto
GET    /tax/analysis                    ?company_id&period
```

`valid_on` é obrigatório em qualquer consulta que alimente cálculo: a regra retornada é a vigente **na data do fato gerador** (BR-082).

---

## 11. Dashboard, relatórios e operação

```
GET    /dashboard/summary               ?client_id&date_from&date_to
GET    /dashboard/charts/{chart_key}
GET    /dashboard/filters

POST   /reports                         { report_type, format, filters }
GET    /reports · GET /reports/{id}
GET    /reports/{id}/download

GET    /tasks · GET /tasks/{id}
POST   /tasks/{id}/retry · /cancel
GET    /tasks/queues/status             profundidade e idade dos jobs

GET    /notifications
POST   /notifications/{id}/read · POST /notifications/read-all

GET    /activity-logs                   ?entity_type&entity_id&actor&date_from
GET    /settings · PATCH /settings

GET    /credentials                     credentials.read   cofre da instância, sem nenhum segredo
PUT    /credentials/{key}               credentials.write  { secret, reason, expires_at? }
DELETE /credentials/{key}?reason=       credentials.write  revoga e apaga o segredo
```

### Cofre de credenciais da instância

`/credentials` é a área única das chaves das dependências externas da instância (`ai.api_key`,
`mail.api_key`, `metrics.token`). O segredo entra pelo `PUT` e nunca mais sai: a resposta de qualquer
dos três verbos é o catálogo com `key`, `label`, `description`, `env_var`, `source`
(`vault` | `env` | `none`), `status` (`configurada` | `vencida` | `nao_configurada`), `configured`,
`fingerprint` (SHA-256 truncado em 12 hex), `encryption_version`, `expires_at`, `configured_at`,
`configured_by`, `revoked_at`, `revoked_by` e `rotations`. Não existe campo com o valor.

- **Permissão própria**: `credentials.read` e `credentials.write`, concedidas só a `owner` e `admin`.
  `settings.read` e `settings.write` não abrem o cofre.
- **Precedência**: o cofre vence a variável de ambiente sempre que houver credencial ativa e não
  vencida; a variável é a reserva do primeiro boot e do CI. Credencial vencida não é usada e a
  leitura cai para a variável, se houver.
- **Recarga em runtime**: o consumidor resolve a credencial a cada chamada, sem cache. Registrar,
  rotacionar ou revogar vale no uso seguinte, em todos os processos, sem reiniciar o serviço.
- **Motivo obrigatório** em `PUT` e `DELETE`; cada operação grava `credentials.stored` ou
  `credentials.revoked` em `activity_logs` com o `fingerprint` antes e depois, nunca o valor.
- `PUT` recusa com 422 segredo curto demais para a dependência, segredo com espaço ou quebra de
  linha, validade no passado e motivo ausente; chave fora do catálogo responde 404; `DELETE` sem
  credencial ativa responde 409.

Toda resposta de dashboard inclui `meta: { period, filters, generated_at, data_completeness }`, onde `data_completeness` sinaliza dado parcial e a razão (BR-115).

---

## 12. Camada de IA

```
GET    /ai/status                       disponibilidade e razão quando indisponível
GET    /ai/consents                     ai.read
POST   /ai/consents                     ai.consent    { client_id, purpose, term_version }
POST   /ai/consents/{id}/revoke         ai.consent
POST   /ai/analyses                     ai.use        { client_id, purpose, params }
GET    /ai/analyses                     ai.read
GET    /ai/analyses/{id}                ai.read
GET    /ai/proposals                    ai.read
GET    /ai/proposals/{id}               ai.read
POST   /ai/proposals/{id}/accept        ai.review     { justification }
POST   /ai/proposals/{id}/reject        ai.review     { justification }
GET    /ai/usage                        ai.read       consumo e custo por período
```

A análise é **assíncrona**: `POST /ai/analyses` enfileira e devolve a execução; o resultado é lido em `GET /ai/analyses/{id}` e a saída revisável em `GET /ai/proposals`.

Nenhuma finalidade é atendida sem consentimento vigente do cliente para aquela finalidade (BR-106): a conferência é feita no pedido e de novo no momento do envio, e uma análise sem consentimento fica `blocked` com zero chamadas ao provedor.

Toda resposta carrega `sources`, `evidences`, `criteria`, `confidence` e `limitations` (BR-102), e nada é persistido em tabela financeira: a saída entra como proposta revisável, com registro em `activity_logs`. A negação de escrita financeira é **privilégio de banco**, não regra de aplicação — a camada opera sob o papel `hermes_ai`, que só tem `SELECT` por coluna no núcleo e escrita restrita a `ai_runs`, `ai_proposals` e `activity_logs`.

Sem chave de provedor configurada, as rotas que chamam o provedor respondem **503 `ai_unavailable`** com a razão em texto, e nenhuma resposta é simulada.

---

## 13. Operação e saúde

```
GET /healthz    processo vivo
GET /readyz     PostgreSQL + Redis + versão de migração
GET /version    build, commit, versões de engine e ruleset
```

---

## 14. Nomenclatura

Coleções no plural, kebab-case em caminho, snake_case em campo. Ações que não são CRUD são subrecursos imperativos (`/approve`, `/authorize`, `/test-connection`). Nenhum verbo em caminho de coleção. Nenhum endpoint retorna segredo, credencial ou valor derivado sem a origem correspondente.

---

## Adendo da Fase 4 · rotas implementadas e desvios

O código dos handlers em `services/api/internal/` é a referência.

- **Cadastro**: `/clients` (CRUD e `/clients/{id}/overview`), `/clients/{id}/companies`, `/companies` (inclui `GET /companies` e `DELETE /companies/{id}`), `/financial-accounts` (inclui `DELETE` e `/{id}/balance-history`, com `meta.unreliable_dates`). `Company` traz `client_name`.
- **Razão**: `/transactions` (lista, `summary`, detalhe, `source`, `fees`, `timeline`, `POST` manual com `Idempotency-Key`, `PATCH`, `DELETE` de manual), `/financial-movements` (lista, `summary`, `source`; filtros incluem `currency` e `source_kind`), `/bank-statements`, `/payment-fees`.
- **Ingestão**: `POST /ingestions` (multipart; resultado por arquivo `accepted`, `duplicate_file` ou `rejected` com `code`), `GET /ingestions`, `GET /ingestions/{id}`, `/preview`, `PUT /mapping`, `POST /validate`, `GET /staging`, `POST /commit` (com `Idempotency-Key`; `confirm_ocr` obrigatório quando houve OCR), `POST /reprocess`, `DELETE`.
- **Exportação e relatórios**: `POST /exports`, `GET /exports/{id}`, `GET /reports`, `GET /reports/{id}`, `DELETE /reports/{id}`. **O download é streaming autenticado** (`/exports/{id}/download` e `/reports/{id}/download`), não URL assinada como previa a §5; relatório expirado responde 410. `POST /reports` não existe: `POST /exports` cobre o caso.
- **Dashboard**: `/dashboard/summary`, `/dashboard/charts/{chart_key}`, `/dashboard/filters`. Indicadores de fases futuras vêm com `available: false` e o motivo.
- **Operação**: `/tasks` (lista, `/queues/status`, detalhe, `retry`, `cancel`), `/notifications` (lista com `meta.unread_count`, `read`, `read-all`), `/activity-logs`, `/settings` (`GET` e `PATCH` atômico com motivo), `/credentials` (cofre de chaves externas, sem segredo na resposta).
- **Erros de domínio novos (422)**: `external_id_conflict` (staging), `company_mismatch` e `currency_mismatch` (lançamento manual), `ocr_unconfirmed` e `nothing_to_promote` (commit).

---

## Adendo de 23/12/2026 · documentos legais e consentimento de cookies

Doze rotas sob `/api/v1/legal`. Quatro são **públicas por desenho** — o aviso de cookies e as páginas
de termos e privacidade precisam funcionar antes do login — e estão declaradas como tal na lista
fechada `publicRoutes` do teste de segurança, que exige 401 de toda rota não listada.

### Públicas

| Método | Rota | Devolve |
|---|---|---|
| `GET` | `/legal/documents` | Coleção das versões vigentes dos três documentos, **sem o corpo** |
| `GET` | `/legal/documents/:slug` | A versão vigente **com o corpo** em Markdown. `slug` ∈ `termos` \| `privacidade` \| `cookies` |
| `GET` | `/legal/cookies` | `policy_version`, `policy_sha256`, o catálogo por categoria, o consentimento vigente deste navegador e `needs_decision` |
| `PUT` | `/legal/cookies/consent` | Registra a manifestação. Corpo: `decision` e `preferences` |

`PUT /legal/cookies/consent` aceita `accepted_all` (exige `preferences` verdadeiro),
`rejected_optional` e `withdrawn` (exigem falso) e `custom` (livre). Combinação incoerente responde
**422** com código `invalid_decision` — a mesma regra vale no banco, por restrição. A rota emite os
cookies `hermes_visitor` (identificador aleatório do navegador, `HttpOnly`) e `hermes_consent`
(decisão e versão aceita, legível pelo cliente para que a interface não precise consultar a API a cada
carga).

### Privadas

| Método | Rota | Permissão |
|---|---|---|
| `GET` | `/legal/acceptances/me` | só autenticação — `pending` e `accepted` do próprio usuário |
| `POST` | `/legal/acceptances` | só autenticação — registra o aceite da própria conta |
| `GET` | `/legal/cookies/history` | só autenticação — histórico de manifestação do próprio navegador |
| `GET` | `/legal/documents/:slug/history` | `legal.read` |
| `POST` | `/legal/documents` | `legal.publish` |

`POST /legal/acceptances` recebe `kind`, `version`, `content_sha256` e `context`. O hash não é
decorativo: se a versão deixou de ser a vigente responde **409** (`a versão aceita não é mais a
vigente`), e se o hash não corresponde ao texto vigente responde **409** (`o texto aceito não
corresponde ao texto vigente`). Isso impede registrar aceite de um texto que não era o que estava em
tela. Aceitar duas vezes a mesma versão é **idempotente**: devolve o mesmo registro, com a data
original.

`POST /legal/documents` recebe `kind`, `version`, `title`, `summary`, `body`, `effective_from`
opcional e `no_acceptance` opcional. Publicar aposenta a versão anterior na mesma transação. O corpo
precisa de pelo menos 200 caracteres (**422** `too_short`), a versão precisa seguir `AAAA-MM-DD[.N]`
com mês e dia válidos (**422** `invalid_version`) e versão repetida responde **409**.

### Portão de aceite

Um middleware aplicado ao grupo privado responde **403** com código `legal_acceptance_required` a
qualquer requisição que não seja `GET`, `HEAD` ou `OPTIONS` enquanto houver documento vigente que
exija aceite e ainda não aceito pelo usuário. As próprias rotas de `/legal` ficam de fora, para que o
usuário consiga ler e aceitar. Leitura permanece liberada: a interface bloqueia tudo, a API bloqueia a
escrita.
