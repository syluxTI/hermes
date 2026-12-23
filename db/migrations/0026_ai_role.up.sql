-- Papel de banco da camada de IA (BR-101): a IA não tem permissão de escrita em tabela financeira,
-- e isso é imposto pelo PostgreSQL, não só pelo código.
--
-- hermes_ai não faz login. O serviço de IA assume o papel dentro da transação já escopada
-- (SET LOCAL ROLE hermes_ai), de modo que a RLS por cliente continua valendo e os privilégios passam
-- a ser só os abaixo: leitura do contexto mínimo e escrita apenas em ai_runs, ai_proposals e na trilha.
-- Os privilégios padrão de 0001 valem só para hermes_app: tabela nova nunca fica visível para a IA
-- sem uma concessão explícita.

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'hermes_ai') THEN
        CREATE ROLE hermes_ai NOLOGIN;
    END IF;
END
$$;

-- A aplicação pode assumir o papel, mas não herda os privilégios dele: o que é da camada de IA
-- (gravar proposta, encerrar análise) só acontece com o papel assumido.
DO $$
BEGIN
    IF current_setting('server_version_num')::int >= 160000 THEN
        EXECUTE 'GRANT hermes_ai TO hermes_app WITH INHERIT FALSE, SET TRUE';
    ELSE
        EXECUTE 'GRANT hermes_ai TO hermes_app';
    END IF;
END
$$;

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM hermes_ai;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM hermes_ai;
GRANT USAGE ON SCHEMA public TO hermes_ai;

-- Leitura: só as colunas que alguma finalidade usa. Documento fiscal de contraparte, identificadores
-- externos, metadados brutos, registros brutos, contas e credenciais ficam fora.
GRANT SELECT (id, client_id, company_id, direction, kind, gross_amount, net_amount, fee_amount, tax_amount,
              discount_amount, currency, occurred_at, settled_at, competence_date, counterparty_name, description,
              installment_number, installment_total, status, reconciliation_status, deleted_at)
    ON transactions TO hermes_ai;
GRANT SELECT (id, client_id, company_id, transaction_id, direction, movement_type, amount, currency, occurred_at,
              description, counterparty_name)
    ON financial_movements TO hermes_ai;
GRANT SELECT (id, client_id, company_id, title, doc_type, current_version, purged_at) ON documents TO hermes_ai;
GRANT SELECT (id, client_id, document_id, version, text_status, page_count) ON document_versions TO hermes_ai;
GRANT SELECT (id, client_id, document_version_id, page_number, text, from_ocr) ON document_pages TO hermes_ai;
GRANT SELECT (id, client_id, document_version_id, page_number, excerpt, kind, unit, status) ON document_extractions TO hermes_ai;
GRANT SELECT (id, client_id, company_id, code, title, category, period_start, period_end, status, priority)
    ON audits TO hermes_ai;
GRANT SELECT (id, client_id, audit_id, transaction_id, fee_type, provider_key, occurred_on, base_amount, charged_rate,
              expected_rate, expected_value, charged_value, difference_value, currency, rule_key, rule_version,
              confidence, financial_impact, rationale, limitations, requires_validation, expected_source,
              engine_classification, classification, classification_origin, status, active)
    ON audit_findings TO hermes_ai;
GRANT SELECT (id, client_id, audit_finding_id, evidence_type, origin, document_id, document_version, page_number,
              excerpt, note, revoked_at)
    ON audit_evidences TO hermes_ai;
GRANT SELECT (id, client_id, audit_id, code, counterparty, grounds, claimed_amount, currency, status, deadline)
    ON disputes TO hermes_ai;
GRANT SELECT (id, client_id, dispute_id, audit_finding_id, claimed_amount, active) ON dispute_findings TO hermes_ai;

GRANT SELECT ON ai_consents TO hermes_ai;
GRANT SELECT, INSERT ON ai_proposals TO hermes_ai;
GRANT SELECT ON ai_runs TO hermes_ai;
GRANT UPDATE (status, request_payload, response_payload, provider_request_id, stop_reason, provider_calls,
              input_tokens, output_tokens, estimated_cost_usd, failure_code, failure_reason, started_at,
              finished_at, updated_at)
    ON ai_runs TO hermes_ai;
-- BR-105: a própria camada de IA grava a trilha de cada chamada, na mesma transação do desfecho.
GRANT INSERT ON activity_logs TO hermes_ai;

-- O desfecho de uma análise e o nascimento de uma proposta pertencem à camada de IA.
REVOKE UPDATE ON ai_runs FROM hermes_app;
REVOKE INSERT ON ai_proposals FROM hermes_app;
