GRANT DELETE ON companies TO hermes_app;
DROP TABLE IF EXISTS financial_accounts;
ALTER TABLE companies DROP COLUMN IF EXISTS created_by;
ALTER TABLE companies DROP CONSTRAINT IF EXISTS companies_id_client_unique;
