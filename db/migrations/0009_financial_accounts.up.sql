ALTER TABLE companies ADD CONSTRAINT companies_id_client_unique UNIQUE (id, client_id);

ALTER TABLE companies ADD COLUMN created_by UUID REFERENCES users(id) ON DELETE SET NULL;

CREATE TABLE financial_accounts (
    id                       UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id                UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id               UUID NOT NULL,
    kind                     TEXT NOT NULL,
    display_name             TEXT NOT NULL,
    institution_name         TEXT NOT NULL,
    institution_code         TEXT,
    branch                   TEXT,
    account_number_masked    TEXT,
    account_number_encrypted BYTEA,
    currency                 CHAR(3) NOT NULL DEFAULT 'BRL',
    opening_balance          NUMERIC(20,6),
    opening_balance_date     DATE,
    status                   TEXT NOT NULL DEFAULT 'active',
    integration_id           UUID,
    created_by               UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at               TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at               TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at               TIMESTAMPTZ,
    CONSTRAINT financial_accounts_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT financial_accounts_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT financial_accounts_kind_check
        CHECK (kind IN ('bank_account', 'payment_gateway', 'acquirer', 'wallet', 'internal')),
    CONSTRAINT financial_accounts_status_check
        CHECK (status IN ('active', 'inactive', 'closed')),
    CONSTRAINT financial_accounts_currency_check
        CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT financial_accounts_opening_balance_check
        CHECK ((opening_balance IS NULL) = (opening_balance_date IS NULL)),
    CONSTRAINT financial_accounts_number_pair_check
        CHECK ((account_number_masked IS NULL) = (account_number_encrypted IS NULL))
);

CREATE INDEX financial_accounts_client_idx ON financial_accounts (client_id, company_id) WHERE deleted_at IS NULL;
CREATE INDEX financial_accounts_status_idx ON financial_accounts (client_id, status) WHERE deleted_at IS NULL;

CREATE TRIGGER financial_accounts_set_updated_at BEFORE UPDATE ON financial_accounts
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE financial_accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE financial_accounts FORCE ROW LEVEL SECURITY;

CREATE POLICY financial_accounts_scope ON financial_accounts
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE DELETE, TRUNCATE ON financial_accounts FROM hermes_app;
REVOKE DELETE, TRUNCATE ON companies FROM hermes_app;
