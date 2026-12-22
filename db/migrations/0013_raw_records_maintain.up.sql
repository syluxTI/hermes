-- O commit de uma importação grande em base com estatísticas vazias fica quadrático na conferência
-- da chave estrangeira (id, client_id) de raw_records. O pipeline roda ANALYZE na própria transação
-- quando detecta esse estado; para isso o papel da aplicação precisa de MAINTAIN (PostgreSQL 17).
-- MAINTAIN não dá leitura, escrita nem exclusão: raw_records continua imutável para a aplicação.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'hermes_app') THEN
        GRANT MAINTAIN ON raw_records TO hermes_app;
    END IF;
END $$;
