DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'hermes_app') THEN
        REVOKE MAINTAIN ON raw_records FROM hermes_app;
    END IF;
END $$;
