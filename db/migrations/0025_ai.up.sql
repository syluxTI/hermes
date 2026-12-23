-- Inteligência artificial (Fase 9, BR-100 a BR-106).
--
-- ai_consents   consentimento por cliente e por finalidade (BR-106): quem registrou, quando, texto e versão
--               do termo; revogável, nunca apagado
-- ai_runs       cada análise solicitada: finalidade, entidade, corpo efetivamente enviado ao provedor,
--               modelo, versão do prompt, tokens, custo estimado e desfecho
-- ai_proposals  proposta revisável produzida por uma análise (BR-103): saída estruturada com os cinco
--               blocos obrigatórios (BR-102) e a decisão humana, com justificativa
--
-- Nenhuma destas tabelas é financeira, e a camada de IA só escreve nelas (o papel de banco próprio e
-- os privilégios estão na migração 0026).

INSERT INTO permissions (key, module, description) VALUES
    ('ai.read',    'ai', 'Visualizar propostas, histórico e uso da inteligência artificial'),
    ('ai.use',     'ai', 'Solicitar análise da inteligência artificial'),
    ('ai.review',  'ai', 'Aceitar ou rejeitar proposta da inteligência artificial'),
    ('ai.consent', 'ai', 'Registrar e revogar consentimento de envio de dados ao provedor de IA')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r JOIN permissions p ON p.key IN ('ai.read', 'ai.use', 'ai.review', 'ai.consent')
 WHERE r.key IN ('owner', 'admin')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r JOIN permissions p ON p.key IN ('ai.read', 'ai.use', 'ai.review')
 WHERE r.key IN ('analyst', 'auditor')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r JOIN permissions p ON p.key = 'ai.read'
 WHERE r.key = 'viewer'
ON CONFLICT DO NOTHING;

INSERT INTO instance_settings (key, value) VALUES
    ('ai.max_output_tokens', '16000'::jsonb),
    ('ai.request_timeout_seconds', '300'::jsonb),
    ('ai.monthly_token_budget', '2000000'::jsonb),
    ('ai.price_input_usd_per_mtok', '"2.00"'::jsonb),
    ('ai.price_output_usd_per_mtok', '"10.00"'::jsonb)
ON CONFLICT (key) DO NOTHING;

CREATE TABLE ai_consents (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id     UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    purpose       TEXT NOT NULL,
    term_version  TEXT NOT NULL,
    term_text     TEXT NOT NULL,
    -- Como o cliente manifestou o consentimento (contrato, e-mail, termo assinado): referência informada por quem registra.
    evidence_note TEXT NOT NULL,
    granted_by    UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    granted_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_by    UUID REFERENCES users(id) ON DELETE RESTRICT,
    revoked_at    TIMESTAMPTZ,
    revoke_reason TEXT,
    CONSTRAINT ai_consents_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT ai_consents_purpose_check
        CHECK (purpose IN ('document_interpretation', 'transaction_classification', 'anomaly_detection',
                           'reconciliation_suggestion', 'audit_summary', 'evidence_organization',
                           'dispute_grounds_draft', 'report_assistance')),
    CONSTRAINT ai_consents_term_check
        CHECK (length(btrim(term_version)) > 0 AND length(btrim(term_text)) > 0 AND length(btrim(evidence_note)) > 0),
    CONSTRAINT ai_consents_revoked_check
        CHECK ((revoked_at IS NULL AND revoked_by IS NULL AND revoke_reason IS NULL)
               OR (revoked_at IS NOT NULL AND revoked_by IS NOT NULL AND length(btrim(coalesce(revoke_reason, ''))) > 0))
);

-- No máximo um consentimento vigente por cliente e finalidade.
CREATE UNIQUE INDEX ai_consents_active_unique ON ai_consents (client_id, purpose) WHERE revoked_at IS NULL;
CREATE INDEX ai_consents_client_idx ON ai_consents (client_id, granted_at DESC, id DESC);

-- O termo aceito não é reescrito, e uma revogação não é desfeita: novo consentimento é novo registro.
CREATE OR REPLACE FUNCTION ai_consents_protect() RETURNS trigger AS $$
BEGIN
    IF NEW.client_id IS DISTINCT FROM OLD.client_id OR NEW.purpose IS DISTINCT FROM OLD.purpose
       OR NEW.term_version IS DISTINCT FROM OLD.term_version OR NEW.term_text IS DISTINCT FROM OLD.term_text
       OR NEW.evidence_note IS DISTINCT FROM OLD.evidence_note
       OR NEW.granted_by IS DISTINCT FROM OLD.granted_by OR NEW.granted_at IS DISTINCT FROM OLD.granted_at THEN
        RAISE EXCEPTION 'o registro de consentimento não pode ser alterado' USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.revoked_at IS NOT NULL THEN
        RAISE EXCEPTION 'consentimento revogado não pode ser alterado' USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER ai_consents_protect BEFORE UPDATE ON ai_consents
    FOR EACH ROW EXECUTE FUNCTION ai_consents_protect();

CREATE TABLE ai_runs (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id           UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    purpose             TEXT NOT NULL,
    entity_type         TEXT NOT NULL,
    entity_id           UUID NOT NULL,
    params              JSONB NOT NULL DEFAULT '{}'::jsonb,
    status              TEXT NOT NULL DEFAULT 'queued',
    consent_id          UUID NOT NULL,
    provider            TEXT NOT NULL,
    model               TEXT NOT NULL,
    prompt_version      TEXT NOT NULL,
    -- Corpo efetivamente enviado ao provedor (sem credencial) e resposta bruta recebida.
    request_payload     JSONB,
    response_payload    JSONB,
    provider_request_id TEXT,
    stop_reason         TEXT,
    provider_calls      INT NOT NULL DEFAULT 0,
    input_tokens        BIGINT,
    output_tokens       BIGINT,
    estimated_cost_usd  NUMERIC(20,6),
    failure_code        TEXT,
    failure_reason      TEXT,
    requested_by        UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    requested_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at          TIMESTAMPTZ,
    finished_at         TIMESTAMPTZ,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT ai_runs_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT ai_runs_consent_fk
        FOREIGN KEY (consent_id, client_id) REFERENCES ai_consents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT ai_runs_purpose_check
        CHECK (purpose IN ('document_interpretation', 'transaction_classification', 'anomaly_detection',
                           'reconciliation_suggestion', 'audit_summary', 'evidence_organization',
                           'dispute_grounds_draft', 'report_assistance')),
    CONSTRAINT ai_runs_entity_check
        CHECK (entity_type IN ('document', 'transaction', 'company', 'audit', 'dispute')),
    -- blocked: sem consentimento vigente no momento do envio (nada foi enviado);
    -- rejected: a resposta do provedor não cumpriu a estrutura obrigatória e foi descartada (BR-102).
    CONSTRAINT ai_runs_status_check
        CHECK (status IN ('queued', 'running', 'succeeded', 'rejected', 'blocked', 'failed')),
    CONSTRAINT ai_runs_finished_check
        CHECK (status IN ('queued', 'running') OR finished_at IS NOT NULL),
    CONSTRAINT ai_runs_failure_check
        CHECK (status NOT IN ('rejected', 'blocked', 'failed')
               OR (failure_code IS NOT NULL AND length(btrim(coalesce(failure_reason, ''))) > 0)),
    CONSTRAINT ai_runs_tokens_check
        CHECK ((input_tokens IS NULL OR input_tokens >= 0) AND (output_tokens IS NULL OR output_tokens >= 0)
               AND (estimated_cost_usd IS NULL OR estimated_cost_usd >= 0))
);

CREATE INDEX ai_runs_client_idx ON ai_runs (client_id, requested_at DESC, id DESC);
CREATE INDEX ai_runs_open_idx ON ai_runs (status, requested_at) WHERE status IN ('queued', 'running');
CREATE INDEX ai_runs_usage_idx ON ai_runs (client_id, requested_at);

CREATE TRIGGER ai_runs_set_updated_at BEFORE UPDATE ON ai_runs
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Uma análise encerrada é registro histórico: não volta a ser executada nem tem o desfecho reescrito.
CREATE OR REPLACE FUNCTION ai_runs_protect() RETURNS trigger AS $$
BEGIN
    IF OLD.status NOT IN ('queued', 'running') THEN
        RAISE EXCEPTION 'análise de IA encerrada não pode ser alterada' USING ERRCODE = 'restrict_violation';
    END IF;
    IF NEW.client_id IS DISTINCT FROM OLD.client_id OR NEW.purpose IS DISTINCT FROM OLD.purpose
       OR NEW.entity_type IS DISTINCT FROM OLD.entity_type OR NEW.entity_id IS DISTINCT FROM OLD.entity_id
       OR NEW.requested_by IS DISTINCT FROM OLD.requested_by OR NEW.consent_id IS DISTINCT FROM OLD.consent_id THEN
        RAISE EXCEPTION 'a identificação de uma análise de IA não pode ser alterada' USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER ai_runs_protect BEFORE UPDATE ON ai_runs
    FOR EACH ROW EXECUTE FUNCTION ai_runs_protect();

CREATE TABLE ai_proposals (
    id                     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id              UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    run_id                 UUID NOT NULL,
    purpose                TEXT NOT NULL,
    entity_type            TEXT NOT NULL,
    entity_id              UUID NOT NULL,
    status                 TEXT NOT NULL DEFAULT 'proposed',
    output                 JSONB NOT NULL,
    model                  TEXT NOT NULL,
    prompt_version         TEXT NOT NULL,
    input_tokens           BIGINT NOT NULL,
    output_tokens          BIGINT NOT NULL,
    estimated_cost_usd     NUMERIC(20,6),
    requested_by           UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    decided_by             UUID REFERENCES users(id) ON DELETE RESTRICT,
    decided_at             TIMESTAMPTZ,
    decision_justification TEXT,
    -- Encaminhamentos feitos na aceitação para filas de revisão humana de outros módulos.
    forwarded              JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT ai_proposals_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT ai_proposals_run_fk
        FOREIGN KEY (run_id, client_id) REFERENCES ai_runs (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT ai_proposals_run_unique UNIQUE (run_id),
    CONSTRAINT ai_proposals_status_check CHECK (status IN ('proposed', 'accepted', 'rejected')),
    -- BR-102: sem origem, evidências, critérios, confiança e limitações não existe proposta.
    CONSTRAINT ai_proposals_blocks_check
        CHECK (output ?& ARRAY['origin', 'evidence', 'criteria', 'confidence', 'limitations']
               AND jsonb_typeof(output->'evidence') = 'array' AND jsonb_array_length(output->'evidence') > 0
               AND jsonb_typeof(output->'criteria') = 'array' AND jsonb_array_length(output->'criteria') > 0
               AND jsonb_typeof(output->'limitations') = 'array' AND jsonb_array_length(output->'limitations') > 0
               AND jsonb_typeof(output->'origin') = 'object' AND jsonb_typeof(output->'confidence') = 'object'),
    -- BR-103: a decisão é sempre de uma pessoa, com justificativa.
    CONSTRAINT ai_proposals_decision_check
        CHECK ((status = 'proposed' AND decided_by IS NULL AND decided_at IS NULL AND decision_justification IS NULL)
               OR (status <> 'proposed' AND decided_by IS NOT NULL AND decided_at IS NOT NULL
                   AND length(btrim(coalesce(decision_justification, ''))) > 0))
);

CREATE INDEX ai_proposals_client_idx ON ai_proposals (client_id, created_at DESC, id DESC);
CREATE INDEX ai_proposals_status_idx ON ai_proposals (client_id, status, created_at DESC);
CREATE INDEX ai_proposals_entity_idx ON ai_proposals (client_id, entity_type, entity_id);

-- A saída do modelo é evidência: nunca é reescrita. A decisão humana é registrada uma única vez.
CREATE OR REPLACE FUNCTION ai_proposals_protect() RETURNS trigger AS $$
BEGIN
    IF NEW.output IS DISTINCT FROM OLD.output OR NEW.run_id IS DISTINCT FROM OLD.run_id
       OR NEW.client_id IS DISTINCT FROM OLD.client_id OR NEW.purpose IS DISTINCT FROM OLD.purpose
       OR NEW.entity_type IS DISTINCT FROM OLD.entity_type OR NEW.entity_id IS DISTINCT FROM OLD.entity_id
       OR NEW.model IS DISTINCT FROM OLD.model OR NEW.prompt_version IS DISTINCT FROM OLD.prompt_version
       OR NEW.input_tokens IS DISTINCT FROM OLD.input_tokens OR NEW.output_tokens IS DISTINCT FROM OLD.output_tokens
       OR NEW.estimated_cost_usd IS DISTINCT FROM OLD.estimated_cost_usd
       OR NEW.requested_by IS DISTINCT FROM OLD.requested_by OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION 'a saída de uma proposta de IA não pode ser alterada' USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.status <> 'proposed' THEN
        RAISE EXCEPTION 'proposta de IA já decidida não pode ser alterada' USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER ai_proposals_protect BEFORE UPDATE ON ai_proposals
    FOR EACH ROW EXECUTE FUNCTION ai_proposals_protect();

DO $$
DECLARE
    t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['ai_consents', 'ai_runs', 'ai_proposals']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY %I ON %I USING (app_client_scope_allows(client_id)) WITH CHECK (app_client_scope_allows(client_id))',
            t || '_scope', t);
        EXECUTE format('REVOKE DELETE, TRUNCATE ON %I FROM hermes_app', t);
    END LOOP;
END
$$;

REVOKE UPDATE ON ai_consents FROM hermes_app;
GRANT UPDATE (revoked_by, revoked_at, revoke_reason) ON ai_consents TO hermes_app;

-- A aplicação decide a proposta; a saída e a medição pertencem à camada de IA.
REVOKE UPDATE ON ai_proposals FROM hermes_app;
GRANT UPDATE (status, decided_by, decided_at, decision_justification, forwarded) ON ai_proposals TO hermes_app;
