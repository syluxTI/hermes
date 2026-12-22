CREATE OR REPLACE FUNCTION forbid_mutation() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'registro imutável: % em % não é permitido', TG_OP, TG_TABLE_NAME
        USING ERRCODE = 'restrict_violation';
END
$$ LANGUAGE plpgsql;

CREATE TABLE ingestions (
    id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id            UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id           UUID NOT NULL,
    financial_account_id UUID,
    target               TEXT NOT NULL,
    uploaded_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    file_name            TEXT NOT NULL,
    file_size            BIGINT NOT NULL,
    mime_type            TEXT NOT NULL DEFAULT 'application/octet-stream',
    storage_key          TEXT NOT NULL,
    checksum_sha256      CHAR(64) NOT NULL,
    detected_format      TEXT NOT NULL DEFAULT 'unknown',
    status               TEXT NOT NULL DEFAULT 'uploaded',
    column_mapping       JSONB,
    parse_meta           JSONB NOT NULL DEFAULT '{}'::jsonb,
    row_count            INT NOT NULL DEFAULT 0,
    valid_count          INT NOT NULL DEFAULT 0,
    warning_count        INT NOT NULL DEFAULT 0,
    error_count          INT NOT NULL DEFAULT 0,
    duplicate_count      INT NOT NULL DEFAULT 0,
    promoted_count       INT NOT NULL DEFAULT 0,
    ocr_applied          BOOLEAN NOT NULL DEFAULT false,
    ocr_confidence       NUMERIC(5,4),
    ocr_confirmed_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    ocr_confirmed_at     TIMESTAMPTZ,
    failure_reason       TEXT,
    attempt              INT NOT NULL DEFAULT 1,
    imported_at          TIMESTAMPTZ,
    imported_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    discarded_at         TIMESTAMPTZ,
    reprocessed_from_id  UUID REFERENCES ingestions(id) ON DELETE RESTRICT,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT ingestions_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT ingestions_account_fk
        FOREIGN KEY (financial_account_id, client_id) REFERENCES financial_accounts (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT ingestions_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT ingestions_target_check
        CHECK (target IN ('bank_statement', 'transactions')),
    CONSTRAINT ingestions_statement_needs_account
        CHECK (target <> 'bank_statement' OR financial_account_id IS NOT NULL),
    CONSTRAINT ingestions_format_check
        CHECK (detected_format IN ('ofx', 'csv', 'xlsx', 'xls', 'pdf', 'unknown')),
    CONSTRAINT ingestions_status_check
        CHECK (status IN ('uploaded', 'parsing', 'awaiting_mapping', 'validating', 'staged',
                          'imported', 'rejected', 'failed', 'discarded')),
    CONSTRAINT ingestions_checksum_check
        CHECK (checksum_sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT ingestions_ocr_confidence_check
        CHECK (ocr_confidence IS NULL OR (ocr_confidence >= 0 AND ocr_confidence <= 1)),
    CONSTRAINT ingestions_imported_check
        CHECK (status <> 'imported' OR imported_at IS NOT NULL)
);

CREATE UNIQUE INDEX ingestions_checksum_unique ON ingestions (client_id, checksum_sha256)
    WHERE status NOT IN ('discarded', 'failed', 'rejected') AND reprocessed_from_id IS NULL;
CREATE INDEX ingestions_client_idx ON ingestions (client_id, created_at DESC);
CREATE INDEX ingestions_status_idx ON ingestions (client_id, status);
CREATE INDEX ingestions_company_idx ON ingestions (client_id, company_id, created_at DESC);

CREATE TRIGGER ingestions_set_updated_at BEFORE UPDATE ON ingestions
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE ingestions ENABLE ROW LEVEL SECURITY;
ALTER TABLE ingestions FORCE ROW LEVEL SECURITY;

CREATE POLICY ingestions_scope ON ingestions
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE DELETE, TRUNCATE ON ingestions FROM hermes_app;

CREATE TABLE raw_records (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id           UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    source_kind         TEXT NOT NULL,
    integration_sync_id UUID,
    ingestion_id        UUID,
    provider_key        TEXT NOT NULL,
    record_type         TEXT NOT NULL,
    external_id         TEXT,
    payload             JSONB NOT NULL,
    payload_hash        CHAR(64) NOT NULL,
    fetched_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    CONSTRAINT raw_records_ingestion_fk
        FOREIGN KEY (ingestion_id, client_id) REFERENCES ingestions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT raw_records_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT raw_records_source_kind_check
        CHECK (source_kind IN ('integration', 'file', 'manual')),
    CONSTRAINT raw_records_source_ref_check
        CHECK (
            (source_kind = 'file' AND ingestion_id IS NOT NULL AND integration_sync_id IS NULL)
            OR (source_kind = 'integration' AND integration_sync_id IS NOT NULL AND ingestion_id IS NULL)
            OR (source_kind = 'manual' AND ingestion_id IS NULL AND integration_sync_id IS NULL)
        ),
    CONSTRAINT raw_records_hash_check
        CHECK (payload_hash ~ '^[0-9a-f]{64}$')
);

CREATE INDEX raw_records_lookup_idx ON raw_records (client_id, provider_key, external_id);
CREATE INDEX raw_records_ingestion_idx ON raw_records (ingestion_id) WHERE ingestion_id IS NOT NULL;
CREATE INDEX raw_records_hash_idx ON raw_records (client_id, payload_hash);

CREATE TRIGGER raw_records_immutable BEFORE UPDATE OR DELETE ON raw_records
    FOR EACH ROW EXECUTE FUNCTION forbid_mutation();

ALTER TABLE raw_records ENABLE ROW LEVEL SECURITY;
ALTER TABLE raw_records FORCE ROW LEVEL SECURITY;

CREATE POLICY raw_records_scope ON raw_records
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE UPDATE, DELETE, TRUNCATE ON raw_records FROM hermes_app;

CREATE TABLE staging_records (
    id                          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id                   UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    ingestion_id                UUID NOT NULL,
    attempt                     INT NOT NULL DEFAULT 1,
    row_number                  INT NOT NULL,
    table_index                 INT NOT NULL DEFAULT 0,
    raw_payload                 JSONB NOT NULL,
    normalized                  JSONB,
    validation_status           TEXT NOT NULL DEFAULT 'pending',
    validation_errors           JSONB NOT NULL DEFAULT '[]'::jsonb,
    source_record_id            TEXT,
    idempotency_key             TEXT,
    duplicate_of_transaction_id UUID,
    duplicate_of_movement_id    UUID,
    duplicate_of_row_number     INT,
    promoted_transaction_id     UUID,
    promoted_movement_id        UUID,
    raw_record_id               UUID,
    created_at                  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT staging_records_ingestion_fk
        FOREIGN KEY (ingestion_id, client_id) REFERENCES ingestions (id, client_id) ON DELETE CASCADE,
    CONSTRAINT staging_records_row_unique UNIQUE (ingestion_id, table_index, row_number),
    CONSTRAINT staging_records_status_check
        CHECK (validation_status IN ('pending', 'valid', 'warning', 'invalid', 'duplicate')),
    CONSTRAINT staging_records_promoted_needs_raw
        CHECK ((promoted_transaction_id IS NULL AND promoted_movement_id IS NULL) OR raw_record_id IS NOT NULL)
);

CREATE INDEX staging_records_ingestion_idx ON staging_records (ingestion_id, validation_status, row_number);
CREATE INDEX staging_records_key_idx ON staging_records (client_id, idempotency_key) WHERE idempotency_key IS NOT NULL;

CREATE TRIGGER staging_records_set_updated_at BEFORE UPDATE ON staging_records
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE staging_records ENABLE ROW LEVEL SECURITY;
ALTER TABLE staging_records FORCE ROW LEVEL SECURITY;

CREATE POLICY staging_records_scope ON staging_records
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));
