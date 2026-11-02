-- +goose Up
-- Partitioned by day so that retention can drop a whole day at once instead of deleting row by row.
CREATE TABLE syslog_messages (
    id        bigserial,
    tenant_id uuid NOT NULL,
    device_id uuid NOT NULL,
    source    text NOT NULL,
    facility  integer NOT NULL,
    severity  integer NOT NULL,
    app       text NOT NULL DEFAULT '',
    message   text NOT NULL,
    at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);
CREATE INDEX syslog_messages_tenant_at_idx ON syslog_messages (tenant_id, at DESC);
CREATE INDEX syslog_messages_device_at_idx ON syslog_messages (device_id, at DESC);
ALTER TABLE syslog_messages ENABLE ROW LEVEL SECURITY;
ALTER TABLE syslog_messages FORCE ROW LEVEL SECURITY;
CREATE POLICY syslog_messages_tenant ON syslog_messages USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));

CREATE TABLE snmp_traps (
    id        bigserial PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    device_id uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    source    text NOT NULL,
    trap_oid  text NOT NULL,
    vars      jsonb NOT NULL DEFAULT '{}',
    at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX snmp_traps_tenant_at_idx ON snmp_traps (tenant_id, at DESC);
ALTER TABLE snmp_traps ENABLE ROW LEVEL SECURITY;
ALTER TABLE snmp_traps FORCE ROW LEVEL SECURITY;
CREATE POLICY snmp_traps_tenant ON snmp_traps USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));

CREATE TABLE service_checks (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name          text NOT NULL,
    kind          text NOT NULL CHECK (kind IN ('http', 'tcp', 'dns', 'tls')),
    target        text NOT NULL,
    interval_s    integer NOT NULL DEFAULT 60 CHECK (interval_s BETWEEN 10 AND 86400),
    expect        text NOT NULL DEFAULT '',
    next_run_at   timestamptz NOT NULL DEFAULT now(),
    status        text NOT NULL DEFAULT 'unknown' CHECK (status IN ('unknown', 'ok', 'failed')),
    detail        text NOT NULL DEFAULT '',
    latency_ms    real,
    cert_expires  timestamptz,
    last_run_at   timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX service_checks_due_idx ON service_checks (next_run_at);
ALTER TABLE service_checks ENABLE ROW LEVEL SECURITY;
ALTER TABLE service_checks FORCE ROW LEVEL SECURITY;
CREATE POLICY service_checks_tenant ON service_checks USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

ALTER TABLE alert_rules ADD COLUMN pattern text NOT NULL DEFAULT '';
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'entity_state', 'syslog_match', 'trap_match', 'check_failed'));
-- A service check has no device, so its alerts need one to be optional.
ALTER TABLE alerts ALTER COLUMN device_id DROP NOT NULL;

-- +goose Down
DELETE FROM alerts WHERE device_id IS NULL;
ALTER TABLE alerts ALTER COLUMN device_id SET NOT NULL;
DELETE FROM alert_rules WHERE kind IN ('syslog_match', 'trap_match', 'check_failed');
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'entity_state'));
ALTER TABLE alert_rules DROP COLUMN pattern;
DROP TABLE service_checks;
DROP TABLE snmp_traps;
DROP TABLE syslog_messages;
