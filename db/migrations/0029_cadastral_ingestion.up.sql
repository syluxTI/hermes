ALTER TABLE ingestions DROP CONSTRAINT ingestions_target_check;
ALTER TABLE ingestions ADD CONSTRAINT ingestions_target_check
    CHECK (target IN ('bank_statement', 'transactions', 'clients', 'companies', 'financial_accounts'));

ALTER TABLE ingestions DROP CONSTRAINT ingestions_statement_needs_account;
ALTER TABLE ingestions ADD CONSTRAINT ingestions_statement_needs_account
    CHECK (target <> 'bank_statement' OR financial_account_id IS NOT NULL);

ALTER TABLE staging_records
    ADD COLUMN promoted_entity_type   TEXT,
    ADD COLUMN promoted_entity_id     UUID,
    ADD COLUMN duplicate_of_entity_id UUID;

ALTER TABLE staging_records ADD CONSTRAINT staging_records_entity_type_check
    CHECK (promoted_entity_type IS NULL
           OR promoted_entity_type IN ('client', 'company', 'financial_account'));

ALTER TABLE staging_records ADD CONSTRAINT staging_records_entity_pair_check
    CHECK ((promoted_entity_type IS NULL) = (promoted_entity_id IS NULL));

ALTER TABLE staging_records DROP CONSTRAINT staging_records_promoted_needs_raw;
ALTER TABLE staging_records ADD CONSTRAINT staging_records_promoted_needs_raw
    CHECK ((promoted_transaction_id IS NULL AND promoted_movement_id IS NULL AND promoted_entity_id IS NULL)
           OR raw_record_id IS NOT NULL);

CREATE INDEX staging_records_entity_idx ON staging_records (promoted_entity_type, promoted_entity_id)
    WHERE promoted_entity_id IS NOT NULL;
