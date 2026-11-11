-- +goose Up
-- Rules that every backed-up device configuration is checked against: a line that must be there,
-- or one that must not. A device whose latest configuration breaks a rule has a finding, and
-- raises an alert, until the configuration is put right or the rule is changed.
CREATE TABLE config_rules (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    -- require: some line must match. forbid: no line may.
    kind       text NOT NULL CHECK (kind IN ('require', 'forbid')),
    -- text: the pattern is found anywhere in a line. regex: a regular expression, tried on each line.
    match      text NOT NULL CHECK (match IN ('text', 'regex')),
    pattern    text NOT NULL CHECK (length(pattern) BETWEEN 1 AND 300),
    -- Only the devices of this group, or every device when NULL.
    group_id   uuid REFERENCES device_groups (id) ON DELETE CASCADE,
    enabled    boolean NOT NULL DEFAULT true,
    created_by text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
ALTER TABLE config_rules ENABLE ROW LEVEL SECURITY;
ALTER TABLE config_rules FORCE ROW LEVEL SECURITY;
CREATE POLICY config_rules_tenant ON config_rules USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

CREATE TABLE config_findings (
    rule_id    uuid NOT NULL REFERENCES config_rules (id) ON DELETE CASCADE,
    device_id  uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    -- The first line that breaks a forbid rule; 0 for a require rule, where the line is missing.
    line       integer NOT NULL DEFAULT 0,
    since      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (rule_id, device_id)
);
CREATE INDEX config_findings_device_idx ON config_findings (device_id);
ALTER TABLE config_findings ENABLE ROW LEVEL SECURITY;
ALTER TABLE config_findings FORCE ROW LEVEL SECURITY;
CREATE POLICY config_findings_tenant ON config_findings USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));

ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'port_anomaly', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline', 'checker', 'service_down', 'service_restart', 'loop_detected', 'ddos', 'config_rule'));
SET LOCAL app.system = 'on';
INSERT INTO alert_rules (tenant_id, name, kind, threshold, for_seconds, severity)
SELECT t.id, 'Configuration breaks a rule', 'config_rule', NULL, 0, 'serious' FROM tenants t WHERE t.alert_rules_seeded;

-- +goose Down
SET LOCAL app.system = 'on';
DELETE FROM alert_rules WHERE kind = 'config_rule';
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'port_anomaly', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline', 'checker', 'service_down', 'service_restart', 'loop_detected', 'ddos'));
DROP TABLE config_findings;
DROP TABLE config_rules;
