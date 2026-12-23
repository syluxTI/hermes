-- Os resultados deixam de existir: o estado de conciliação das transações e o vínculo das
-- movimentações voltam ao ponto anterior à fase, para não apontar para algo que não existe mais.
ALTER TABLE transactions DISABLE TRIGGER transactions_set_updated_at;
UPDATE transactions SET reconciliation_status = 'unreconciled' WHERE reconciliation_status <> 'unreconciled';
ALTER TABLE transactions ENABLE TRIGGER transactions_set_updated_at;

ALTER TABLE financial_movements DISABLE TRIGGER financial_movements_set_updated_at;
UPDATE financial_movements m SET transaction_id = NULL
 WHERE transaction_id IS NOT NULL
   AND EXISTS (SELECT 1 FROM reconciliation_item_members x WHERE x.movement_id = m.id);
ALTER TABLE financial_movements ENABLE TRIGGER financial_movements_set_updated_at;

DROP TABLE IF EXISTS reconciliation_events;
DROP TABLE IF EXISTS reconciliation_rejections;
DROP TABLE IF EXISTS reconciliation_candidates;
DROP TABLE IF EXISTS reconciliation_item_members;
DROP TABLE IF EXISTS reconciliation_items;
DROP TABLE IF EXISTS reconciliation_runs;
