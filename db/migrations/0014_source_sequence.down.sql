ALTER TABLE bank_statements DROP CONSTRAINT IF EXISTS bank_statements_entry_order_check;
ALTER TABLE bank_statements DROP COLUMN IF EXISTS entry_order;
ALTER TABLE transactions DROP COLUMN IF EXISTS source_sequence;
ALTER TABLE financial_movements DROP COLUMN IF EXISTS source_sequence;
