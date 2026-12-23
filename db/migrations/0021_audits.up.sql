-- Auditoria por evidências (Fase 7).
--
-- audits                 auditoria: recorte, versão do motor e ruleset congelado, responsável, prazo, aprovação
-- audit_findings         achado, com os doze campos da Seção 10 e a classificação (nove valores)
-- audit_evidences        evidências anexadas ao achado; imutáveis, revogadas com motivo, nunca apagadas
-- audit_finding_history  histórico imutável de tudo o que aconteceu com o achado (BR-048)
--
-- Nada é apagado: um achado é encerrado (active = false, com motivo) e, quando for o caso, substituído
-- pelo de outra auditoria. Um fato financeiro tem no máximo um achado vigente.

INSERT INTO permissions (key, module, description) VALUES
    ('fees.read',    'fees',    'Visualizar análise de taxas e cobranças'),
    ('leakage.read', 'leakage', 'Visualizar vazamento de receita')
ON CONFLICT (key) DO NOTHING;

-- Os mesmos papéis que enxergam auditorias enxergam a análise de taxas e o vazamento.
INSERT INTO role_permissions (role_id, permission_id)
SELECT rp.role_id, p.id
  FROM role_permissions rp
  JOIN permissions a ON a.id = rp.permission_id AND a.key = 'audits.read'
 CROSS JOIN permissions p
 WHERE p.key IN ('fees.read', 'leakage.read')
ON CONFLICT DO NOTHING;

INSERT INTO instance_settings (key, value) VALUES
    ('audits.amount_tolerance', '"0.01"'::jsonb)
ON CONFLICT (key) DO NOTHING;

CREATE SEQUENCE audits_code_seq;

CREATE TABLE audits (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id        UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id       UUID,
    code             TEXT NOT NULL DEFAULT ('AUD-' || lpad(nextval('audits_code_seq')::text, 6, '0')),
    title            TEXT NOT NULL,
    category         TEXT NOT NULL,
    scope            JSONB NOT NULL DEFAULT '{}'::jsonb,
    period_start     DATE NOT NULL,
    period_end       DATE NOT NULL,
    status           TEXT NOT NULL DEFAULT 'draft',
    priority         TEXT NOT NULL DEFAULT 'normal',
    owner_user_id    UUID REFERENCES users(id) ON DELETE SET NULL,
    due_date         DATE,
    engine_version   TEXT NOT NULL,
    ruleset_version  TEXT NOT NULL,
    ruleset          JSONB NOT NULL,
    input_hash       CHAR(64),
    result_hash      CHAR(64),
    run_count        INT NOT NULL DEFAULT 0,
    last_run         JSONB,
    failure_reason   TEXT,
    queued_at        TIMESTAMPTZ,
    started_at       TIMESTAMPTZ,
    finished_at      TIMESTAMPTZ,
    approved_by      UUID REFERENCES users(id) ON DELETE RESTRICT,
    approved_at      TIMESTAMPTZ,
    approval_note    TEXT,
    rejected_by      UUID REFERENCES users(id) ON DELETE RESTRICT,
    rejected_at      TIMESTAMPTZ,
    rejection_reason TEXT,
    closed_by        UUID REFERENCES users(id) ON DELETE RESTRICT,
    closed_at        TIMESTAMPTZ,
    created_by       UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT audits_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audits_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT audits_code_unique UNIQUE (code),
    CONSTRAINT audits_title_check CHECK (length(btrim(title)) > 0),
    CONSTRAINT audits_category_check
        CHECK (category IN ('all', 'acquiring_fees', 'anticipation', 'bank_tariffs', 'interest_penalties', 'other_charges')),
    CONSTRAINT audits_status_check
        CHECK (status IN ('draft', 'queued', 'running', 'in_review', 'validated', 'approved', 'rejected', 'closed', 'failed')),
    CONSTRAINT audits_priority_check CHECK (priority IN ('low', 'normal', 'high', 'critical')),
    CONSTRAINT audits_period_check CHECK (period_start <= period_end),
    -- BR-015 / BR-047: toda execução registra a versão do motor e a das regras.
    CONSTRAINT audits_versions_check
        CHECK (length(btrim(engine_version)) > 0 AND length(btrim(ruleset_version)) > 0),
    CONSTRAINT audits_executed_check
        CHECK (status NOT IN ('in_review', 'validated', 'approved')
               OR (input_hash IS NOT NULL AND result_hash IS NOT NULL AND finished_at IS NOT NULL)),
    CONSTRAINT audits_approved_check
        CHECK (status <> 'approved' OR (approved_by IS NOT NULL AND approved_at IS NOT NULL)),
    CONSTRAINT audits_rejected_check
        CHECK (status <> 'rejected'
               OR (rejected_by IS NOT NULL AND rejected_at IS NOT NULL
                   AND length(btrim(coalesce(rejection_reason, ''))) > 0))
);

CREATE INDEX audits_client_idx ON audits (client_id, created_at DESC, id DESC);
CREATE INDEX audits_status_idx ON audits (status, queued_at);

CREATE TRIGGER audits_set_updated_at BEFORE UPDATE ON audits
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE audit_findings (
    id                         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id                  UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    audit_id                   UUID NOT NULL,
    company_id                 UUID NOT NULL,
    -- O fato auditado: uma taxa (payment_fees) ou um lançamento de taxa (transação do tipo fee).
    fact_kind                  TEXT NOT NULL,
    fact_key                   TEXT NOT NULL,
    transaction_id             UUID NOT NULL,
    payment_fee_id             UUID REFERENCES payment_fees(id) ON DELETE RESTRICT,
    raw_record_id              UUID NOT NULL,
    financial_account_id       UUID,
    fee_type                   TEXT NOT NULL,
    provider_key               TEXT,
    occurred_on                DATE NOT NULL,
    base_amount                NUMERIC(20,6),
    charged_rate               NUMERIC(12,8),
    expected_rate              NUMERIC(12,8),
    -- Os doze campos da Seção 10 (BR-045). Esperado, diferença e impacto são nulos quando não há
    -- base para calculá-los: desconhecido nunca vira zero.
    expected_value             NUMERIC(20,6),
    charged_value              NUMERIC(20,6) NOT NULL,
    difference_value           NUMERIC(20,6),
    currency                   CHAR(3) NOT NULL,
    origin                     TEXT NOT NULL,
    rule_key                   TEXT NOT NULL,
    rule_version               TEXT NOT NULL,
    reference_document_id      UUID,
    data_source                TEXT NOT NULL,
    confidence                 NUMERIC(5,4) NOT NULL,
    financial_impact           NUMERIC(20,6),
    rationale                  TEXT NOT NULL,
    limitations                TEXT NOT NULL,
    requires_validation        BOOLEAN NOT NULL,
    -- De onde veio o valor esperado, na hierarquia de fontes (BR-040, §4.1).
    expected_source            TEXT NOT NULL DEFAULT 'none',
    expected_source_validated  BOOLEAN NOT NULL DEFAULT false,
    source_conflict            BOOLEAN NOT NULL DEFAULT false,
    contract_id                UUID,
    contract_clause_id         UUID,
    clause_outcome             TEXT,
    charged_after_contract_end BOOLEAN NOT NULL DEFAULT false,
    calculation                JSONB NOT NULL DEFAULT '{}'::jsonb,
    engine_classification      TEXT NOT NULL,
    classification             TEXT NOT NULL,
    classification_origin      TEXT NOT NULL DEFAULT 'engine',
    status                     TEXT NOT NULL DEFAULT 'pending_review',
    reviewed_by                UUID REFERENCES users(id) ON DELETE RESTRICT,
    reviewed_at                TIMESTAMPTZ,
    review_rationale           TEXT,
    approved_by                UUID REFERENCES users(id) ON DELETE RESTRICT,
    approved_at                TIMESTAMPTZ,
    approval_note              TEXT,
    recovered_amount           NUMERIC(20,6) NOT NULL DEFAULT 0,
    needs_reevaluation         BOOLEAN NOT NULL DEFAULT false,
    reevaluation_reason        TEXT,
    active                     BOOLEAN NOT NULL DEFAULT true,
    ended_at                   TIMESTAMPTZ,
    end_kind                   TEXT,
    end_reason                 TEXT,
    superseded_by_audit_id     UUID,
    previous_finding_id        UUID REFERENCES audit_findings(id) ON DELETE RESTRICT,
    result_hash                CHAR(64) NOT NULL,
    created_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT audit_findings_audit_fk
        FOREIGN KEY (audit_id, client_id) REFERENCES audits (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_findings_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_findings_transaction_fk
        FOREIGN KEY (transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_findings_raw_record_fk
        FOREIGN KEY (raw_record_id, client_id) REFERENCES raw_records (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_findings_document_fk
        FOREIGN KEY (reference_document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_findings_contract_fk
        FOREIGN KEY (contract_id, client_id) REFERENCES contracts (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_findings_clause_fk
        FOREIGN KEY (contract_clause_id, client_id) REFERENCES contract_clauses (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_findings_superseded_fk
        FOREIGN KEY (superseded_by_audit_id, client_id) REFERENCES audits (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_findings_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT audit_findings_fact_kind_check CHECK (fact_kind IN ('payment_fee', 'fee_transaction')),
    CONSTRAINT audit_findings_fact_check
        CHECK ((fact_kind = 'payment_fee') = (payment_fee_id IS NOT NULL)),
    CONSTRAINT audit_findings_currency_check CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT audit_findings_charged_check CHECK (charged_value >= 0),
    CONSTRAINT audit_findings_confidence_check CHECK (confidence >= 0 AND confidence <= 1),
    CONSTRAINT audit_findings_text_check
        CHECK (length(btrim(rationale)) > 0 AND length(btrim(limitations)) > 0
               AND length(btrim(rule_key)) > 0 AND length(btrim(rule_version)) > 0
               AND length(btrim(origin)) > 0 AND length(btrim(data_source)) > 0),
    CONSTRAINT audit_findings_classification_check
        CHECK (classification IN ('regular', 'divergence_identified', 'possibly_undue', 'duplicated',
                                  'above_contracted_rate', 'no_documentary_basis_found',
                                  'possible_tax_inconsistency', 'requires_specialist_review',
                                  'irregular_confirmed')),
    -- O motor nunca conclui por irregularidade, cobrança indevida ou taxa acima do contrato: uma
    -- diferença apurada nasce como divergência identificada (BR-042, BR-104).
    CONSTRAINT audit_findings_engine_classification_check
        CHECK (engine_classification IN ('regular', 'divergence_identified', 'no_documentary_basis_found',
                                         'requires_specialist_review')),
    CONSTRAINT audit_findings_origin_check CHECK (classification_origin IN ('engine', 'human')),
    CONSTRAINT audit_findings_engine_origin_check
        CHECK (classification_origin <> 'engine' OR classification = engine_classification),
    CONSTRAINT audit_findings_status_check
        CHECK (status IN ('pending_review', 'no_review_needed', 'reviewed', 'approved', 'rejected')),
    CONSTRAINT audit_findings_expected_source_check
        CHECK (expected_source IN ('contract_clause', 'contract_amendment', 'fee_table', 'provider_doc',
                                   'legal_rule', 'none')),
    -- BR-040: valor esperado só existe com fonte; sem fonte, esperado, diferença e impacto são desconhecidos.
    CONSTRAINT audit_findings_expected_consistency_check
        CHECK (expected_source <> 'none'
               OR (expected_value IS NULL AND difference_value IS NULL AND financial_impact IS NULL)),
    CONSTRAINT audit_findings_difference_check
        CHECK ((expected_value IS NULL) = (difference_value IS NULL)),
    -- BR-041: sem base documental o motor só pode dizer "sem base documental".
    CONSTRAINT audit_findings_no_basis_check
        CHECK (expected_source <> 'none' OR engine_classification IN ('no_documentary_basis_found',
                                                                      'requires_specialist_review')),
    -- BR-046: "acima da taxa contratada" exige fonte contratual validada por humano e diferença a maior.
    CONSTRAINT audit_findings_above_contract_check
        CHECK (classification <> 'above_contracted_rate'
               OR (expected_source IN ('contract_clause', 'contract_amendment', 'fee_table')
                   AND expected_source_validated AND difference_value > 0)),
    CONSTRAINT audit_findings_review_check
        CHECK (status NOT IN ('reviewed', 'approved')
               OR (reviewed_by IS NOT NULL AND reviewed_at IS NOT NULL
                   AND length(btrim(coalesce(review_rationale, ''))) > 0)),
    CONSTRAINT audit_findings_human_check
        CHECK (classification_origin <> 'human' OR (reviewed_by IS NOT NULL AND reviewed_at IS NOT NULL)),
    CONSTRAINT audit_findings_approval_check
        CHECK (status <> 'approved' OR (approved_by IS NOT NULL AND approved_at IS NOT NULL)),
    -- Separação de funções: quem revisa não aprova.
    CONSTRAINT audit_findings_segregation_check
        CHECK (approved_by IS NULL OR reviewed_by IS NULL OR approved_by <> reviewed_by),
    -- BR-044: irregularidade confirmada exige revisão humana registrada e aprovação por outra pessoa.
    -- A evidência documental é conferida pelo gatilho audit_findings_guard.
    CONSTRAINT audit_findings_irregular_check
        CHECK (classification <> 'irregular_confirmed'
               OR (classification_origin = 'human' AND status = 'approved'
                   AND reviewed_by IS NOT NULL AND reviewed_at IS NOT NULL
                   AND approved_by IS NOT NULL AND approved_at IS NOT NULL
                   AND approved_by <> reviewed_by)),
    CONSTRAINT audit_findings_recovered_check CHECK (recovered_amount >= 0),
    CONSTRAINT audit_findings_end_kind_check
        CHECK (end_kind IS NULL OR end_kind IN ('superseded', 'fact_removed')),
    CONSTRAINT audit_findings_ended_check
        CHECK ((active AND ended_at IS NULL AND end_kind IS NULL)
               OR (NOT active AND ended_at IS NOT NULL AND end_kind IS NOT NULL
                   AND length(btrim(coalesce(end_reason, ''))) > 0)),
    CONSTRAINT audit_findings_reevaluation_check
        CHECK (NOT needs_reevaluation OR length(btrim(coalesce(reevaluation_reason, ''))) > 0)
);

-- Um fato financeiro tem no máximo um achado vigente: reexecutar não duplica.
CREATE UNIQUE INDEX audit_findings_active_fact_unique ON audit_findings (client_id, fact_key) WHERE active;
CREATE INDEX audit_findings_audit_idx ON audit_findings (client_id, audit_id, classification);
CREATE INDEX audit_findings_listing_idx ON audit_findings (client_id, created_at DESC, id DESC) WHERE active;
CREATE INDEX audit_findings_status_idx ON audit_findings (client_id, status) WHERE active;
CREATE INDEX audit_findings_transaction_idx ON audit_findings (transaction_id);
CREATE INDEX audit_findings_fee_idx ON audit_findings (payment_fee_id) WHERE payment_fee_id IS NOT NULL;
CREATE INDEX audit_findings_clause_idx ON audit_findings (contract_clause_id) WHERE contract_clause_id IS NOT NULL;

CREATE TRIGGER audit_findings_set_updated_at BEFORE UPDATE ON audit_findings
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE audit_evidences (
    id                     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id              UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    audit_finding_id       UUID NOT NULL,
    evidence_type          TEXT NOT NULL,
    origin                 TEXT NOT NULL DEFAULT 'user',
    document_id            UUID,
    document_version       INT,
    page_number            INT,
    excerpt                TEXT,
    location               JSONB,
    contract_clause_id     UUID,
    tax_rule_id            UUID REFERENCES tax_rules(id) ON DELETE RESTRICT,
    transaction_id         UUID,
    movement_id            UUID,
    raw_record_id          UUID,
    reconciliation_item_id UUID,
    note                   TEXT,
    hash                   CHAR(64) NOT NULL,
    added_by               UUID REFERENCES users(id) ON DELETE RESTRICT,
    added_at               TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at             TIMESTAMPTZ,
    revoked_by             UUID REFERENCES users(id) ON DELETE RESTRICT,
    revoke_reason          TEXT,
    CONSTRAINT audit_evidences_finding_fk
        FOREIGN KEY (audit_finding_id, client_id) REFERENCES audit_findings (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_evidences_document_fk
        FOREIGN KEY (document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_evidences_clause_fk
        FOREIGN KEY (contract_clause_id, client_id) REFERENCES contract_clauses (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_evidences_transaction_fk
        FOREIGN KEY (transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_evidences_movement_fk
        FOREIGN KEY (movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_evidences_raw_record_fk
        FOREIGN KEY (raw_record_id, client_id) REFERENCES raw_records (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_evidences_reconciliation_fk
        FOREIGN KEY (reconciliation_item_id, client_id) REFERENCES reconciliation_items (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_evidences_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT audit_evidences_type_check
        CHECK (evidence_type IN ('contract_clause', 'fee_table', 'statement_line', 'invoice', 'receipt',
                                 'provider_doc', 'legal_rule', 'calculation', 'external_file', 'raw_record',
                                 'reconciliation_result', 'market_reference')),
    CONSTRAINT audit_evidences_origin_check CHECK (origin IN ('engine', 'user')),
    CONSTRAINT audit_evidences_author_check CHECK (origin <> 'user' OR added_by IS NOT NULL),
    -- Toda evidência aponta para alguma coisa: documento, cláusula, norma ou registro.
    CONSTRAINT audit_evidences_target_check
        CHECK (document_id IS NOT NULL OR contract_clause_id IS NOT NULL OR tax_rule_id IS NOT NULL
               OR transaction_id IS NOT NULL OR movement_id IS NOT NULL OR raw_record_id IS NOT NULL
               OR reconciliation_item_id IS NOT NULL
               OR (evidence_type IN ('calculation', 'market_reference') AND length(btrim(coalesce(note, ''))) > 0)),
    CONSTRAINT audit_evidences_page_check
        CHECK ((page_number IS NULL OR page_number >= 1) AND (document_version IS NULL OR document_version >= 1)),
    CONSTRAINT audit_evidences_document_ref_check
        CHECK (document_id IS NOT NULL OR (document_version IS NULL AND page_number IS NULL)),
    CONSTRAINT audit_evidences_hash_check CHECK (hash ~ '^[0-9a-f]{64}$'),
    CONSTRAINT audit_evidences_revoked_check
        CHECK ((revoked_at IS NULL AND revoked_by IS NULL AND revoke_reason IS NULL)
               -- Só o motor revoga sem autor humano, e só a evidência que ele mesmo anexou.
               OR (revoked_at IS NOT NULL AND (revoked_by IS NOT NULL OR origin = 'engine')
                   AND length(btrim(coalesce(revoke_reason, ''))) > 0))
);

-- A mesma evidência não é anexada duas vezes ao mesmo achado enquanto estiver em vigor.
CREATE UNIQUE INDEX audit_evidences_active_unique ON audit_evidences (audit_finding_id, hash) WHERE revoked_at IS NULL;
CREATE INDEX audit_evidences_finding_idx ON audit_evidences (client_id, audit_finding_id, added_at, id);
CREATE INDEX audit_evidences_document_idx ON audit_evidences (document_id) WHERE document_id IS NOT NULL;

-- Evidência documental é a que aponta para documento, cláusula contratual ou norma. Referência de
-- mercado é contexto e nunca fundamenta classificação (BR-043).
CREATE OR REPLACE FUNCTION audit_finding_has_documentary_evidence(finding UUID) RETURNS BOOLEAN AS $$
    SELECT EXISTS (
        SELECT 1 FROM audit_evidences e
         WHERE e.audit_finding_id = finding
           AND e.revoked_at IS NULL
           AND e.evidence_type <> 'market_reference'
           AND (e.document_id IS NOT NULL OR e.contract_clause_id IS NOT NULL OR e.tax_rule_id IS NOT NULL))
$$ LANGUAGE sql STABLE;

-- BR-041 e BR-044 no banco: nem o papel da aplicação, por UPDATE direto, confirma irregularidade sem
-- evidência documental, nem classifica como possivelmente indevido o que não tem documento algum.
CREATE OR REPLACE FUNCTION audit_findings_guard() RETURNS trigger AS $$
BEGIN
    IF NEW.classification = 'irregular_confirmed'
       AND NOT audit_finding_has_documentary_evidence(NEW.id) THEN
        RAISE EXCEPTION 'irregularidade confirmada exige ao menos uma evidência documental anexada (BR-044)'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'audit_findings_irregular_evidence';
    END IF;
    IF NEW.classification = 'possibly_undue' AND NEW.expected_source = 'none'
       AND NOT audit_finding_has_documentary_evidence(NEW.id) THEN
        RAISE EXCEPTION 'ausência de documento não fundamenta "possivelmente indevida" (BR-041)'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'audit_findings_undue_basis';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER audit_findings_guard BEFORE INSERT OR UPDATE ON audit_findings
    FOR EACH ROW EXECUTE FUNCTION audit_findings_guard();

-- Evidência anexada não muda: só pode ser revogada, uma vez, com autor e motivo. E a última evidência
-- documental de uma irregularidade confirmada não pode ser revogada.
CREATE OR REPLACE FUNCTION audit_evidences_protect() RETURNS trigger AS $$
DECLARE
    finding_classification TEXT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'evidência de auditoria não pode ser apagada; revogue com motivo'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF (to_jsonb(NEW) - 'revoked_at' - 'revoked_by' - 'revoke_reason')
       IS DISTINCT FROM (to_jsonb(OLD) - 'revoked_at' - 'revoked_by' - 'revoke_reason') THEN
        RAISE EXCEPTION 'evidência de auditoria é imutável depois de anexada'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.revoked_at IS NOT NULL THEN
        RAISE EXCEPTION 'evidência já revogada: a revogação não pode ser alterada'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF NEW.revoked_at IS NOT NULL THEN
        SELECT classification INTO finding_classification FROM audit_findings WHERE id = OLD.audit_finding_id;
        IF finding_classification = 'irregular_confirmed' AND NOT EXISTS (
            SELECT 1 FROM audit_evidences e
             WHERE e.audit_finding_id = OLD.audit_finding_id AND e.id <> OLD.id
               AND e.revoked_at IS NULL AND e.evidence_type <> 'market_reference'
               AND (e.document_id IS NOT NULL OR e.contract_clause_id IS NOT NULL OR e.tax_rule_id IS NOT NULL)) THEN
            RAISE EXCEPTION 'a última evidência documental de uma irregularidade confirmada não pode ser revogada (BR-044)'
                USING ERRCODE = 'check_violation', CONSTRAINT = 'audit_findings_irregular_evidence';
        END IF;
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER audit_evidences_protect BEFORE UPDATE OR DELETE ON audit_evidences
    FOR EACH ROW EXECUTE FUNCTION audit_evidences_protect();

CREATE TABLE audit_finding_history (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id           UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    audit_finding_id    UUID NOT NULL,
    event_type          TEXT NOT NULL,
    from_classification TEXT,
    to_classification   TEXT,
    from_status         TEXT,
    to_status           TEXT,
    rationale           TEXT,
    details             JSONB NOT NULL DEFAULT '{}'::jsonb,
    actor_user_id       UUID REFERENCES users(id) ON DELETE RESTRICT,
    actor_type          TEXT NOT NULL DEFAULT 'user',
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT audit_finding_history_finding_fk
        FOREIGN KEY (audit_finding_id, client_id) REFERENCES audit_findings (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT audit_finding_history_event_check
        CHECK (event_type IN ('created', 'recomputed', 'classified', 'approved', 'rejected', 'reopened',
                              'evidence_added', 'evidence_revoked', 'superseded', 'closed',
                              'flagged_for_reevaluation', 'reevaluation_resolved', 'dispute_linked',
                              'dispute_unlinked', 'recovery_recorded', 'recovery_reversed')),
    CONSTRAINT audit_finding_history_actor_check CHECK (actor_type IN ('user', 'system', 'worker')),
    -- BR-048: toda decisão humana tem autor e justificativa.
    CONSTRAINT audit_finding_history_human_check
        CHECK (actor_type <> 'user'
               OR (actor_user_id IS NOT NULL
                   AND (event_type NOT IN ('classified', 'approved', 'rejected', 'reopened', 'evidence_revoked',
                                           'reevaluation_resolved')
                        OR length(btrim(coalesce(rationale, ''))) > 0)))
);

CREATE INDEX audit_finding_history_finding_idx ON audit_finding_history (client_id, audit_finding_id, created_at, id);

CREATE TRIGGER audit_finding_history_immutable BEFORE UPDATE OR DELETE ON audit_finding_history
    FOR EACH ROW EXECUTE FUNCTION forbid_mutation();

DO $$
DECLARE
    t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['audits', 'audit_findings', 'audit_evidences', 'audit_finding_history']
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

REVOKE UPDATE ON audit_finding_history FROM hermes_app;
REVOKE UPDATE ON audit_evidences FROM hermes_app;
GRANT UPDATE (revoked_at, revoked_by, revoke_reason) ON audit_evidences TO hermes_app;
