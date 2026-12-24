ALTER TABLE financial_accounts
    ADD COLUMN account_number_key_version INT NOT NULL DEFAULT 1;

COMMENT ON COLUMN financial_accounts.account_number_key_version IS
    'Versao da chave que cifrou account_number_encrypted. Sem esta coluna nao havia como saber qual chave abre a linha, e a rotacao de chave era impossivel sem perder o numero da conta.';

CREATE INDEX financial_accounts_key_version_idx ON financial_accounts (account_number_key_version)
    WHERE account_number_encrypted IS NOT NULL;

CREATE TABLE encryption_key_rotations (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    from_version  INT NOT NULL,
    to_version    INT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'running',
    started_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at   TIMESTAMPTZ,
    counts        JSONB NOT NULL DEFAULT '{}'::jsonb,
    actor         TEXT NOT NULL,
    failure       TEXT,
    CONSTRAINT encryption_key_rotations_status_check
        CHECK (status IN ('running', 'completed', 'failed')),
    CONSTRAINT encryption_key_rotations_version_check CHECK (to_version > from_version),
    CONSTRAINT encryption_key_rotations_finished_check
        CHECK ((status = 'running') = (finished_at IS NULL)),
    CONSTRAINT encryption_key_rotations_failure_check
        CHECK ((status = 'failed') = (failure IS NOT NULL))
);

COMMENT ON TABLE encryption_key_rotations IS
    'Trilha append-only das rotacoes da chave de criptografia: de qual versao para qual, quando, por quem e quantas linhas de cada tabela foram recifradas. Tabela global, sem client_id e sem RLS.';

CREATE UNIQUE INDEX encryption_key_rotations_single_running
    ON encryption_key_rotations ((status)) WHERE status = 'running';
CREATE INDEX encryption_key_rotations_history_idx ON encryption_key_rotations (started_at DESC);

CREATE OR REPLACE FUNCTION encryption_key_rotations_guard() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'rotacao imutavel: DELETE em encryption_key_rotations nao e permitido'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF NEW.from_version <> OLD.from_version OR NEW.to_version <> OLD.to_version
       OR NEW.started_at <> OLD.started_at OR NEW.actor <> OLD.actor THEN
        RAISE EXCEPTION 'rotacao imutavel: so status, finished_at, counts e failure podem ser preenchidos depois'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.status <> 'running' THEN
        RAISE EXCEPTION 'rotacao imutavel: rotacao ja encerrada'
            USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER encryption_key_rotations_guard BEFORE UPDATE OR DELETE ON encryption_key_rotations
    FOR EACH ROW EXECUTE FUNCTION encryption_key_rotations_guard();

REVOKE DELETE, TRUNCATE ON encryption_key_rotations FROM hermes_app;
