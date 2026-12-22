-- Apoio à conciliação no núcleo financeiro.
--
-- A busca de candidatos de um registro é sempre uma janela: mesmo cliente, mesma moeda, mesmo
-- sentido, faixa de valor (tolerância) e faixa de data. Estes índices atendem essa janela sem varrer
-- a base do cliente.
CREATE INDEX transactions_reconciliation_window_idx
    ON transactions (client_id, currency, direction, gross_amount, occurred_at)
    WHERE deleted_at IS NULL;
CREATE INDEX transactions_reconciliation_net_window_idx
    ON transactions (client_id, currency, direction, net_amount, occurred_at)
    WHERE deleted_at IS NULL AND net_amount IS NOT NULL;
CREATE INDEX financial_movements_reconciliation_window_idx
    ON financial_movements (client_id, currency, direction, amount, occurred_at);

-- BR-030: a partir de que diferença uma divergência é "material" e vira inconsistência crítica.
INSERT INTO instance_settings (key, value) VALUES
    ('reconciliation.material_difference', '"100.00"'::jsonb)
ON CONFLICT (key) DO NOTHING;
