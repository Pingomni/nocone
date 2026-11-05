-- +goose Up
-- Services, read from a server over SNMP or from the agent: one rule for one that's down, and one
-- that tells you when one restarted, clearing by itself a while later.
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'port_anomaly', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline', 'checker', 'service_down', 'service_restart'));
SET LOCAL app.system = 'on';
INSERT INTO alert_rules (tenant_id, name, kind, threshold, for_seconds, severity)
SELECT t.id, 'Service down', 'service_down', NULL, 60, 'serious' FROM tenants t WHERE t.alert_rules_seeded;
INSERT INTO alert_rules (tenant_id, name, kind, threshold, for_seconds, severity)
SELECT t.id, 'Service restarted', 'service_restart', NULL, 0, 'warning' FROM tenants t WHERE t.alert_rules_seeded;

-- +goose Down
SET LOCAL app.system = 'on';
DELETE FROM alert_rules WHERE kind IN ('service_down', 'service_restart');
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'port_anomaly', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline', 'checker'));
