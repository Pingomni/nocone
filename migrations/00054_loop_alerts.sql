-- +goose Up
-- An alert, and so a notification, when Problems finds a switching or routing loop.
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'port_anomaly', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline', 'checker', 'service_down', 'service_restart', 'loop_detected'));
SET LOCAL app.system = 'on';
INSERT INTO alert_rules (tenant_id, name, kind, threshold, for_seconds, severity)
SELECT t.id, 'Network loop', 'loop_detected', NULL, 0, 'critical' FROM tenants t WHERE t.alert_rules_seeded;

-- +goose Down
SET LOCAL app.system = 'on';
DELETE FROM alert_rules WHERE kind = 'loop_detected';
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'port_anomaly', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline', 'checker', 'service_down', 'service_restart'));
