-- +goose Up
-- The event log didn't record new devices or ports that came and went. These are the ones that
-- other tables can still prove, each at the time it happened. Ports that returned leave no trace.
SET LOCAL app.system = 'on';
INSERT INTO device_events (tenant_id, device_id, severity, message, at)
SELECT d.tenant_id, d.id, 'good', 'Device added to monitoring by ' || a.actor_name, a.at
FROM audit_log a JOIN devices d ON d.tenant_id = a.tenant_id AND d.host = a.target
WHERE a.action = 'device.create' AND a.at >= d.created_at - interval '1 minute';
INSERT INTO device_events (tenant_id, device_id, severity, message, at)
SELECT tenant_id, device_id, 'warning',
       'Port ' || name || CASE WHEN if_type = 23 THEN ' session ended' ELSE ' removed' END, deleted_at
FROM deleted_ports WHERE name <> '';

-- +goose Down
SELECT 1;
