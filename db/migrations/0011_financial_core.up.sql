CREATE TABLE bank_statements (
    id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id            UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id           UUID NOT NULL,
    financial_account_id UUID NOT NULL,
    period_start         DATE,
    period_end           DATE,
    opening_balance      NUMERIC(20,6),
    closing_balance      NUMERIC(20,6),
    currency             CHAR(3) NOT NULL DEFAULT 'BRL',
    source_kind          TEXT NOT NULL,
    ingestion_id         UUID,
    integration_sync_id  UUID,
    checksum             CHAR(64) NOT NULL,
    movement_count       INT NOT NULL DEFAULT 0,
    status               TEXT NOT NULL DEFAULT 'imported',
    created_by           UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT bank_statements_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT bank_statements_account_fk
        FOREIGN KEY (financial_account_id, client_id) REFERENCES financial_accounts (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT bank_statements_ingestion_fk
        FOREIGN KEY (ingestion_id, client_id) REFERENCES ingestions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT bank_statements_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT bank_statements_source_kind_check CHECK (source_kind IN ('integration', 'file', 'manual')),
    CONSTRAINT bank_statements_status_check CHECK (status IN ('imported', 'superseded', 'void')),
    CONSTRAINT bank_statements_period_check
        CHECK (period_start IS NULL OR period_end IS NULL OR period_start <= period_end),
    CONSTRAINT bank_statements_currency_check CHECK (currency ~ '^[A-Z]{3}$')
);

CREATE INDEX bank_statements_account_idx ON bank_statements (client_id, financial_account_id, period_end DESC);
CREATE INDEX bank_statements_ingestion_idx ON bank_statements (ingestion_id) WHERE ingestion_id IS NOT NULL;

CREATE TRIGGER bank_statements_set_updated_at BEFORE UPDATE ON bank_statements
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE transactions (
    id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id            UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id           UUID NOT NULL,
    financial_account_id UUID,
    source_kind          TEXT NOT NULL,
    source_system        TEXT NOT NULL,
    source_record_id     TEXT NOT NULL,
    raw_record_id        UUID NOT NULL,
    ingestion_id         UUID,
    integration_sync_id  UUID,
    direction            TEXT NOT NULL,
    kind                 TEXT NOT NULL DEFAULT 'other',
    gross_amount         NUMERIC(20,6) NOT NULL,
    net_amount           NUMERIC(20,6),
    fee_amount           NUMERIC(20,6),
    tax_amount           NUMERIC(20,6),
    discount_amount      NUMERIC(20,6),
    currency             CHAR(3) NOT NULL DEFAULT 'BRL',
    occurred_at          TIMESTAMPTZ NOT NULL,
    settled_at           TIMESTAMPTZ,
    competence_date      DATE NOT NULL,
    counterparty_name    TEXT,
    counterparty_tax_id  TEXT,
    description          TEXT NOT NULL DEFAULT '',
    installment_number   INT,
    installment_total    INT,
    external_reference   TEXT,
    status               TEXT NOT NULL DEFAULT 'pending',
    reconciliation_status TEXT NOT NULL DEFAULT 'unreconciled',
    metadata             JSONB NOT NULL DEFAULT '{}'::jsonb,
    idempotency_key      TEXT NOT NULL,
    justification        TEXT,
    created_by           UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at           TIMESTAMPTZ,
    CONSTRAINT transactions_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT transactions_account_fk
        FOREIGN KEY (financial_account_id, client_id) REFERENCES financial_accounts (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT transactions_raw_record_fk
        FOREIGN KEY (raw_record_id, client_id) REFERENCES raw_records (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT transactions_ingestion_fk
        FOREIGN KEY (ingestion_id, client_id) REFERENCES ingestions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT transactions_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT transactions_source_unique UNIQUE (client_id, source_system, source_record_id),
    CONSTRAINT transactions_idempotency_unique UNIQUE (client_id, idempotency_key),
    CONSTRAINT transactions_source_kind_check CHECK (source_kind IN ('integration', 'file', 'manual')),
    CONSTRAINT transactions_direction_check CHECK (direction IN ('inflow', 'outflow')),
    CONSTRAINT transactions_kind_check
        CHECK (kind IN ('sale', 'charge', 'payment', 'refund', 'chargeback', 'transfer', 'fee', 'tax',
                        'advance', 'settlement', 'adjustment', 'other')),
    CONSTRAINT transactions_status_check
        CHECK (status IN ('pending', 'settled', 'canceled', 'refunded', 'disputed')),
    CONSTRAINT transactions_reconciliation_status_check
        CHECK (reconciliation_status IN ('unreconciled', 'auto_reconciled', 'reconciled_with_remarks', 'divergent',
                                         'duplicate', 'unmatched', 'awaiting_review', 'critical_inconsistency')),
    CONSTRAINT transactions_amounts_check
        CHECK (gross_amount >= 0
               AND (net_amount IS NULL OR net_amount >= 0)
               AND (fee_amount IS NULL OR fee_amount >= 0)
               AND (tax_amount IS NULL OR tax_amount >= 0)
               AND (discount_amount IS NULL OR discount_amount >= 0)),
    CONSTRAINT transactions_currency_check CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT transactions_installment_check
        CHECK ((installment_number IS NULL AND installment_total IS NULL)
               OR (installment_number >= 1 AND (installment_total IS NULL OR installment_total >= installment_number))),
    CONSTRAINT transactions_manual_justification_check
        CHECK (source_kind <> 'manual' OR length(btrim(coalesce(justification, ''))) > 0)
);

CREATE INDEX transactions_occurred_idx ON transactions (client_id, occurred_at DESC, id DESC);
CREATE INDEX transactions_reconciliation_idx ON transactions (client_id, reconciliation_status) WHERE deleted_at IS NULL;
CREATE INDEX transactions_competence_idx ON transactions (client_id, company_id, competence_date);
CREATE INDEX transactions_account_idx ON transactions (client_id, financial_account_id, occurred_at DESC)
    WHERE financial_account_id IS NOT NULL;
CREATE INDEX transactions_ingestion_idx ON transactions (ingestion_id) WHERE ingestion_id IS NOT NULL;
CREATE INDEX transactions_raw_record_idx ON transactions (raw_record_id);
CREATE INDEX transactions_metadata_idx ON transactions USING GIN (metadata);

CREATE TRIGGER transactions_set_updated_at BEFORE UPDATE ON transactions
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE payment_fees (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id         UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    transaction_id    UUID NOT NULL,
    fee_type          TEXT NOT NULL DEFAULT 'other',
    charged_amount    NUMERIC(20,6) NOT NULL,
    charged_rate      NUMERIC(12,8),
    expected_amount   NUMERIC(20,6),
    expected_rate     NUMERIC(12,8),
    expected_source   TEXT NOT NULL DEFAULT 'none',
    difference_amount NUMERIC(20,6),
    currency          CHAR(3) NOT NULL DEFAULT 'BRL',
    provider_key      TEXT NOT NULL,
    raw_record_id     UUID NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT payment_fees_transaction_fk
        FOREIGN KEY (transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT payment_fees_raw_record_fk
        FOREIGN KEY (raw_record_id, client_id) REFERENCES raw_records (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT payment_fees_type_check
        CHECK (fee_type IN ('mdr', 'anticipation', 'installment', 'bank_tariff', 'gateway', 'processing',
                            'interest', 'penalty', 'other')),
    CONSTRAINT payment_fees_expected_source_check
        CHECK (expected_source IN ('contract', 'fee_table', 'provider_doc', 'none')),
    CONSTRAINT payment_fees_expected_consistency_check
        CHECK (expected_source <> 'none' OR (expected_amount IS NULL AND expected_rate IS NULL AND difference_amount IS NULL)),
    CONSTRAINT payment_fees_charged_check CHECK (charged_amount >= 0),
    CONSTRAINT payment_fees_currency_check CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT payment_fees_unique UNIQUE (transaction_id, fee_type, raw_record_id)
);

CREATE INDEX payment_fees_transaction_idx ON payment_fees (client_id, transaction_id);
CREATE INDEX payment_fees_no_basis_idx ON payment_fees (client_id) WHERE expected_source = 'none';

CREATE TRIGGER payment_fees_set_updated_at BEFORE UPDATE ON payment_fees
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE financial_movements (
    id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id            UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id           UUID NOT NULL,
    bank_statement_id    UUID,
    financial_account_id UUID NOT NULL,
    transaction_id       UUID,
    source_kind          TEXT NOT NULL,
    source_system        TEXT NOT NULL,
    source_record_id     TEXT NOT NULL,
    ingestion_id         UUID,
    integration_sync_id  UUID,
    direction            TEXT NOT NULL,
    movement_type        TEXT,
    amount               NUMERIC(20,6) NOT NULL,
    currency             CHAR(3) NOT NULL DEFAULT 'BRL',
    balance_after        NUMERIC(20,6),
    occurred_at          TIMESTAMPTZ NOT NULL,
    description          TEXT NOT NULL DEFAULT '',
    document_number      TEXT,
    counterparty_name    TEXT,
    counterparty_tax_id  TEXT,
    metadata             JSONB NOT NULL DEFAULT '{}'::jsonb,
    raw_record_id        UUID NOT NULL,
    idempotency_key      TEXT NOT NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT financial_movements_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT financial_movements_account_fk
        FOREIGN KEY (financial_account_id, client_id) REFERENCES financial_accounts (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT financial_movements_statement_fk
        FOREIGN KEY (bank_statement_id, client_id) REFERENCES bank_statements (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT financial_movements_transaction_fk
        FOREIGN KEY (transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT financial_movements_raw_record_fk
        FOREIGN KEY (raw_record_id, client_id) REFERENCES raw_records (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT financial_movements_ingestion_fk
        FOREIGN KEY (ingestion_id, client_id) REFERENCES ingestions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT financial_movements_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT financial_movements_source_unique UNIQUE (client_id, source_system, source_record_id),
    CONSTRAINT financial_movements_idempotency_unique UNIQUE (client_id, idempotency_key),
    CONSTRAINT financial_movements_source_kind_check CHECK (source_kind IN ('integration', 'file', 'manual')),
    CONSTRAINT financial_movements_direction_check CHECK (direction IN ('inflow', 'outflow')),
    CONSTRAINT financial_movements_amount_check CHECK (amount >= 0),
    CONSTRAINT financial_movements_currency_check CHECK (currency ~ '^[A-Z]{3}$')
);

CREATE INDEX financial_movements_account_idx
    ON financial_movements (client_id, financial_account_id, occurred_at DESC, id DESC);
CREATE INDEX financial_movements_occurred_idx ON financial_movements (client_id, occurred_at DESC, id DESC);
CREATE INDEX financial_movements_statement_idx ON financial_movements (bank_statement_id)
    WHERE bank_statement_id IS NOT NULL;
CREATE INDEX financial_movements_ingestion_idx ON financial_movements (ingestion_id) WHERE ingestion_id IS NOT NULL;
CREATE INDEX financial_movements_unlinked_idx ON financial_movements (client_id) WHERE transaction_id IS NULL;

CREATE TRIGGER financial_movements_set_updated_at BEFORE UPDATE ON financial_movements
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE staging_records
    ADD CONSTRAINT staging_records_promoted_transaction_fk
        FOREIGN KEY (promoted_transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    ADD CONSTRAINT staging_records_promoted_movement_fk
        FOREIGN KEY (promoted_movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    ADD CONSTRAINT staging_records_duplicate_transaction_fk
        FOREIGN KEY (duplicate_of_transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    ADD CONSTRAINT staging_records_duplicate_movement_fk
        FOREIGN KEY (duplicate_of_movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    ADD CONSTRAINT staging_records_raw_record_fk
        FOREIGN KEY (raw_record_id, client_id) REFERENCES raw_records (id, client_id) ON DELETE RESTRICT;

DO $$
DECLARE
    t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['bank_statements', 'transactions', 'payment_fees', 'financial_movements']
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
