-- +goose Up
-- The event log didn't record ports that came and went. These are the ones another table can still
-- prove, each at the time it happened. Ports that returned leave no trace.
SET LOCAL app.system = 'on';
INSERT INTO device_events (tenant_id, device_id, severity, message, at)
SELECT tenant_id, device_id, 'warning',
       'Port ' || name || CASE WHEN if_type = 23 THEN ' session ended' ELSE ' removed' END, deleted_at
FROM deleted_ports WHERE name <> '';

-- +goose Down
SELECT 1;
