-- +goose Up
-- Detaching audit rows from a deleted tenant is the only update the log allows. It happens when a
-- tenant is deleted, which runs as the system, so a tenant's own session can no longer detach rows,
-- its own or anyone else's.
DROP POLICY audit_log_tenant_detach ON audit_log;
CREATE POLICY audit_log_tenant_detach ON audit_log FOR UPDATE
    USING (current_setting('app.system', true) = 'on') WITH CHECK (tenant_id IS NULL);

-- +goose Down
DROP POLICY audit_log_tenant_detach ON audit_log;
CREATE POLICY audit_log_tenant_detach ON audit_log FOR UPDATE USING (true) WITH CHECK (tenant_id IS NULL);
