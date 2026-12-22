CREATE TABLE reports (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id        UUID REFERENCES clients(id) ON DELETE RESTRICT,
    company_id       UUID REFERENCES companies(id) ON DELETE RESTRICT,
    report_type      TEXT NOT NULL,
    format           TEXT NOT NULL,
    parameters       JSONB NOT NULL DEFAULT '{}'::jsonb,
    filters          JSONB NOT NULL DEFAULT '{}'::jsonb,
    sources          JSONB NOT NULL DEFAULT '[]'::jsonb,
    methodology      TEXT NOT NULL,
    limitations      TEXT NOT NULL,
    notes            TEXT,
    period_start     DATE,
    period_end       DATE,
    status           TEXT NOT NULL DEFAULT 'queued',
    row_count        INT,
    storage_key      TEXT,
    file_name        TEXT,
    file_size        BIGINT,
    checksum_sha256  CHAR(64),
    failure_reason   TEXT,
    scope_all        BOOLEAN NOT NULL DEFAULT false,
    scope_client_ids UUID[] NOT NULL DEFAULT '{}',
    generated_by     UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    requested_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    generated_at     TIMESTAMPTZ,
    expires_at       TIMESTAMPTZ,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT reports_type_check
        CHECK (report_type IN ('transactions', 'financial_movements', 'payment_fees', 'staging_records')),
    CONSTRAINT reports_format_check CHECK (format IN ('csv', 'xlsx', 'pdf')),
    CONSTRAINT reports_status_check CHECK (status IN ('queued', 'running', 'ready', 'failed', 'expired')),
    CONSTRAINT reports_ready_check
        CHECK (status <> 'ready' OR (storage_key IS NOT NULL AND generated_at IS NOT NULL AND row_count IS NOT NULL)),
    CONSTRAINT reports_methodology_check CHECK (length(btrim(methodology)) > 0),
    CONSTRAINT reports_limitations_check CHECK (length(btrim(limitations)) > 0)
);

CREATE INDEX reports_owner_idx ON reports (generated_by, requested_at DESC);
CREATE INDEX reports_client_idx ON reports (client_id, requested_at DESC) WHERE client_id IS NOT NULL;
CREATE INDEX reports_status_idx ON reports (status, requested_at);

CREATE TRIGGER reports_set_updated_at BEFORE UPDATE ON reports
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE reports ENABLE ROW LEVEL SECURITY;
ALTER TABLE reports FORCE ROW LEVEL SECURITY;

CREATE POLICY reports_scope ON reports
    USING (
        generated_by = app_current_user()
        OR app_scope_is_unrestricted()
        OR (client_id IS NOT NULL AND app_client_scope_allows(client_id))
    )
    WITH CHECK (
        (generated_by = app_current_user() OR app_scope_is_unrestricted())
        AND (client_id IS NULL OR app_client_scope_allows(client_id))
    );

REVOKE TRUNCATE ON reports FROM hermes_app;

INSERT INTO permissions (key, module, description) VALUES
    ('notifications.read', 'notifications', 'Visualizar notificações')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key = 'notifications.read'
ON CONFLICT DO NOTHING;

INSERT INTO instance_settings (key, value) VALUES
    ('ingestion.ocr_min_confidence', '"0.85"'::jsonb),
    ('ingestion.identity_tolerance', '"0.01"'::jsonb),
    ('ingestion.preview_rows', '50'::jsonb),
    ('reports.expiration_days', '30'::jsonb)
ON CONFLICT (key) DO NOTHING;
