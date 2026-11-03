-- +goose Up
-- A collector polls the devices of one site. Several can serve a site, and any of them
-- can claim its work, which gives failover and rebalancing without a coordinator.
CREATE TABLE collectors (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name         text NOT NULL,
    site         text NOT NULL CHECK (site <> ''),
    token_hash   bytea NOT NULL UNIQUE,
    last_seen_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
CREATE INDEX collectors_tenant_idx ON collectors (tenant_id);
ALTER TABLE collectors ENABLE ROW LEVEL SECURITY;
ALTER TABLE collectors FORCE ROW LEVEL SECURITY;
CREATE POLICY collectors_tenant ON collectors USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- Empty means the server polls it directly.
ALTER TABLE devices ADD COLUMN collector_site text NOT NULL DEFAULT '';
CREATE INDEX devices_site_due_idx ON devices (tenant_id, collector_site, next_poll_at);

ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline'));
SET LOCAL app.system = 'on';
INSERT INTO alert_rules (tenant_id, name, kind, for_seconds, severity)
SELECT id, 'Collector offline', 'collector_offline', 180, 'critical' FROM tenants WHERE alert_rules_seeded;

-- +goose Down
DELETE FROM alert_rules WHERE kind = 'collector_offline';
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'entity_state', 'syslog_match', 'trap_match', 'check_failed'));
DROP INDEX devices_site_due_idx;
ALTER TABLE devices DROP COLUMN collector_site;
DROP TABLE collectors;
