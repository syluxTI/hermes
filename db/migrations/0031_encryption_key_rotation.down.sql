DROP TRIGGER IF EXISTS encryption_key_rotations_guard ON encryption_key_rotations;
DROP TABLE IF EXISTS encryption_key_rotations;
DROP FUNCTION IF EXISTS encryption_key_rotations_guard();

DROP INDEX IF EXISTS financial_accounts_key_version_idx;
ALTER TABLE financial_accounts DROP COLUMN IF EXISTS account_number_key_version;
