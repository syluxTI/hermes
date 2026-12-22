-- Fase 5: conexões com provedores externos, cofre de credenciais, execuções de sincronização,
-- registros brutos coletados e eventos de webhook.
--
-- O estado 'available' do INTEGRATIONS §3 pertence ao catálogo (provedor sem conexão) e por isso não
-- é um valor possível de integrations.status: uma conexão nasce em 'not_configured'.

CREATE TABLE integrations (
    id                     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id              UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id             UUID NOT NULL,
    provider_key           TEXT NOT NULL,
    display_name           TEXT NOT NULL,
    status                 TEXT NOT NULL DEFAULT 'not_configured',
    status_reason          TEXT,
    settings               JSONB NOT NULL DEFAULT '{}'::jsonb,
    sync_state             JSONB NOT NULL DEFAULT '{}'::jsonb,
    external_account       JSONB,
    sync_interval_seconds  INT,
    last_sync_at           TIMESTAMPTZ,
    next_sync_at           TIMESTAMPTZ,
    last_test_at           TIMESTAMPTZ,
    last_verified_at       TIMESTAMPTZ,
    last_error             TEXT,
    last_error_at          TIMESTAMPTZ,
    record_count           BIGINT NOT NULL DEFAULT 0,
    error_count            INT NOT NULL DEFAULT 0,
    oauth_state_hash       CHAR(64),
    oauth_state_expires_at TIMESTAMPTZ,
    oauth_redirect_uri     TEXT,
    connected_by           UUID REFERENCES users(id) ON DELETE SET NULL,
    connected_at           TIMESTAMPTZ,
    disconnected_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    disconnected_at        TIMESTAMPTZ,
    created_by             UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at             TIMESTAMPTZ,
    CONSTRAINT integrations_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT integrations_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT integrations_provider_check CHECK (provider_key ~ '^[a-z][a-z0-9_]{1,39}$'),
    CONSTRAINT integrations_name_check CHECK (length(btrim(display_name)) > 0),
    CONSTRAINT integrations_status_check
        CHECK (status IN ('not_configured', 'awaiting_auth', 'connecting', 'connected', 'syncing',
                          'connection_error', 'auth_expired', 'disconnected', 'suspended')),
    -- 'connected' (e 'syncing', que só se alcança a partir dele) exige um TestConnection real já bem-sucedido.
    CONSTRAINT integrations_connected_needs_verification
        CHECK (status NOT IN ('connected', 'syncing') OR last_verified_at IS NOT NULL),
    CONSTRAINT integrations_interval_check
        CHECK (sync_interval_seconds IS NULL OR sync_interval_seconds >= 300)
);

CREATE UNIQUE INDEX integrations_provider_unique ON integrations (client_id, company_id, provider_key)
    WHERE deleted_at IS NULL;
CREATE INDEX integrations_client_idx ON integrations (client_id, created_at DESC) WHERE deleted_at IS NULL;
CREATE INDEX integrations_due_idx ON integrations (next_sync_at) WHERE status = 'connected' AND deleted_at IS NULL;

CREATE TRIGGER integrations_set_updated_at BEFORE UPDATE ON integrations
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Cofre: o segredo fica cifrado (AES-256-GCM pelo crypto da plataforma) e é apagado na rotação e na
-- revogação. A linha permanece como histórico: tipo, impressão digital curta, quem e quando.
CREATE TABLE integration_credentials (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id         UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    integration_id    UUID NOT NULL,
    kind              TEXT NOT NULL,
    encrypted_payload BYTEA,
    key_version       INT NOT NULL DEFAULT 1,
    fingerprint       CHAR(12) NOT NULL,
    expires_at        TIMESTAMPTZ,
    created_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at        TIMESTAMPTZ,
    revoked_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    revoke_reason     TEXT,
    CONSTRAINT integration_credentials_integration_fk
        FOREIGN KEY (integration_id, client_id) REFERENCES integrations (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT integration_credentials_kind_check
        CHECK (kind IN ('api_key', 'oauth_client', 'oauth_token', 'webhook_secret')),
    CONSTRAINT integration_credentials_fingerprint_check CHECK (fingerprint ~ '^[0-9a-f]{12}$'),
    -- Credencial ativa tem segredo; credencial revogada ou substituída não tem mais.
    CONSTRAINT integration_credentials_payload_check
        CHECK ((revoked_at IS NULL) = (encrypted_payload IS NOT NULL))
);

CREATE UNIQUE INDEX integration_credentials_active_unique ON integration_credentials (integration_id, kind)
    WHERE revoked_at IS NULL;
CREATE INDEX integration_credentials_history_idx ON integration_credentials (integration_id, created_at DESC);

CREATE TABLE integration_syncs (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id         UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    integration_id    UUID NOT NULL,
    sync_type         TEXT NOT NULL,
    trigger_kind      TEXT NOT NULL DEFAULT 'manual',
    status            TEXT NOT NULL DEFAULT 'queued',
    window_from       TIMESTAMPTZ,
    window_to         TIMESTAMPTZ,
    cursor            JSONB NOT NULL DEFAULT '{}'::jsonb,
    attempt           INT NOT NULL DEFAULT 0,
    pages_fetched     INT NOT NULL DEFAULT 0,
    records_fetched   INT NOT NULL DEFAULT 0,
    records_promoted  INT NOT NULL DEFAULT 0,
    records_duplicate INT NOT NULL DEFAULT 0,
    records_updated   INT NOT NULL DEFAULT 0,
    records_conflict  INT NOT NULL DEFAULT 0,
    records_rejected  INT NOT NULL DEFAULT 0,
    error_code        TEXT,
    error_message     TEXT,
    requested_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    started_at        TIMESTAMPTZ,
    finished_at       TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT integration_syncs_integration_fk
        FOREIGN KEY (integration_id, client_id) REFERENCES integrations (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT integration_syncs_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT integration_syncs_type_check CHECK (sync_type IN ('incremental', 'full', 'webhook')),
    CONSTRAINT integration_syncs_trigger_check CHECK (trigger_kind IN ('manual', 'scheduled', 'webhook')),
    CONSTRAINT integration_syncs_status_check
        CHECK (status IN ('queued', 'running', 'partial', 'succeeded', 'failed')),
    CONSTRAINT integration_syncs_window_check
        CHECK (window_from IS NULL OR window_to IS NULL OR window_from <= window_to),
    CONSTRAINT integration_syncs_finished_check
        CHECK (status NOT IN ('succeeded', 'failed') OR finished_at IS NOT NULL)
);

-- Uma única execução viva por conexão: é a trava contra sincronização concorrente.
CREATE UNIQUE INDEX integration_syncs_active_unique ON integration_syncs (integration_id)
    WHERE status IN ('queued', 'running', 'partial');
CREATE INDEX integration_syncs_history_idx ON integration_syncs (integration_id, created_at DESC, id DESC);

CREATE TRIGGER integration_syncs_set_updated_at BEFORE UPDATE ON integration_syncs
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE webhook_events (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id         UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    integration_id    UUID NOT NULL,
    provider_event_id TEXT,
    event_type        TEXT,
    signature_valid   BOOLEAN NOT NULL,
    payload           JSONB,
    payload_hash      CHAR(64) NOT NULL,
    payload_size      INT NOT NULL,
    status            TEXT NOT NULL,
    reason            TEXT,
    remote_ip         INET,
    received_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at      TIMESTAMPTZ,
    CONSTRAINT webhook_events_integration_fk
        FOREIGN KEY (integration_id, client_id) REFERENCES integrations (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT webhook_events_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT webhook_events_status_check
        CHECK (status IN ('received', 'processed', 'ignored', 'failed', 'rejected')),
    -- Evento com assinatura inválida nunca é processado nem tem o corpo guardado.
    CONSTRAINT webhook_events_rejected_check
        CHECK (signature_valid = (status <> 'rejected')),
    CONSTRAINT webhook_events_accepted_check
        CHECK (NOT signature_valid OR (provider_event_id IS NOT NULL AND payload IS NOT NULL)),
    CONSTRAINT webhook_events_hash_check CHECK (payload_hash ~ '^[0-9a-f]{64}$')
);

-- Entrega idempotente: o mesmo evento do provedor entra uma única vez (proteção contra repetição).
CREATE UNIQUE INDEX webhook_events_provider_event_unique ON webhook_events (integration_id, provider_event_id)
    WHERE provider_event_id IS NOT NULL;
CREATE INDEX webhook_events_history_idx ON webhook_events (integration_id, received_at DESC, id DESC);

CREATE OR REPLACE FUNCTION webhook_events_protect() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'registro imutável: DELETE em webhook_events não é permitido'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF NEW.payload IS DISTINCT FROM OLD.payload OR NEW.payload_hash <> OLD.payload_hash
       OR NEW.provider_event_id IS DISTINCT FROM OLD.provider_event_id
       OR NEW.signature_valid <> OLD.signature_valid OR NEW.received_at <> OLD.received_at
       OR NEW.integration_id <> OLD.integration_id OR NEW.client_id <> OLD.client_id THEN
        RAISE EXCEPTION 'registro imutável: o conteúdo recebido de um webhook não pode ser alterado'
            USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER webhook_events_immutable BEFORE UPDATE OR DELETE ON webhook_events
    FOR EACH ROW EXECUTE FUNCTION webhook_events_protect();

-- Tudo que o provedor entregou, como veio, antes de qualquer normalização. Cada versão distinta do
-- mesmo registro externo é uma linha (payload_hash): reler a mesma janela não cria linha nova.
CREATE TABLE integration_records (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id           UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    integration_id      UUID NOT NULL,
    integration_sync_id UUID,
    webhook_event_id    UUID,
    resource            TEXT NOT NULL,
    record_type         TEXT NOT NULL,
    external_id         TEXT NOT NULL,
    payload             JSONB NOT NULL,
    payload_hash        CHAR(64) NOT NULL,
    status              TEXT NOT NULL DEFAULT 'fetched',
    reason              TEXT,
    normalized          JSONB,
    raw_record_id       UUID,
    transaction_id      UUID,
    movement_id         UUID,
    fetched_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at        TIMESTAMPTZ,
    CONSTRAINT integration_records_integration_fk
        FOREIGN KEY (integration_id, client_id) REFERENCES integrations (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT integration_records_sync_fk
        FOREIGN KEY (integration_sync_id, client_id) REFERENCES integration_syncs (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT integration_records_webhook_fk
        FOREIGN KEY (webhook_event_id, client_id) REFERENCES webhook_events (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT integration_records_raw_fk
        FOREIGN KEY (raw_record_id, client_id) REFERENCES raw_records (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT integration_records_transaction_fk
        FOREIGN KEY (transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT integration_records_movement_fk
        FOREIGN KEY (movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT integration_records_version_unique UNIQUE (integration_id, resource, external_id, payload_hash),
    CONSTRAINT integration_records_origin_check
        CHECK (integration_sync_id IS NOT NULL OR webhook_event_id IS NOT NULL),
    CONSTRAINT integration_records_type_check CHECK (record_type IN ('transaction', 'bank_movement')),
    CONSTRAINT integration_records_status_check
        CHECK (status IN ('fetched', 'promoted', 'duplicate', 'updated', 'conflict', 'rejected')),
    CONSTRAINT integration_records_reason_check
        CHECK (status NOT IN ('rejected', 'conflict') OR length(btrim(coalesce(reason, ''))) > 0),
    CONSTRAINT integration_records_hash_check CHECK (payload_hash ~ '^[0-9a-f]{64}$')
);

CREATE INDEX integration_records_sync_idx ON integration_records (integration_sync_id, status)
    WHERE integration_sync_id IS NOT NULL;
CREATE INDEX integration_records_lookup_idx ON integration_records (integration_id, resource, external_id);

CREATE OR REPLACE FUNCTION integration_records_protect() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'registro imutável: DELETE em integration_records não é permitido'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF NEW.payload <> OLD.payload OR NEW.payload_hash <> OLD.payload_hash OR NEW.external_id <> OLD.external_id
       OR NEW.resource <> OLD.resource OR NEW.integration_id <> OLD.integration_id
       OR NEW.client_id <> OLD.client_id OR NEW.fetched_at <> OLD.fetched_at THEN
        RAISE EXCEPTION 'registro imutável: o conteúdo coletado do provedor não pode ser alterado'
            USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER integration_records_immutable BEFORE UPDATE OR DELETE ON integration_records
    FOR EACH ROW EXECUTE FUNCTION integration_records_protect();

DO $$
DECLARE
    t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['integrations', 'integration_credentials', 'integration_syncs', 'webhook_events',
                             'integration_records']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY %I ON %I USING (app_client_scope_allows(client_id)) WITH CHECK (app_client_scope_allows(client_id))',
            t || '_scope', t);
        EXECUTE format('REVOKE DELETE, TRUNCATE ON %I FROM hermes_app', t);
    END LOOP;
END
$$;
