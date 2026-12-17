CREATE EXTENSION IF NOT EXISTS pgcrypto;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'hermes_app') THEN
        CREATE ROLE hermes_app NOLOGIN;
    END IF;
END
$$;

GRANT USAGE ON SCHEMA public TO hermes_app;

ALTER DEFAULT PRIVILEGES IN SCHEMA public
    GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO hermes_app;

ALTER DEFAULT PRIVILEGES IN SCHEMA public
    GRANT USAGE, SELECT ON SEQUENCES TO hermes_app;

CREATE TABLE instance_settings (
    key         TEXT PRIMARY KEY,
    value       JSONB NOT NULL,
    updated_by  UUID,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION app_current_user() RETURNS uuid AS $$
    SELECT nullif(current_setting('app.user_id', true), '')::uuid;
$$ LANGUAGE sql STABLE;

CREATE OR REPLACE FUNCTION app_client_scope_allows(target uuid) RETURNS boolean AS $$
    SELECT CASE
        WHEN coalesce(current_setting('app.client_scope', true), '') = 'all' THEN true
        WHEN target IS NULL THEN false
        WHEN coalesce(current_setting('app.client_scope', true), '') = '' THEN false
        ELSE target::text = ANY (string_to_array(current_setting('app.client_scope', true), ','))
    END;
$$ LANGUAGE sql STABLE;

CREATE OR REPLACE FUNCTION app_scope_is_unrestricted() RETURNS boolean AS $$
    SELECT coalesce(current_setting('app.client_scope', true), '') = 'all';
$$ LANGUAGE sql STABLE;

INSERT INTO instance_settings (key, value) VALUES
    ('instance.name', '"LF Gestão Financeira"'::jsonb),
    ('instance.tenancy', '"single"'::jsonb),
    ('reconciliation.amount_tolerance_absolute', '"0.01"'::jsonb),
    ('reconciliation.amount_tolerance_relative', '"0.0001"'::jsonb),
    ('reconciliation.date_window_days', '3'::jsonb),
    ('reconciliation.settlement_window_days', '7'::jsonb),
    ('reconciliation.auto_match_confidence', '"0.90"'::jsonb),
    ('reconciliation.review_confidence_floor', '"0.70"'::jsonb);
