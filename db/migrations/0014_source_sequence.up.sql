-- Ordem estável dentro do mesmo instante. Extrato com data sem hora grava vários lançamentos com o
-- mesmo occurred_at; o desempate por id (aleatório) embaralhava a listagem e escolhia um saldo de
-- fim de dia arbitrário.
--
-- source_sequence é a posição da linha no arquivo de origem (table_index * 1e9 + row_number), com
-- sinal: positiva quando o arquivo lista do mais antigo para o mais recente (ou quando a ordem não
-- pôde ser determinada), negativa quando lista do mais recente para o mais antigo. Assim, dentro da
-- mesma importação, sequência maior é sempre lançamento posterior. Lançamento manual fica NULL.
--
-- bank_statements.entry_order registra a ordem cronológica comprovada pelo próprio arquivo
-- ('ascending' ou 'descending'). NULL significa que não foi possível decidir: nesse caso o saldo de
-- fim de dia entre lançamentos do mesmo instante não é presumido.
ALTER TABLE financial_movements ADD COLUMN source_sequence BIGINT;
ALTER TABLE transactions ADD COLUMN source_sequence BIGINT;
ALTER TABLE bank_statements ADD COLUMN entry_order TEXT;
ALTER TABLE bank_statements ADD CONSTRAINT bank_statements_entry_order_check
    CHECK (entry_order IS NULL OR entry_order IN ('ascending', 'descending'));

-- O que já foi promovido recebe a posição no arquivo a partir do staging, sem direção comprovada
-- (entry_order continua NULL). updated_at não muda: não é uma alteração do lançamento.
ALTER TABLE financial_movements DISABLE TRIGGER financial_movements_set_updated_at;
UPDATE financial_movements m
   SET source_sequence = s.table_index::bigint * 1000000000 + s.row_number
  FROM staging_records s
 WHERE s.promoted_movement_id = m.id AND s.client_id = m.client_id;
ALTER TABLE financial_movements ENABLE TRIGGER financial_movements_set_updated_at;

ALTER TABLE transactions DISABLE TRIGGER transactions_set_updated_at;
UPDATE transactions t
   SET source_sequence = s.table_index::bigint * 1000000000 + s.row_number
  FROM staging_records s
 WHERE s.promoted_transaction_id = t.id AND s.client_id = t.client_id;
ALTER TABLE transactions ENABLE TRIGGER transactions_set_updated_at;
