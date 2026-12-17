CREATE TABLE clients (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    legal_name    TEXT NOT NULL,
    trade_name    TEXT,
    tax_id        TEXT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'active',
    onboarded_at  TIMESTAMPTZ,
    contacts      JSONB NOT NULL DEFAULT '[]'::jsonb,
    notes         TEXT,
    created_by    UUID REFERENCES users(id),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at    TIMESTAMPTZ,
    CONSTRAINT clients_status_check CHECK (status IN ('active', 'onboarding', 'suspended', 'archived'))
);

CREATE UNIQUE INDEX clients_tax_id_unique ON clients (tax_id) WHERE deleted_at IS NULL;
CREATE INDEX clients_status_idx ON clients (status) WHERE deleted_at IS NULL;

CREATE TRIGGER clients_set_updated_at BEFORE UPDATE ON clients
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE companies (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id          UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    legal_name         TEXT NOT NULL,
    trade_name         TEXT,
    tax_id             TEXT NOT NULL,
    tax_regime         TEXT NOT NULL DEFAULT 'undefined',
    main_activity_cnae TEXT,
    address            JSONB NOT NULL DEFAULT '{}'::jsonb,
    status             TEXT NOT NULL DEFAULT 'active',
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at         TIMESTAMPTZ,
    CONSTRAINT companies_regime_check CHECK (tax_regime IN ('simples_nacional', 'lucro_presumido', 'lucro_real', 'undefined')),
    CONSTRAINT companies_status_check CHECK (status IN ('active', 'inactive', 'archived'))
);

CREATE UNIQUE INDEX companies_tax_id_unique ON companies (tax_id) WHERE deleted_at IS NULL;
CREATE INDEX companies_client_idx ON companies (client_id) WHERE deleted_at IS NULL;

CREATE TRIGGER companies_set_updated_at BEFORE UPDATE ON companies
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE user_roles
    ADD CONSTRAINT user_roles_scope_client_fk
    FOREIGN KEY (scope_client_id) REFERENCES clients(id) ON DELETE CASCADE;
