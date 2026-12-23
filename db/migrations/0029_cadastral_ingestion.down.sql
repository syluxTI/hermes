DROP INDEX staging_records_entity_idx;

ALTER TABLE staging_records DROP CONSTRAINT staging_records_promoted_needs_raw;
ALTER TABLE staging_records ADD CONSTRAINT staging_records_promoted_needs_raw
    CHECK ((promoted_transaction_id IS NULL AND promoted_movement_id IS NULL) OR raw_record_id IS NOT NULL);

ALTER TABLE staging_records DROP CONSTRAINT staging_records_entity_pair_check;
ALTER TABLE staging_records DROP CONSTRAINT staging_records_entity_type_check;

ALTER TABLE staging_records
    DROP COLUMN duplicate_of_entity_id,
    DROP COLUMN promoted_entity_id,
    DROP COLUMN promoted_entity_type;

ALTER TABLE ingestions DROP CONSTRAINT ingestions_statement_needs_account;
ALTER TABLE ingestions ADD CONSTRAINT ingestions_statement_needs_account
    CHECK (target <> 'bank_statement' OR financial_account_id IS NOT NULL);

ALTER TABLE ingestions DROP CONSTRAINT ingestions_target_check;
ALTER TABLE ingestions ADD CONSTRAINT ingestions_target_check
    CHECK (target IN ('bank_statement', 'transactions'));
