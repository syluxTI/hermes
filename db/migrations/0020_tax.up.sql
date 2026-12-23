CREATE EXTENSION IF NOT EXISTS btree_gist;

-- Perfil tributário por empresa, com histórico por vigência. O regime nunca é presumido (BR-080):
-- só deixa de ser 'undefined' com justificativa, declarante e documento de origem.
-- Cada linha é uma versão; correção marca a anterior como substituída, sucessão encerra a vigência dela.
CREATE TABLE tax_profiles (
    id                     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id              UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id             UUID NOT NULL,
    version                INT NOT NULL,
    regime                 TEXT NOT NULL DEFAULT 'undefined',
    effective_from         DATE NOT NULL,
    effective_to           DATE,
    main_cnae              TEXT,
    secondary_cnaes        TEXT[] NOT NULL DEFAULT '{}',
    state_registration     TEXT,
    municipal_registration TEXT,
    icms_state             CHAR(2),
    iss_municipality       TEXT,
    classifications        TEXT[] NOT NULL DEFAULT '{}',
    withholding_notes      TEXT,
    declared_by_name       TEXT,
    reason                 TEXT NOT NULL,
    source_document_id     UUID,
    change_kind            TEXT NOT NULL DEFAULT 'created',
    replaced_at            TIMESTAMPTZ,
    replaced_by_id         UUID REFERENCES tax_profiles(id) ON DELETE RESTRICT,
    created_by             UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT tax_profiles_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT tax_profiles_document_fk
        FOREIGN KEY (source_document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT tax_profiles_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT tax_profiles_version_unique UNIQUE (company_id, version),
    CONSTRAINT tax_profiles_regime_check
        CHECK (regime IN ('simples_nacional', 'lucro_presumido', 'lucro_real', 'undefined')),
    CONSTRAINT tax_profiles_declared_check
        CHECK (regime = 'undefined'
               OR (source_document_id IS NOT NULL AND length(btrim(coalesce(declared_by_name, ''))) > 0)),
    CONSTRAINT tax_profiles_reason_check CHECK (length(btrim(reason)) > 0),
    CONSTRAINT tax_profiles_period_check CHECK (effective_to IS NULL OR effective_to >= effective_from),
    CONSTRAINT tax_profiles_state_check CHECK (icms_state IS NULL OR icms_state ~ '^[A-Z]{2}$'),
    CONSTRAINT tax_profiles_municipality_check CHECK (iss_municipality IS NULL OR iss_municipality ~ '^[0-9]{7}$'),
    CONSTRAINT tax_profiles_change_kind_check CHECK (change_kind IN ('created', 'superseded', 'corrected')),
    CONSTRAINT tax_profiles_replaced_check CHECK ((replaced_at IS NULL) = (replaced_by_id IS NULL)),
    CONSTRAINT tax_profiles_no_overlap
        EXCLUDE USING gist (
            company_id WITH =,
            daterange(effective_from, effective_to, '[]') WITH &&
        ) WHERE (replaced_at IS NULL)
);

CREATE INDEX tax_profiles_company_idx ON tax_profiles (client_id, company_id, effective_from DESC);

CREATE TRIGGER tax_profiles_set_updated_at BEFORE UPDATE ON tax_profiles
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE tax_profiles ENABLE ROW LEVEL SECURITY;
ALTER TABLE tax_profiles FORCE ROW LEVEL SECURITY;

CREATE POLICY tax_profiles_scope ON tax_profiles
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE UPDATE, DELETE, TRUNCATE ON tax_profiles FROM hermes_app;
GRANT UPDATE (effective_to, replaced_at, replaced_by_id, updated_at) ON tax_profiles TO hermes_app;

-- Legislação versionada, global da instância (sem client_id). Cada linha é uma versão de uma regra
-- (rule_key). Os doze campos da Seção 13: identificador (rule_key), fonte (source), link oficial
-- (official_url), publicação (published_at), vigência inicial (valid_from), vigência final (valid_to),
-- abrangência (scope + scope_code), regra anterior (previous_rule_id), regra atual (o conteúdo desta
-- versão: title, legal_citation, summary, tax_type, rate, calculation_base, rule_payload),
-- histórico de alterações (tax_rule_history), data de verificação (verified_at) e status de validação
-- (verification_status). A base nasce vazia: nenhuma regra é semeada.
CREATE TABLE tax_rules (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    rule_key            TEXT NOT NULL,
    version             INT NOT NULL,
    title               TEXT NOT NULL,
    legal_citation      TEXT NOT NULL,
    summary             TEXT NOT NULL,
    scope               TEXT NOT NULL,
    scope_code          TEXT,
    tax_type            TEXT NOT NULL,
    source              TEXT NOT NULL,
    official_url        TEXT NOT NULL,
    published_at        DATE NOT NULL,
    valid_from          DATE NOT NULL,
    valid_to            DATE,
    rate                NUMERIC(12,8),
    calculation_base    TEXT NOT NULL DEFAULT 'none',
    applies_to_regimes  TEXT[] NOT NULL DEFAULT '{}',
    retroactive         BOOLEAN NOT NULL DEFAULT false,
    retroactive_basis   TEXT,
    rule_payload        JSONB NOT NULL DEFAULT '{}'::jsonb,
    previous_rule_id    UUID REFERENCES tax_rules(id) ON DELETE RESTRICT,
    change_kind         TEXT NOT NULL DEFAULT 'created',
    change_reason       TEXT,
    verification_status TEXT NOT NULL DEFAULT 'unverified',
    verified_at         TIMESTAMPTZ,
    verified_by         UUID REFERENCES users(id) ON DELETE SET NULL,
    verification_note   TEXT,
    replaced_at         TIMESTAMPTZ,
    replaced_by_id      UUID REFERENCES tax_rules(id) ON DELETE RESTRICT,
    created_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT tax_rules_key_version_unique UNIQUE (rule_key, version),
    CONSTRAINT tax_rules_key_check CHECK (rule_key ~ '^[a-z0-9][a-z0-9._-]{2,79}$'),
    CONSTRAINT tax_rules_version_check CHECK (version >= 1),
    CONSTRAINT tax_rules_text_check
        CHECK (length(btrim(title)) > 0 AND length(btrim(legal_citation)) > 0 AND length(btrim(summary)) > 0),
    CONSTRAINT tax_rules_scope_check CHECK (scope IN ('federal', 'state', 'municipal')),
    CONSTRAINT tax_rules_scope_code_check
        CHECK ((scope = 'federal' AND scope_code IS NULL)
               OR (scope = 'state' AND scope_code ~ '^[A-Z]{2}$')
               OR (scope = 'municipal' AND scope_code ~ '^[0-9]{7}$')),
    CONSTRAINT tax_rules_tax_type_check
        CHECK (tax_type IN ('iss', 'icms', 'pis', 'cofins', 'irpj', 'csll', 'inss', 'simples',
                            'withholding', 'ancillary_obligation', 'other')),
    CONSTRAINT tax_rules_source_check
        CHECK (source IN ('receita_federal', 'planalto', 'dou', 'sped', 'state_portal', 'city_portal', 'bacen')),
    CONSTRAINT tax_rules_url_check CHECK (official_url ~ '^https://[^[:space:]]+$'),
    CONSTRAINT tax_rules_period_check CHECK (valid_to IS NULL OR valid_to >= valid_from),
    CONSTRAINT tax_rules_rate_check CHECK (rate IS NULL OR rate >= 0),
    CONSTRAINT tax_rules_base_check CHECK (calculation_base IN ('none', 'sales_gross', 'inflow_gross')),
    CONSTRAINT tax_rules_base_rate_check CHECK (calculation_base = 'none' OR rate IS NOT NULL),
    -- BR-082: retroatividade só quando a própria norma determina, e isso fica escrito.
    CONSTRAINT tax_rules_retroactive_check
        CHECK (NOT retroactive OR length(btrim(coalesce(retroactive_basis, ''))) > 0),
    CONSTRAINT tax_rules_change_kind_check CHECK (change_kind IN ('created', 'superseded', 'corrected')),
    CONSTRAINT tax_rules_change_reason_check
        CHECK (change_kind = 'created' OR length(btrim(coalesce(change_reason, ''))) > 0),
    CONSTRAINT tax_rules_verification_status_check
        CHECK (verification_status IN ('unverified', 'verified', 'superseded', 'disputed')),
    CONSTRAINT tax_rules_verified_check
        CHECK (verification_status <> 'verified' OR (verified_at IS NOT NULL AND verified_by IS NOT NULL)),
    CONSTRAINT tax_rules_replaced_check CHECK ((replaced_at IS NULL) = (replaced_by_id IS NULL)),
    CONSTRAINT tax_rules_no_overlap
        EXCLUDE USING gist (
            rule_key WITH =,
            daterange(valid_from, valid_to, '[]') WITH &&
        ) WHERE (replaced_at IS NULL)
);

CREATE INDEX tax_rules_lookup_idx ON tax_rules (tax_type, scope, scope_code, valid_from DESC);
CREATE INDEX tax_rules_key_idx ON tax_rules (rule_key, version DESC);

CREATE TRIGGER tax_rules_set_updated_at BEFORE UPDATE ON tax_rules
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- O conteúdo de uma versão não muda: editar é criar outra versão.
REVOKE UPDATE, DELETE, TRUNCATE ON tax_rules FROM hermes_app;
GRANT UPDATE (valid_to, verification_status, verified_at, verified_by, verification_note,
              replaced_at, replaced_by_id, updated_at)
    ON tax_rules TO hermes_app;

CREATE TABLE tax_rule_history (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    rule_key    TEXT NOT NULL,
    tax_rule_id UUID NOT NULL REFERENCES tax_rules(id) ON DELETE RESTRICT,
    version     INT NOT NULL,
    change_type TEXT NOT NULL,
    before      JSONB,
    after       JSONB,
    reason      TEXT,
    changed_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    changed_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT tax_rule_history_type_check
        CHECK (change_type IN ('created', 'superseded', 'corrected', 'validity_closed', 'verification_changed', 'expired'))
);

CREATE INDEX tax_rule_history_key_idx ON tax_rule_history (rule_key, changed_at DESC);

REVOKE UPDATE, DELETE, TRUNCATE ON tax_rule_history FROM hermes_app;

-- Alterações legislativas detectadas (BR-084): nova versão, correção, expiração ou mudança de verificação.
CREATE TABLE tax_updates (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tax_rule_id             UUID NOT NULL REFERENCES tax_rules(id) ON DELETE RESTRICT,
    rule_key                TEXT NOT NULL,
    change_type             TEXT NOT NULL,
    summary                 TEXT NOT NULL,
    detected_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    affected_company_ids    UUID[] NOT NULL DEFAULT '{}',
    affected_analysis_count INT NOT NULL DEFAULT 0,
    notification_sent_at    TIMESTAMPTZ,
    impact_assessment       TEXT,
    reviewed_by             UUID REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at             TIMESTAMPTZ,
    CONSTRAINT tax_updates_type_check
        CHECK (change_type IN ('superseded', 'corrected', 'expired', 'verification_changed')),
    CONSTRAINT tax_updates_review_check
        CHECK ((impact_assessment IS NULL AND reviewed_at IS NULL)
               OR (length(btrim(impact_assessment)) > 0 AND reviewed_by IS NOT NULL AND reviewed_at IS NOT NULL))
);

CREATE INDEX tax_updates_detected_idx ON tax_updates (detected_at DESC, id DESC);
CREATE UNIQUE INDEX tax_updates_expired_unique ON tax_updates (tax_rule_id) WHERE change_type = 'expired';

REVOKE DELETE, TRUNCATE ON tax_updates FROM hermes_app;

-- Análises tributárias de apoio. O resultado é um instantâneo: reexecutar cria outra análise.
CREATE TABLE tax_analyses (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id      UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id     UUID NOT NULL,
    period_start   DATE NOT NULL,
    period_end     DATE NOT NULL,
    outcome        TEXT NOT NULL,
    engine_version TEXT NOT NULL,
    input_hash     CHAR(64) NOT NULL,
    disclaimer     TEXT NOT NULL,
    result         JSONB NOT NULL,
    stale          BOOLEAN NOT NULL DEFAULT false,
    stale_at       TIMESTAMPTZ,
    stale_reason   TEXT,
    requested_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT tax_analyses_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT tax_analyses_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT tax_analyses_period_check CHECK (period_end >= period_start),
    CONSTRAINT tax_analyses_outcome_check CHECK (outcome IN ('concluded', 'partial', 'no_conclusion')),
    CONSTRAINT tax_analyses_disclaimer_check CHECK (length(btrim(disclaimer)) > 0),
    CONSTRAINT tax_analyses_hash_check CHECK (input_hash ~ '^[0-9a-f]{64}$'),
    CONSTRAINT tax_analyses_stale_check
        CHECK ((NOT stale AND stale_at IS NULL) OR (stale AND stale_at IS NOT NULL AND stale_reason IS NOT NULL))
);

CREATE INDEX tax_analyses_company_idx ON tax_analyses (client_id, company_id, created_at DESC, id DESC);

ALTER TABLE tax_analyses ENABLE ROW LEVEL SECURITY;
ALTER TABLE tax_analyses FORCE ROW LEVEL SECURITY;

CREATE POLICY tax_analyses_scope ON tax_analyses
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE UPDATE, DELETE, TRUNCATE ON tax_analyses FROM hermes_app;
GRANT UPDATE (stale, stale_at, stale_reason) ON tax_analyses TO hermes_app;

-- Quais versões de regra cada análise aplicou ou citou: é por aqui que uma alteração legislativa
-- encontra as análises que precisa marcar.
CREATE TABLE tax_analysis_rules (
    analysis_id  UUID NOT NULL,
    client_id    UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    tax_rule_id  UUID NOT NULL REFERENCES tax_rules(id) ON DELETE RESTRICT,
    rule_key     TEXT NOT NULL,
    rule_version INT NOT NULL,
    PRIMARY KEY (analysis_id, tax_rule_id),
    CONSTRAINT tax_analysis_rules_analysis_fk
        FOREIGN KEY (analysis_id, client_id) REFERENCES tax_analyses (id, client_id) ON DELETE RESTRICT
);

CREATE INDEX tax_analysis_rules_rule_idx ON tax_analysis_rules (tax_rule_id);
CREATE INDEX tax_analysis_rules_key_idx ON tax_analysis_rules (rule_key);

ALTER TABLE tax_analysis_rules ENABLE ROW LEVEL SECURITY;
ALTER TABLE tax_analysis_rules FORCE ROW LEVEL SECURITY;

CREATE POLICY tax_analysis_rules_scope ON tax_analysis_rules
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE UPDATE, DELETE, TRUNCATE ON tax_analysis_rules FROM hermes_app;
