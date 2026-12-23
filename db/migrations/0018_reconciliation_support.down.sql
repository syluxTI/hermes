DELETE FROM instance_settings WHERE key = 'reconciliation.material_difference';

DROP INDEX IF EXISTS financial_movements_reconciliation_window_idx;
DROP INDEX IF EXISTS transactions_reconciliation_net_window_idx;
DROP INDEX IF EXISTS transactions_reconciliation_window_idx;
