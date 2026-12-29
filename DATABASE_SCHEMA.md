# DATABASE_SCHEMA.md

**Hermes · Modelagem de dados — PostgreSQL**
Versão 0.2 · Fase 2. Decisão de tenancy aplicada em 17/12/2026.

## 0. Decisão de tenancy (Q-07)

O Hermes é **instância única da LF Gestão Financeira**. Não há camada de organização: a instância *é* a LF.

Consequência direta: **a chave de isolamento crítico é `client_id`**, exatamente o que a Seção 15 da especificação exige ("isolamento rigoroso dos dados entre clientes"). Toda tabela cujas linhas pertencem a um cliente carrega `client_id` denormalizado — mesmo quando derivável pelo pai — para que a política RLS seja direta e barata.

Tabelas **globais da instância**, sem `client_id`: `users`, `roles`, `permissions`, `role_permissions`, `user_roles`, `sessions`, `tax_rules`, `tax_rule_history`, `tax_updates`, `tasks`, `notifications`. `activity_logs` carrega `client_id NULL` (ações administrativas não têm cliente).

Migrar para SaaS multi-organização no futuro exige acrescentar `organization_id` e reescrever as políticas RLS — custo aceito nesta decisão.

---

## 1. Regras financeiras inegociáveis

| # | Regra | Implementação |
|---|---|---|
| 1 | Valores monetários em decimal exato | `NUMERIC(20,6)`. **`float`/`double precision` proibidos em qualquer coluna monetária.** |
| 2 | Moeda explícita | Toda coluna monetária acompanha `*_currency CHAR(3)` (ISO 4217), padrão `BRL`. |
| 3 | Datas e fusos padronizados | `TIMESTAMPTZ` sempre em UTC. Data de competência em `DATE` quando for data civil. |
| 4 | Bruto e líquido separados | `gross_amount` e `net_amount` nunca compartilham coluna; taxas ficam em `payment_fees`. |
| 5 | Registro original preservado | `raw_records` guarda o payload bruto imutável; o núcleo referencia, nunca sobrescreve. |
| 6 | Identificadores idempotentes | `idempotency_key` único por cliente em toda tabela de ingestão. |
| 7 | Sem duplicidade em reprocessamento | `UNIQUE (client_id, source_system, source_record_id)` nas tabelas de movimentação. |
| 8 | Fonte de cada movimentação | `source_system`, `source_record_id`, `ingestion_id` e `source_kind` obrigatórios. |
| 9 | Exclusão lógica | `deleted_at TIMESTAMPTZ NULL` em entidades de negócio; dado financeiro **nunca** é apagado fisicamente. |
| 10 | Histórico de dados críticos | `activity_logs` para tudo; tabelas `*_history` para contratos, regras tributárias e achados de auditoria. |

**Convenções:** `snake_case`; chaves primárias `UUID` com `gen_random_uuid()`; `created_at`/`updated_at` `TIMESTAMPTZ NOT NULL DEFAULT now()`; toda tabela de domínio carrega `client_id` para RLS; enums como `TEXT` + `CHECK` (evolução sem `ALTER TYPE` bloqueante).

---

## 2. Mapa de entidades

```
INSTÂNCIA (LF Gestão Financeira)
│
├─ GLOBAL   users ── user_roles ── roles ── role_permissions ── permissions
│           sessions · tax_rules ── tax_updates · tasks · notifications
│
└─ clients ─┬─ companies ─┬─ financial_accounts
            │             ├─ contracts ── contract_clauses
            │             ├─ documents
            │             └─ tax_profiles
            ├─ integrations ─┬─ integration_credentials
            │                ├─ integration_syncs ── raw_records
            │                └─ webhook_events
            ├─ ingestions ── staging_records
            ├─ transactions ── payment_fees
            ├─ bank_statements ── financial_movements
            ├─ reconciliations ── reconciliation_items
            ├─ audits ─┬─ audit_findings ── audit_evidences
            │          └─ disputes ── dispute_events
            ├─ leakage_findings
            └─ reports · activity_logs
```

---

## 3. Identidade e acesso

**`instance_settings`** — `key`, `value JSONB`, `updated_by`, `updated_at`.
Configuração da instância (dados da LF, parâmetros operacionais, tolerâncias padrão). Chave-valor, não é raiz de isolamento.

**`instance_credentials`** — `id`, `key`, `encrypted_value BYTEA`, `key_version`, `fingerprint CHAR(12)`, `expires_at`, `created_by`, `created_at`, `revoked_at`, `revoked_by`, `revoke_reason`.
Cofre das chaves das dependências externas da instância (`ai.api_key`, `mail.api_key`, `metrics.token`), cifradas em AES-256-GCM pela mesma `HERMES_ENCRYPTION_KEY` das integrações. Uma credencial ativa por chave (índice parcial `WHERE revoked_at IS NULL`); rotacionar revoga a ativa apagando o segredo da linha revogada e insere outra, de modo que o histórico fica sem segredo algum (`CHECK ((revoked_at IS NULL) = (encrypted_value IS NOT NULL))`). Como `instance_settings`, é tabela global da instância e **não tem RLS**: não há coluna de cliente para a política filtrar, e a proteção é a permissão `credentials.read` / `credentials.write` exigida na rota, somada ao fato de o segredo nunca sair do backend. O cofre vence a variável de ambiente correspondente sempre que houver credencial ativa e não vencida.

**`users`** — `id`, `email` (único na instância), `full_name`, `password_hash`, `mfa_enabled`, `mfa_secret_encrypted`, `status` (`active` | `invited` | `suspended` | `disabled`), `last_login_at`, `failed_login_count`, `locked_until`, timestamps, `deleted_at`.

**`roles`** — `id`, `key`, `name`, `description`, `is_system BOOLEAN`.
Papéis iniciais: `owner`, `admin`, `analyst`, `auditor`, `viewer`, `client_portal`.

**`permissions`** — `id`, `key` (`clients.read`, `reconciliation.approve`, `disputes.authorize`...), `module`, `description`.
**`role_permissions`** — `role_id`, `permission_id`. **`user_roles`** — `user_id`, `role_id`, `scope_client_id NULL` (permite restringir um analista a uma carteira).

**`sessions`** — `id`, `user_id`, `refresh_token_hash`, `ip`, `user_agent`, `expires_at`, `revoked_at`.

---

## 4. Cadastro

**`clients`** — `id`, `legal_name`, `trade_name`, `tax_id` (CNPJ, único na instância), `status`, `onboarded_at`, `contacts JSONB`, `notes`, timestamps, `deleted_at`.

**`companies`** — `id`, `client_id`, `legal_name`, `trade_name`, `tax_id`, `tax_regime` (`simples_nacional` | `lucro_presumido` | `lucro_real` | `undefined`), `main_activity_cnae`, `address JSONB`, `status`.
`tax_regime` nasce `undefined` — a Seção 13 proíbe presumir enquadramento.

**`financial_accounts`** — `id`, `client_id`, `company_id`, `kind` (`bank_account` | `payment_gateway` | `acquirer` | `wallet` | `internal`), `institution_name`, `institution_code`, `branch`, `account_number_masked`, `account_number_encrypted`, `currency`, `opening_balance`, `status`, `integration_id NULL`.
Número de conta **sempre** cifrado em repouso; a UI lê apenas o campo mascarado.

---

## 5. Integrações

**`integrations`** — `id`, `client_id`, `company_id NULL`, `provider_key` (`contaazul`, `asaas`, `stripe`, `mercadopago`, `pagarme`, `pluggy`, `belvo`, `openfinance`...), `display_name`, `status`, `capabilities JSONB`, `last_sync_at`, `next_sync_at`, `sync_interval_seconds`, `record_count`, `error_count`, `last_error`, `connected_by`, `connected_at`, `revoked_at`.

`status` ∈ `available` | `not_configured` | `awaiting_auth` | `connecting` | `connected` | `syncing` | `connection_error` | `auth_expired` | `disconnected` | `suspended` — exatamente os dez estados da Seção 6.
**`connected` só pode ser gravado por um `TestConnection()` bem-sucedido** (restrição de aplicação, auditada em `activity_logs`).

**`integration_credentials`** — `id`, `integration_id`, `auth_type` (`oauth2` | `api_key` | `basic` | `certificate`), `encrypted_payload BYTEA`, `key_version`, `scopes TEXT[]`, `expires_at`, `refresh_expires_at`, `rotated_at`.
Cifrado com AES-256-GCM, chave envelopada. **Nunca sai do backend, nunca entra em log** (ver SECURITY.md).

**`integration_syncs`** — `id`, `client_id`, `integration_id`, `sync_type` (`full` | `incremental` | `webhook` | `manual`), `status` (`queued` | `running` | `succeeded` | `partial` | `failed`), `started_at`, `finished_at`, `cursor_from`, `cursor_to`, `records_fetched`, `records_normalized`, `records_rejected`, `error JSONB`, `idempotency_key`.

**`webhook_events`** — `id`, `client_id`, `integration_id`, `provider_event_id`, `event_type`, `signature_valid BOOLEAN`, `payload JSONB`, `received_at`, `processed_at`, `status`.
`UNIQUE (integration_id, provider_event_id)` garante entrega idempotente.

**`raw_records`** — `id`, `client_id`, `source_kind` (`integration` | `file`), `integration_sync_id NULL`, `ingestion_id NULL`, `provider_key`, `record_type`, `external_id`, `payload JSONB NOT NULL`, `payload_hash`, `fetched_at`.
**Imutável.** É a prova documental de que nenhum dado foi inventado.

---

## 6. Ingestão de arquivos

**`ingestions`** — `id`, `client_id`, `company_id`, `uploaded_by`, `file_name`, `file_size`, `mime_type`, `storage_key`, `checksum_sha256`, `detected_format` (`ofx` | `csv` | `xlsx` | `xls` | `pdf` | `unknown`), `status` (`uploaded` | `parsing` | `awaiting_mapping` | `validating` | `staged` | `imported` | `rejected` | `failed`), `column_mapping JSONB`, `row_count`, `duplicate_count`, `error_count`, `ocr_applied BOOLEAN`, `ocr_confidence NUMERIC(5,4)`, `imported_at`, `reprocessed_from_id NULL`.
`UNIQUE (client_id, checksum_sha256)` detecta reimportação do mesmo arquivo.

**`staging_records`** — `id`, `client_id`, `ingestion_id`, `row_number`, `raw_payload JSONB`, `normalized JSONB`, `validation_status` (`valid` | `warning` | `invalid` | `duplicate`), `validation_errors JSONB`, `duplicate_of_transaction_id NULL`, `promoted_transaction_id NULL`.
**Nenhum arquivo contamina a base oficial sem passar por aqui** (Seção 8). A promoção de staging para o núcleo é transação única e registrada.

---

## 7. Núcleo financeiro

**`transactions`** — a espinha dorsal.

| Coluna | Tipo | Nota |
|---|---|---|
| `id` | UUID | |
| `client_id`, `company_id` | UUID | RLS |
| `financial_account_id` | UUID NULL | |
| `source_kind` | TEXT | `integration` \| `file` \| `manual` |
| `source_system` | TEXT NOT NULL | provedor ou nome do arquivo |
| `source_record_id` | TEXT NOT NULL | id externo |
| `raw_record_id` | UUID NOT NULL | ponte para a prova bruta |
| `ingestion_id` / `integration_sync_id` | UUID NULL | |
| `direction` | TEXT | `inflow` \| `outflow` |
| `kind` | TEXT | `sale` \| `charge` \| `payment` \| `refund` \| `chargeback` \| `transfer` \| `fee` \| `tax` \| `advance` \| `settlement` \| `adjustment` \| `other` |
| `gross_amount` / `net_amount` | NUMERIC(20,6) | obrigatórios |
| `fee_amount` / `tax_amount` / `discount_amount` | NUMERIC(20,6) | padrão 0 |
| `currency` | CHAR(3) | |
| `occurred_at` | TIMESTAMPTZ | fato gerador |
| `settled_at` | TIMESTAMPTZ NULL | liquidação |
| `competence_date` | DATE | competência contábil |
| `counterparty_name` / `counterparty_tax_id` | TEXT NULL | `tax_id` só quando autorizado |
| `description` | TEXT | |
| `installment_number` / `installment_total` | INT NULL | |
| `external_reference` | TEXT NULL | |
| `status` | TEXT | `pending` \| `settled` \| `canceled` \| `refunded` \| `disputed` |
| `reconciliation_status` | TEXT | ver Seção 9 da spec |
| `metadata` | JSONB | |
| `idempotency_key` | TEXT NOT NULL | |

Índices: `UNIQUE (client_id, source_system, source_record_id)`; `UNIQUE (client_id, idempotency_key)`; `(client_id, occurred_at DESC)`; `(client_id, reconciliation_status)`; `(client_id, company_id, competence_date)`; GIN em `metadata`.
Particionamento por `RANGE (occurred_at)` em partições mensais quando o volume justificar (R-10).

**`payment_fees`** — `id`, `client_id`, `transaction_id`, `fee_type` (`mdr` | `anticipation` | `installment` | `bank_tariff` | `gateway` | `processing` | `interest` | `penalty` | `other`), `charged_amount`, `charged_rate NUMERIC(12,8)`, `expected_amount NULL`, `expected_rate NULL`, `expected_source` (`contract` | `fee_table` | `provider_doc` | `none`), `difference_amount NULL`, `currency`, `provider_key`, `raw_record_id`.
`expected_*` nulo significa "sem base documental localizada" — nunca zero, nunca estimado em silêncio.

**`bank_statements`** — `id`, `client_id`, `financial_account_id`, `period_start`, `period_end`, `opening_balance`, `closing_balance`, `source_kind`, `ingestion_id NULL`, `integration_sync_id NULL`, `checksum`, `status`.

**`financial_movements`** — linha canônica do extrato: `id`, `client_id`, `bank_statement_id NULL`, `financial_account_id`, `transaction_id NULL`, `direction`, `amount`, `currency`, `balance_after NULL`, `occurred_at`, `description`, `document_number`, `raw_record_id`, `idempotency_key`.
Separada de `transactions` porque um lançamento bancário nem sempre corresponde a uma transação de negócio — e a correspondência é justamente o trabalho do motor de conciliação.

---

## 8. Conciliação

**`reconciliations`** — `id`, `client_id`, `company_id`, `period_start`, `period_end`, `scope JSONB`, `engine_version`, `ruleset_version`, `input_hash`, `status` (`queued` | `running` | `completed` | `failed`), `matched_count`, `divergent_count`, `unmatched_count`, `duplicate_count`, `requires_review_count`, `started_at`, `finished_at`, `executed_by`.
`engine_version` + `ruleset_version` + `input_hash` tornam toda análise reproduzível (Princípio 10).

**`reconciliation_items`** — `id`, `client_id`, `reconciliation_id`, `primary_transaction_id`, `matched_transaction_id NULL`, `matched_movement_id NULL`, `match_type` (`exact` | `approximate` | `manual` | `none`), `confidence NUMERIC(5,4)`, `matched_criteria TEXT[]`, `amount_difference NUMERIC(20,6)`, `date_difference_days INT`, `status` (`auto_reconciled` | `reconciled_with_remarks` | `divergent` | `duplicate` | `unmatched` | `awaiting_review` | `critical_inconsistency`), `justification TEXT`, `reviewed_by NULL`, `reviewed_at NULL`, `review_notes`.
`CHECK`: `match_type <> 'none'` exige `confidence` não-nulo; `status = 'auto_reconciled'` exige `confidence >= limiar` definido em BUSINESS_RULES.md. **Registro ambíguo nunca é associado automaticamente.**

---

## 9. Auditoria, evidências e contestações

**`audits`** — `id`, `client_id`, `company_id`, `code` (sequencial legível), `category`, `scope JSONB`, `period_start`, `period_end`, `status` (`draft` | `running` | `in_review` | `validated` | `approved` | `rejected` | `closed`), `analyzed_amount`, `expected_amount`, `charged_amount`, `difference_amount`, `priority`, `owner_user_id`, `due_date`, `engine_version`, `ruleset_version`, timestamps.

**`audit_findings`** — o coração do motor. Reproduz os 12 campos exigidos pela Seção 10:
`id`, `client_id`, `audit_id`, `transaction_id NULL`, `payment_fee_id NULL`, `expected_value`, `charged_value`, `difference_value`, `currency`, `origin`, `rule_key`, `rule_version`, `reference_document_id NULL`, `data_source`, `confidence NUMERIC(5,4)`, `financial_impact`, `rationale TEXT`, `limitations TEXT`, `requires_validation BOOLEAN`, `classification`, `status`, `reviewed_by`, `reviewed_at`.

`classification` ∈ `regular` | `divergence_identified` | `possibly_undue` | `duplicated` | `above_contracted_rate` | `no_documentary_basis_found` | `possible_tax_inconsistency` | `requires_specialist_review` | `irregular_confirmed`.
**`irregular_confirmed` exige `reviewed_by` não-nulo e ao menos uma evidência** — restrição de banco e de aplicação.

**`audit_evidences`** — `id`, `client_id`, `audit_finding_id`, `evidence_type` (`contract_clause` | `fee_table` | `statement_line` | `invoice` | `receipt` | `provider_doc` | `legal_rule` | `calculation` | `external_file`), `document_id NULL`, `contract_clause_id NULL`, `tax_rule_id NULL`, `transaction_id NULL`, `excerpt TEXT`, `page_number NULL`, `location JSONB`, `hash`, `added_by`, `added_at`.

**`disputes`** — `id`, `client_id`, `audit_id`, `client_id`, `counterparty` (instituição/provedor), `claimed_amount`, `currency`, `status` (`draft` | `internal_review` | `awaiting_authorization` | `authorized` | `submitted` | `in_progress` | `partially_recovered` | `recovered` | `rejected` | `closed`), `authorized_by NULL`, `authorized_at NULL`, `submitted_at NULL`, `channel` (`manual` | `integration`), `recovered_amount` (padrão 0), `recovered_at NULL`, `deadline`, `owner_user_id`.
**`submitted_at` só pode ser preenchido se `authorized_by` existir** — nenhuma contestação sai sem autorização (Seção 16).

**`dispute_events`** — histórico append-only: `id`, `dispute_id`, `event_type`, `payload JSONB`, `actor_user_id NULL`, `occurred_at`.

**`leakage_findings`** — `id`, `client_id`, `company_id`, `detector_key` (`sale_without_receipt`, `partial_receipt`, `excess_fee`, `duplicate_charge`, `missing_refund`, `unidentified_payment`, `withheld_amount`, `settlement_divergence`, `inconsistent_advance`, `recurring_tariff`, `unclassified_expense`, `charge_after_termination`, `unregistered_revenue`), `detector_version`, `transaction_ids UUID[]`, `stage` (`identified` | `estimated` | `under_analysis` | `validated` | `disputed` | `recovered` | `dismissed`), `amount`, `currency`, `confidence`, `rationale`, `audit_id NULL`, `detected_at`.
`stage` é **exclusivo**: um achado ocupa um único estágio por vez, e os relatórios somam por estágio. É assim que a Seção 11 evita dupla contagem.

---

## 10. Contratos e documentos

**`documents`** — `id`, `client_id`, `company_id NULL`, `doc_type` (`contract` | `amendment` | `termination` | `invoice` | `receipt` | `bank_doc` | `fee_table` | `tax_doc` | `other`), `title`, `storage_key`, `mime_type`, `file_size`, `checksum_sha256`, `page_count`, `ocr_status`, `ocr_text TEXT NULL`, `uploaded_by`, `issued_at NULL`, `retention_until NULL`, `deleted_at`.
**O original nunca é alterado.** Texto extraído e metadados vivem em colunas separadas.

**`contracts`** — `id`, `client_id`, `company_id`, `document_id`, `counterparty_name`, `counterparty_tax_id`, `contract_type`, `signed_at`, `effective_from`, `effective_to NULL`, `renewal_rule`, `termination_rule`, `status` (`active` | `terminated` | `expired` | `suspended`), `parent_contract_id NULL` (aditivos), `version INT`.

**`contract_clauses`** — `id`, `client_id`, `contract_id`, `clause_key` (`fee_rate`, `interest`, `penalty`, `deadline`, `adjustment`, `termination_fee`, `obligation`...), `label`, `extracted_value NUMERIC(20,6) NULL`, `extracted_rate NUMERIC(12,8) NULL`, `unit`, `text_excerpt TEXT`, `page_number NULL`, `location JSONB`, `extraction_method` (`manual` | `parser` | `ai_assisted`), `confidence NUMERIC(5,4)`, `validated_by NULL`, `validated_at NULL`.
Cláusula com `extraction_method = 'ai_assisted'` e sem `validated_by` **não pode fundamentar classificação definitiva** de irregularidade.

**`contract_clause_history`** — versionamento append-only de cada alteração de cláusula.

---

## 11. Inteligência tributária

**`tax_profiles`** — `id`, `client_id`, `company_id`, `regime`, `effective_from`, `effective_to NULL`, `iss_municipality`, `icms_state`, `withholding_rules JSONB`, `declared_by`, `source_document_id NULL`.
Cada empresa tem perfil próprio; nada é presumido.

**`tax_rules`** — `id`, `rule_key`, `title`, `scope` (`federal` | `state` | `municipal`), `scope_code` (UF ou código IBGE), `tax_type` (`iss` | `icms` | `pis` | `cofins` | `irpj` | `csll` | `inss` | `simples` | `other`), `source` (`receita_federal` | `planalto` | `dou` | `sped` | `state_portal` | `city_portal` | `bacen`), `official_url`, `published_at`, `valid_from`, `valid_to NULL`, `rate NUMERIC(12,8) NULL`, `rule_payload JSONB`, `previous_rule_id NULL`, `current_version INT`, `verified_at`, `verification_status` (`unverified` | `verified` | `superseded` | `disputed`), `verified_by`.
Cobre os doze campos exigidos pela Seção 13. **Nenhuma regra é aplicada sem comparar `valid_from`/`valid_to` com a data do fato gerador.**

**`tax_rule_history`** — diffs entre versões, com data e responsável.
**`tax_updates`** — `id`, `tax_rule_id`, `change_type`, `detected_at`, `summary`, `impact_assessment`, `affected_company_ids UUID[]`, `notification_sent_at`, `reviewed_by`.

---

## 12. Operação

**`reports`** — `id`, `client_id NULL`, `report_type`, `format` (`pdf` | `xlsx` | `csv`), `parameters JSONB`, `filters JSONB`, `sources JSONB`, `methodology TEXT`, `limitations TEXT`, `period_start`, `period_end`, `status`, `storage_key NULL`, `generated_by`, `generated_at`, `expires_at`.
Os campos `sources`, `methodology` e `limitations` são obrigatórios por exigência da Seção 18.

**`tasks`** — espelho durável das filas Redis: `id`, `client_id NULL`, `queue`, `task_type`, `payload JSONB`, `status` (`queued` | `running` | `succeeded` | `failed` | `dead_letter`), `attempts`, `max_attempts`, `last_error`, `scheduled_for`, `started_at`, `finished_at`, `idempotency_key`, `lock_token`, `assigned_to_user_id NULL` (tarefas humanas), `due_date NULL`, `priority`.

**`notifications`** — `id`, `client_id NULL`, `user_id NULL`, `kind`, `severity` (`info` | `warning` | `critical`), `title`, `body`, `link`, `entity_type`, `entity_id`, `read_at`, `created_at`.

**`activity_logs`** — trilha de auditoria append-only: `id`, `client_id NULL`, `actor_user_id NULL`, `actor_type` (`user` | `system` | `worker` | `integration` | `ai`), `action`, `entity_type`, `entity_id`, `before JSONB NULL`, `after JSONB NULL`, `ip`, `user_agent`, `request_id`, `occurred_at`.
Sem `UPDATE` nem `DELETE` — privilégio revogado no papel da aplicação.

---

## 13. Row Level Security

Toda tabela com `client_id` recebe:

```sql
ALTER TABLE <t> ENABLE ROW LEVEL SECURITY;

CREATE POLICY client_isolation ON <t>
  USING (
    current_setting('app.client_scope', true) = 'all'
    OR client_id::text = ANY (string_to_array(current_setting('app.client_scope', true), ','))
  );
```

A aplicação executa, no início de cada transação autenticada:

```sql
SET LOCAL app.client_scope = 'all';
SET LOCAL app.user_id = '<uuid>';
```

`app.client_scope` recebe `all` para usuários sem restrição de carteira, ou a lista de `client_id` derivada de `user_roles.scope_client_id` para papéis de escopo restrito. Um `WHERE` esquecido no repositório deixa de ser vazamento entre clientes: a consulta retorna zero linhas.

Em `activity_logs`, `tasks` e `notifications`, onde `client_id` é nulável, a política admite `client_id IS NULL` apenas para usuários sem restrição de carteira.

Testes de isolamento são obrigatórios e bloqueantes na suíte (Seção 24).

---

## 14. Migrações

`golang-migrate`, arquivos `NNNN_descricao.up.sql` / `.down.sql` em `db/migrations/`, numeração sequencial, imutáveis após merge. Nenhuma migração destrutiva em produção sem backup verificado e aprovação explícita (Seção 22). `readyz` verifica se a versão aplicada corresponde à esperada pelo binário.

---

## 15. Índices prioritários

```
transactions           (client_id, occurred_at DESC)
transactions           (client_id, reconciliation_status) WHERE deleted_at IS NULL
transactions           UNIQUE (client_id, source_system, source_record_id)
financial_movements    (client_id, financial_account_id, occurred_at DESC)
payment_fees           (client_id, transaction_id)
reconciliation_items   (client_id, reconciliation_id, status)
audit_findings         (client_id, audit_id, classification)
leakage_findings       (client_id, stage)
documents              (client_id, doc_type)
tax_rules              (tax_type, scope, scope_code, valid_from DESC)
activity_logs          (entity_type, entity_id, occurred_at DESC)
tasks                  (queue, status, scheduled_for)
users                  UNIQUE (lower(email)) WHERE deleted_at IS NULL
raw_records            (client_id, provider_key, external_id)
```

---

## Adendo da Fase 4 · o que as migrações 0009–0014 implementam

As migrações são a referência; onde este documento divergir delas, valem as migrações.

- **Valores desconhecidos são NULL**: em `transactions`, `net_amount`, `fee_amount`, `tax_amount` e `discount_amount` são anuláveis (a §7 dizia "padrão 0"). Valores são magnitudes ≥ 0 com `direction` (`inflow`/`outflow`); `balance_after` tem sinal.
- **Chaves compostas** `(id, client_id)` nas referências entre tabelas do núcleo, para o isolamento valer também nas FKs.
- **`raw_records`** é imutável: gatilho `forbid_mutation` e ausência de UPDATE/DELETE para `hermes_app`, que tem apenas MAINTAIN (0013) para poder rodar ANALYZE.
- **`ingestions`**: `target` (`bank_statement`, `transactions`), estados `uploaded`, `parsing`, `awaiting_mapping`, `validating`, `staged`, `imported`, `rejected`, `failed`, `discarded`; índice único parcial por `(client_id, checksum_sha256)` entre as ingestões ativas.
- **`staging_records`**: `validation_status` (`pending`, `valid`, `warning`, `invalid`, `duplicate`), identidade idempotente e ponteiros para o registro promovido.
- **Identidade de linha**: `source_system = file:<conta ou empresa>`, `source_record_id = id:<id externo>` ou `h:<hash do conteúdo>#<ordinal>`, `idempotency_key = sha256(source_system + "\n" + source_record_id)`.
- **`reports`** também é o histórico de exportações, com instantâneo do escopo de quem gerou.
- **0014**: `financial_movements.source_sequence` e `transactions.source_sequence` (posição no arquivo, com sinal conforme a ordem do extrato) e `bank_statements.entry_order` (`ascending`, `descending` ou NULL quando não comprovada).

---

## Adendo da Fase 9 · camada de IA (migrações 0025–0026)

As migrações são a referência; onde este documento divergir delas, valem as migrações.

**`ai_consents`** — `id`, `client_id`, `purpose`, `term_version`, `term_text`, `evidence_note`, `granted_by`, `granted_at`, `revoked_by`, `revoked_at`, `revoke_reason`.
`purpose` ∈ `document_interpretation` | `transaction_classification` | `anomaly_detection` | `reconciliation_suggestion` | `audit_summary` | `evidence_organization` | `dispute_grounds_draft` | `report_assistance`.
Índice único de consentimento vigente por `(client_id, purpose)`. `term_text` guarda o texto **efetivamente aceito**, não o vigente, para que uma troca de versão do termo não reescreva o que o cliente consentiu. Gatilho impede reescrever o termo e impede desfazer revogação; a revogação exige autor e motivo não vazio (BR-106).

**`ai_runs`** — `id`, `client_id`, `purpose`, `entity_type`, `entity_id`, `params`, `status`, `consent_id`, `provider`, `model`, `prompt_version`, `request_payload`, `response_payload`, `provider_request_id`, `stop_reason`, `provider_calls`, `input_tokens`, `output_tokens`, `estimated_cost_usd`, `failure_code`, `failure_reason`, `requested_by`, `requested_at`, `started_at`, `finished_at`, `updated_at`.
FK composta para `ai_consents` — **não existe execução sem consentimento apontado**. `request_payload` guarda o corpo que de fato saiu (já minimizado, nunca credencial). O estado `blocked` significa que o consentimento não estava vigente no momento do envio e **nada foi enviado**.

**`ai_proposals`** — `id`, `client_id`, `run_id`, `purpose`, `entity_type`, `entity_id`, `status`, `output`, `model`, `prompt_version`, `input_tokens`, `output_tokens`, `estimated_cost_usd`, `requested_by`, `decided_by`, `decided_at`, `decision_justification`, `forwarded`, `created_at`.
Nasce `proposed`. CHECK torna impossível status decidido sem autor, data e justificativa não vazia; gatilho bloqueia redecidir. O CHECK de conteúdo exige origem, evidências, critérios, confiança e limitações não vazios (BR-102) — o banco recusa proposta malformada mesmo inserida por fora da aplicação.

### Papel de banco `hermes_ai` (migração 0026)

A proibição de escrita em tabela financeira (BR-101) é **privilégio de banco, não regra de aplicação**. O papel `hermes_ai`:

- recebe `SELECT` **por coluna** nas tabelas de contexto — identificadores de contraparte, números de conta e metadados brutos ficam de fora da concessão;
- recebe escrita **apenas** em `ai_runs`, `ai_proposals` e `activity_logs`;
- é assumido com `SET LOCAL ROLE` **dentro** da transação já escopada, de modo que a RLS por `client_id` continua valendo;
- não herda os `DEFAULT PRIVILEGES` da migração 0001, que alcançam só `hermes_app`: tabela nova nunca fica legível para a IA por omissão.

A 0026 também **revoga** de `hermes_app` o `INSERT` em `ai_proposals` e o `UPDATE` em `ai_runs`: uma proposta só pode nascer da camada de IA.

---

## Adendo de 23/12/2026 · documentos legais, cookies e rotação de chave

Migrações `0030` e `0031`. Todas as tabelas abaixo são **de instância**: não têm `client_id`,
não têm RLS, e estão declaradas na lista fechada `instanceTables` do teste de catálogo de RLS.

### Documentos legais e aceite (migração 0030)

**`legal_documents`** — `id`, `kind`, `version`, `title`, `summary`, `body`, `content_sha256`,
`requires_acceptance`, `effective_from`, `published_at`, `published_by`, `retired_at`,
`counsel_reviewed_at`, `counsel_reviewed_by`.
`kind` ∈ `terms_of_use` | `privacy_policy` | `cookie_policy`. `version` segue `AAAA-MM-DD[.N]`, com mês
e dia validados por restrição — `2027-13-01` é recusado.

O ponto central: **`content_sha256` nunca é informado pela aplicação.** Um gatilho `BEFORE INSERT`
calcula `encode(sha256(convert_to(body,'UTF8')),'hex')` a partir do próprio corpo. É impossível gravar
um documento cujo hash não corresponda ao texto. Outro gatilho recusa `DELETE` e recusa alterar
`kind`, `version`, `body`, `content_sha256`, `effective_from` e `requires_acceptance` de uma versão já
publicada: mudar texto significa **publicar versão nova**. Índice único parcial garante uma versão
vigente por tipo.

`counsel_reviewed_at` nulo significa que o texto ainda não passou por revisão jurídica. Os três textos
iniciais nascem nulos de propósito: são minuta operacional, não parecer.

**`legal_acceptances`** — `id`, `user_id`, `document_id`, `kind`, `version`, `content_sha256`,
`context`, `accepted_at`, `ip`, `user_agent`, `request_id`.
Append-only: gatilho `forbid_mutation` em `UPDATE` e `DELETE`, e `UPDATE`/`DELETE` revogados de
`hermes_app`. Único por `(user_id, document_id)`, o que torna o aceite idempotente sem `UPDATE`.
Guarda o **hash do texto aceito**, não apenas a versão: o aceite é verificável contra o documento, e o
serviço recusa aceite cujo hash não seja o vigente (`ErrContentMismatch`).

**`cookie_consents`** — `id`, `visitor_id`, `user_id`, `policy_id`, `policy_version`, `decision`,
`necessary`, `preferences`, `recorded_at`, `superseded_at`, `ip`, `user_agent`, `request_id`.
`decision` ∈ `accepted_all` | `rejected_optional` | `custom` | `withdrawn`, com restrições cruzadas que
impedem combinação incoerente (aceitar tudo com preferências desligadas, por exemplo).
`CHECK (necessary)` mantém a categoria necessária sempre verdadeira: cookie estritamente necessário
não é objeto de escolha, e a política declara isso em vez de oferecer uma opção que não existe.
Trilha append-only — mudar de ideia grava linha nova e aposenta a anterior; o gatilho recusa `DELETE`,
recusa alterar qualquer campo que não seja `superseded_at`/`user_id`, e recusa tocar linha já
aposentada. Índice único parcial garante um consentimento vigente por `visitor_id`.

### Rotação da chave de criptografia (migração 0031)

`financial_accounts` ganhou **`account_number_key_version`**, que faltava: sem ela não havia como saber
qual chave abre a coluna, e a rotação era impossível sem perder o número da conta.

Nenhuma tabela guarda conteúdo de arquivo. O acervo de originais vive fora do banco — no volume ou no
bucket — e o banco guarda apenas a chave endereçada por conteúdo.

**`encryption_key_rotations`** — `id`, `from_version`, `to_version`, `status`, `started_at`,
`finished_at`, `counts`, `actor`, `failure`.
Trilha append-only das rotações. Restrições amarram o estado: `running` exige `finished_at` nulo,
`failed` exige motivo preenchido, e `to_version` tem de ser maior que `from_version`. Índice único
parcial permite **uma única rotação em andamento** por vez. O gatilho recusa `DELETE` e só deixa
preencher `status`, `finished_at`, `counts` e `failure`.

## Adendo de 27/12/2026 · registro de e-mail transacional (migração 0032)

Migração `0032`. A camada de e-mail de ADR-019 precisa responder três perguntas depois do fato:
o e-mail saiu, para quem, e se não saiu, por quê.

### `email_messages`

| Coluna | Para quê |
|---|---|
| `client_id`, `user_id` | Escopo e destinatário. Os dois aceitam nulo: e-mail de conta não pertence a cliente nenhum |
| `template` | Chave do modelo no catálogo (`account.welcome`, `ingestion.failed`, …) |
| `recipient`, `recipient_name`, `subject` | O que foi endereçado, em minúsculas no endereço |
| `status` | `queued`, `sent`, `failed` ou `suppressed` |
| `provider`, `provider_id` | Provedor e o identificador que ele devolveu, que é o que permite rastrear a entrega do lado dele |
| `failure_type`, `failure_detail` | Classificação e detalhe da recusa, com a chave da API removida do texto |
| `attempts` | Quantas vezes o worker tentou |
| `entity_type`, `entity_id` | O fato que originou o e-mail |
| `idempotency_key` | Índice **único**. Derivada de modelo, destinatário e entidade: repetir o job não manda duas vezes |

**O corpo não é gravado.** Ele é reproduzível pelo modelo mais a entidade, e gravá-lo espalharia dado
financeiro por mais uma tabela sem necessidade probatória.

RLS no mesmo desenho de `notifications`: o destinatário vê o próprio e-mail; linha sem `client_id` só
aparece para escopo irrestrito; o resto segue `app_client_scope_allows(client_id)`.

### `users.email_opt_out`

Marca booleana, falsa por padrão. Desliga o e-mail **operacional** daquela pessoa. Os modelos marcados
como de segurança da conta ignoram a marca por decisão registrada em ADR-019: trocar a senha de alguém
precisa avisar essa pessoa, mesmo que ela tenha dispensado os demais e-mails.
