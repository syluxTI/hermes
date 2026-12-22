GRANT UPDATE ON ai_runs TO hermes_app;
GRANT INSERT ON ai_proposals TO hermes_app;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'hermes_ai') THEN
        REVOKE hermes_ai FROM hermes_app;
        REVOKE ALL ON ALL TABLES IN SCHEMA public FROM hermes_ai;
        REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM hermes_ai;
        REVOKE USAGE ON SCHEMA public FROM hermes_ai;
        DROP ROLE hermes_ai;
    END IF;
END
$$;
