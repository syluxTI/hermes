ALTER TABLE clients ENABLE ROW LEVEL SECURITY;
ALTER TABLE clients FORCE ROW LEVEL SECURITY;

CREATE POLICY clients_scope ON clients
    USING (app_client_scope_allows(id))
    WITH CHECK (app_scope_is_unrestricted());

ALTER TABLE companies ENABLE ROW LEVEL SECURITY;
ALTER TABLE companies FORCE ROW LEVEL SECURITY;

CREATE POLICY companies_scope ON companies
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

ALTER TABLE activity_logs ENABLE ROW LEVEL SECURITY;
ALTER TABLE activity_logs FORCE ROW LEVEL SECURITY;

CREATE POLICY activity_logs_scope ON activity_logs
    USING (client_id IS NULL AND app_scope_is_unrestricted() OR app_client_scope_allows(client_id))
    WITH CHECK (client_id IS NULL OR app_client_scope_allows(client_id));

ALTER TABLE notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE notifications FORCE ROW LEVEL SECURITY;

CREATE POLICY notifications_scope ON notifications
    USING (
        user_id = app_current_user()
        OR (client_id IS NULL AND app_scope_is_unrestricted())
        OR app_client_scope_allows(client_id)
    )
    WITH CHECK (client_id IS NULL OR app_client_scope_allows(client_id));

ALTER TABLE tasks ENABLE ROW LEVEL SECURITY;
ALTER TABLE tasks FORCE ROW LEVEL SECURITY;

CREATE POLICY tasks_scope ON tasks
    USING (client_id IS NULL AND app_scope_is_unrestricted() OR app_client_scope_allows(client_id))
    WITH CHECK (client_id IS NULL OR app_client_scope_allows(client_id));
