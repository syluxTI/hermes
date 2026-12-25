CREATE TABLE legal_documents (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    kind                TEXT NOT NULL,
    version             TEXT NOT NULL,
    title               TEXT NOT NULL,
    summary             TEXT NOT NULL,
    body                TEXT NOT NULL,
    content_sha256      CHAR(64) NOT NULL,
    requires_acceptance BOOLEAN NOT NULL DEFAULT TRUE,
    effective_from      TIMESTAMPTZ NOT NULL,
    published_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    retired_at          TIMESTAMPTZ,
    counsel_reviewed_at TIMESTAMPTZ,
    counsel_reviewed_by TEXT,
    CONSTRAINT legal_documents_kind_check
        CHECK (kind IN ('terms_of_use', 'privacy_policy', 'cookie_policy')),
    CONSTRAINT legal_documents_version_check CHECK (version ~ '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])(\.[0-9]+)?$'),
    CONSTRAINT legal_documents_hash_check CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT legal_documents_body_check CHECK (length(body) >= 200),
    CONSTRAINT legal_documents_counsel_check
        CHECK ((counsel_reviewed_at IS NULL) = (counsel_reviewed_by IS NULL)),
    CONSTRAINT legal_documents_version_unique UNIQUE (kind, version)
);

COMMENT ON TABLE legal_documents IS
    'Documentos legais versionados da instancia: termo de uso, politica de privacidade e politica de cookies. O corpo e selado pelo SHA-256 calculado pelo proprio banco e o aceite referencia esse hash, de modo que o texto aceito seja reconstituivel. Tabela global, sem client_id e sem RLS.';
COMMENT ON COLUMN legal_documents.content_sha256 IS
    'Calculado pelo gatilho a partir do corpo; nunca informado pela aplicacao.';
COMMENT ON COLUMN legal_documents.counsel_reviewed_at IS
    'Nulo enquanto o texto nao passou por revisao juridica. A versao inicial nasce nula de proposito: e minuta operacional, nao parecer.';

CREATE UNIQUE INDEX legal_documents_current_unique ON legal_documents (kind) WHERE retired_at IS NULL;
CREATE INDEX legal_documents_history_idx ON legal_documents (kind, effective_from DESC);

CREATE OR REPLACE FUNCTION legal_documents_seal() RETURNS trigger AS $$
BEGIN
    NEW.content_sha256 := encode(sha256(convert_to(NEW.body, 'UTF8')), 'hex');
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER legal_documents_seal BEFORE INSERT ON legal_documents
    FOR EACH ROW EXECUTE FUNCTION legal_documents_seal();

CREATE OR REPLACE FUNCTION legal_documents_guard() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'documento legal imutavel: DELETE nao e permitido; publique uma versao nova'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF NEW.kind <> OLD.kind OR NEW.version <> OLD.version OR NEW.body <> OLD.body
       OR NEW.content_sha256 <> OLD.content_sha256 OR NEW.effective_from <> OLD.effective_from
       OR NEW.requires_acceptance <> OLD.requires_acceptance THEN
        RAISE EXCEPTION 'documento legal imutavel: o texto e a vigencia de uma versao publicada nao podem ser alterados'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.retired_at IS NOT NULL AND NEW.retired_at IS DISTINCT FROM OLD.retired_at THEN
        RAISE EXCEPTION 'documento legal imutavel: versao ja aposentada'
            USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER legal_documents_guard BEFORE UPDATE OR DELETE ON legal_documents
    FOR EACH ROW EXECUTE FUNCTION legal_documents_guard();

REVOKE DELETE, TRUNCATE ON legal_documents FROM hermes_app;

CREATE TABLE legal_acceptances (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id        UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    document_id    UUID NOT NULL REFERENCES legal_documents(id) ON DELETE RESTRICT,
    kind           TEXT NOT NULL,
    version        TEXT NOT NULL,
    content_sha256 CHAR(64) NOT NULL,
    context        TEXT NOT NULL,
    accepted_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    ip             INET,
    user_agent     TEXT,
    request_id     TEXT,
    CONSTRAINT legal_acceptances_context_check
        CHECK (context IN ('first_access', 'new_version', 'settings')),
    CONSTRAINT legal_acceptances_hash_check CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT legal_acceptances_unique UNIQUE (user_id, document_id)
);

COMMENT ON TABLE legal_acceptances IS
    'Prova de aceite, append-only. Guarda o hash do texto aceito, nao apenas a versao, de modo que o aceite seja verificavel contra o documento. Tabela global, sem client_id e sem RLS: o dado e do titular, nao da carteira.';

CREATE INDEX legal_acceptances_user_idx ON legal_acceptances (user_id, accepted_at DESC);
CREATE INDEX legal_acceptances_document_idx ON legal_acceptances (document_id);

CREATE TRIGGER legal_acceptances_immutable BEFORE UPDATE OR DELETE ON legal_acceptances
    FOR EACH ROW EXECUTE FUNCTION forbid_mutation();

REVOKE UPDATE, DELETE, TRUNCATE ON legal_acceptances FROM hermes_app;

CREATE TABLE cookie_consents (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    visitor_id     UUID NOT NULL,
    user_id        UUID REFERENCES users(id) ON DELETE SET NULL,
    policy_id      UUID NOT NULL REFERENCES legal_documents(id) ON DELETE RESTRICT,
    policy_version TEXT NOT NULL,
    decision       TEXT NOT NULL,
    necessary      BOOLEAN NOT NULL DEFAULT TRUE,
    preferences    BOOLEAN NOT NULL DEFAULT FALSE,
    recorded_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    superseded_at  TIMESTAMPTZ,
    ip             INET,
    user_agent     TEXT,
    request_id     TEXT,
    CONSTRAINT cookie_consents_decision_check
        CHECK (decision IN ('accepted_all', 'rejected_optional', 'custom', 'withdrawn')),
    CONSTRAINT cookie_consents_necessary_check CHECK (necessary),
    CONSTRAINT cookie_consents_withdrawn_check
        CHECK (decision <> 'withdrawn' OR preferences = FALSE),
    CONSTRAINT cookie_consents_rejected_check
        CHECK (decision <> 'rejected_optional' OR preferences = FALSE),
    CONSTRAINT cookie_consents_accepted_check
        CHECK (decision <> 'accepted_all' OR preferences = TRUE)
);

COMMENT ON TABLE cookie_consents IS
    'Trilha append-only da manifestacao de cookies, por navegador (visitor_id) e, havendo login, por usuario. Mudar a decisao grava linha nova e aposenta a anterior; nada e sobrescrito. Tabela global, sem client_id e sem RLS: o dado e do titular, nao da carteira.';
COMMENT ON COLUMN cookie_consents.necessary IS
    'Sempre verdadeiro, garantido por CHECK: o cookie de sessao e o proprio funcionamento do sistema e nao e objeto de escolha. A politica declara isso em vez de oferecer uma opcao que nao existe.';

CREATE UNIQUE INDEX cookie_consents_current_unique ON cookie_consents (visitor_id) WHERE superseded_at IS NULL;
CREATE INDEX cookie_consents_user_idx ON cookie_consents (user_id, recorded_at DESC) WHERE user_id IS NOT NULL;
CREATE INDEX cookie_consents_history_idx ON cookie_consents (visitor_id, recorded_at DESC);

CREATE OR REPLACE FUNCTION cookie_consents_guard() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'consentimento imutavel: DELETE em cookie_consents nao e permitido'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF NEW.visitor_id <> OLD.visitor_id OR NEW.policy_id <> OLD.policy_id
       OR NEW.decision <> OLD.decision OR NEW.preferences <> OLD.preferences
       OR NEW.recorded_at <> OLD.recorded_at THEN
        RAISE EXCEPTION 'consentimento imutavel: apenas superseded_at e user_id podem ser preenchidos depois'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.superseded_at IS NOT NULL THEN
        RAISE EXCEPTION 'consentimento imutavel: linha ja aposentada'
            USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER cookie_consents_guard BEFORE UPDATE OR DELETE ON cookie_consents
    FOR EACH ROW EXECUTE FUNCTION cookie_consents_guard();

REVOKE DELETE, TRUNCATE ON cookie_consents FROM hermes_app;

INSERT INTO permissions (key, module, description) VALUES
    ('legal.publish', 'legal', 'Publicar nova versão de termo de uso, política de privacidade ou de cookies'),
    ('legal.read',    'legal', 'Consultar o histórico de versões e os aceites registrados')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
  FROM roles r
 CROSS JOIN permissions p
 WHERE r.key IN ('owner', 'admin')
   AND p.key IN ('legal.publish', 'legal.read')
ON CONFLICT DO NOTHING;
