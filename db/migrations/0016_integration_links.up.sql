-- Liga ao núcleo as colunas que a Fase 4 deixou preparadas sem chave estrangeira:
-- financial_accounts.integration_id e integration_sync_id em raw_records, transactions,
-- financial_movements e bank_statements. As chaves são compostas com client_id, como as demais.

ALTER TABLE financial_accounts
    ADD CONSTRAINT financial_accounts_integration_fk
        FOREIGN KEY (integration_id, client_id) REFERENCES integrations (id, client_id) ON DELETE RESTRICT;
CREATE INDEX financial_accounts_integration_idx ON financial_accounts (integration_id)
    WHERE integration_id IS NOT NULL;

ALTER TABLE raw_records
    ADD CONSTRAINT raw_records_integration_sync_fk
        FOREIGN KEY (integration_sync_id, client_id) REFERENCES integration_syncs (id, client_id) ON DELETE RESTRICT;
CREATE INDEX raw_records_integration_sync_idx ON raw_records (integration_sync_id)
    WHERE integration_sync_id IS NOT NULL;

ALTER TABLE transactions
    ADD CONSTRAINT transactions_integration_sync_fk
        FOREIGN KEY (integration_sync_id, client_id) REFERENCES integration_syncs (id, client_id) ON DELETE RESTRICT;
CREATE INDEX transactions_integration_sync_idx ON transactions (integration_sync_id)
    WHERE integration_sync_id IS NOT NULL;

ALTER TABLE financial_movements
    ADD CONSTRAINT financial_movements_integration_sync_fk
        FOREIGN KEY (integration_sync_id, client_id) REFERENCES integration_syncs (id, client_id) ON DELETE RESTRICT;
CREATE INDEX financial_movements_integration_sync_idx ON financial_movements (integration_sync_id)
    WHERE integration_sync_id IS NOT NULL;

ALTER TABLE bank_statements
    ADD CONSTRAINT bank_statements_integration_sync_fk
        FOREIGN KEY (integration_sync_id, client_id) REFERENCES integration_syncs (id, client_id) ON DELETE RESTRICT;

INSERT INTO instance_settings (key, value) VALUES
    ('integrations.sync_interval_seconds', '3600'::jsonb),
    ('integrations.backfill_days', '365'::jsonb)
ON CONFLICT (key) DO NOTHING;
