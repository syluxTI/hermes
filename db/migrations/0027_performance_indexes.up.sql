-- Índices de desempenho da Fase 10. Cada um responde a uma medição registrada em
-- docs/performance/indices.md (EXPLAIN (ANALYZE, BUFFERS) pelo papel de aplicação, com RLS).
--
-- A ferramenta de migração executa cada arquivo dentro de uma transação, então CREATE INDEX
-- CONCURRENTLY não pode ser usado aqui. CREATE INDEX comum bloqueia escrita na tabela enquanto
-- constrói o índice (leitura continua). Em base já volumosa, crie antes os mesmos índices à mão
-- com CONCURRENTLY, com estes nomes: o IF NOT EXISTS torna a migração um registro sem bloqueio.

-- Listagem de transações na ordem que a API pagina (occurred_at, sequência de origem, id) quando
-- não há igualdade de cliente na consulta: operador de carteira restrita (o recorte é só da RLS,
-- que o planejador não transforma em condição de índice) e operador irrestrito sem filtro.
-- Sem ele, cada página ordena todas as transações visíveis.
CREATE INDEX IF NOT EXISTS transactions_listing_idx
    ON transactions (occurred_at DESC, (COALESCE(source_sequence, 0)) DESC, id DESC);

-- O mesmo para a listagem de movimentações.
CREATE INDEX IF NOT EXISTS financial_movements_listing_idx
    ON financial_movements (occurred_at DESC, (COALESCE(source_sequence, 0)) DESC, id DESC);

-- Tela de logs sem filtro: a trilha só cresce e era ordenada inteira a cada página.
CREATE INDEX IF NOT EXISTS activity_logs_listing_idx
    ON activity_logs (occurred_at DESC, id DESC);

-- Tela de tarefas sem filtro: o histórico de tarefas concluídas só cresce.
CREATE INDEX IF NOT EXISTS tasks_listing_idx
    ON tasks (created_at DESC, id DESC);

-- Membros de um resultado de conciliação. Os índices únicos por (item_id, transaction_id) e
-- (item_id, movement_id) são parciais e não atendem à busca só por item_id, usada pelo indicador
-- de valores divergentes do dashboard para datar cada resultado: sem este índice, cada resultado
-- divergente varria a tabela de membros inteira.
CREATE INDEX IF NOT EXISTS reconciliation_item_members_item_idx
    ON reconciliation_item_members (item_id);
