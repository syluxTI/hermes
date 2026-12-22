DELETE FROM instance_settings WHERE key IN ('integrations.sync_interval_seconds', 'integrations.backfill_days');

ALTER TABLE bank_statements DROP CONSTRAINT IF EXISTS bank_statements_integration_sync_fk;

DROP INDEX IF EXISTS financial_movements_integration_sync_idx;
ALTER TABLE financial_movements DROP CONSTRAINT IF EXISTS financial_movements_integration_sync_fk;

DROP INDEX IF EXISTS transactions_integration_sync_idx;
ALTER TABLE transactions DROP CONSTRAINT IF EXISTS transactions_integration_sync_fk;

DROP INDEX IF EXISTS raw_records_integration_sync_idx;
ALTER TABLE raw_records DROP CONSTRAINT IF EXISTS raw_records_integration_sync_fk;

DROP INDEX IF EXISTS financial_accounts_integration_idx;
ALTER TABLE financial_accounts DROP CONSTRAINT IF EXISTS financial_accounts_integration_fk;
