ALTER TABLE staging_records
    DROP CONSTRAINT IF EXISTS staging_records_promoted_transaction_fk,
    DROP CONSTRAINT IF EXISTS staging_records_promoted_movement_fk,
    DROP CONSTRAINT IF EXISTS staging_records_duplicate_transaction_fk,
    DROP CONSTRAINT IF EXISTS staging_records_duplicate_movement_fk,
    DROP CONSTRAINT IF EXISTS staging_records_raw_record_fk;

DROP TABLE IF EXISTS financial_movements;
DROP TABLE IF EXISTS payment_fees;
DROP TABLE IF EXISTS transactions;
DROP TABLE IF EXISTS bank_statements;
