CREATE TABLE activity_logs (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id     UUID REFERENCES clients(id) ON DELETE SET NULL,
    actor_user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    actor_type    TEXT NOT NULL DEFAULT 'user',
    action        TEXT NOT NULL,
    entity_type   TEXT NOT NULL,
    entity_id     TEXT,
    before        JSONB,
    after         JSONB,
    ip            INET,
    user_agent    TEXT,
    request_id    TEXT,
    occurred_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT activity_logs_actor_type_check CHECK (actor_type IN ('user', 'system', 'worker', 'integration', 'ai'))
);

CREATE INDEX activity_logs_entity_idx ON activity_logs (entity_type, entity_id, occurred_at DESC);
CREATE INDEX activity_logs_actor_idx ON activity_logs (actor_user_id, occurred_at DESC);
CREATE INDEX activity_logs_client_idx ON activity_logs (client_id, occurred_at DESC);
CREATE INDEX activity_logs_action_idx ON activity_logs (action, occurred_at DESC);

REVOKE UPDATE, DELETE, TRUNCATE ON activity_logs FROM hermes_app;

CREATE TABLE tasks (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id           UUID REFERENCES clients(id) ON DELETE SET NULL,
    queue               TEXT NOT NULL,
    task_type           TEXT NOT NULL,
    payload             JSONB NOT NULL DEFAULT '{}'::jsonb,
    status              TEXT NOT NULL DEFAULT 'queued',
    attempts            INT NOT NULL DEFAULT 0,
    max_attempts        INT NOT NULL DEFAULT 5,
    last_error          TEXT,
    scheduled_for       TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at          TIMESTAMPTZ,
    finished_at         TIMESTAMPTZ,
    idempotency_key     TEXT,
    lock_token          TEXT,
    assigned_to_user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    due_date            TIMESTAMPTZ,
    priority            INT NOT NULL DEFAULT 100,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT tasks_status_check CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'dead_letter'))
);

CREATE INDEX tasks_dispatch_idx ON tasks (queue, status, scheduled_for);
CREATE UNIQUE INDEX tasks_idempotency_unique ON tasks (queue, idempotency_key) WHERE idempotency_key IS NOT NULL;

CREATE TRIGGER tasks_set_updated_at BEFORE UPDATE ON tasks
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE notifications (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id   UUID REFERENCES clients(id) ON DELETE CASCADE,
    user_id     UUID REFERENCES users(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL,
    severity    TEXT NOT NULL DEFAULT 'info',
    title       TEXT NOT NULL,
    body        TEXT NOT NULL DEFAULT '',
    link        TEXT,
    entity_type TEXT,
    entity_id   TEXT,
    read_at     TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT notifications_severity_check CHECK (severity IN ('info', 'warning', 'critical'))
);

CREATE INDEX notifications_user_idx ON notifications (user_id, read_at, created_at DESC);
