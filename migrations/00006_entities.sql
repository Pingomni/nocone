-- +goose Up
ALTER TABLE devices DROP CONSTRAINT devices_snmp_version_check;
ALTER TABLE devices ADD CONSTRAINT devices_snmp_version_check CHECK (snmp_version IN ('1', '2c', '3'));
ALTER TABLE devices
    ADD COLUMN sys_object_id_seen text NOT NULL DEFAULT '',
    ADD COLUMN profile_id text NOT NULL DEFAULT '',
    ADD COLUMN vendor text NOT NULL DEFAULT '',
    ADD COLUMN device_type text NOT NULL DEFAULT '';

-- Everything a profile collects: sensors, inventory, routing peers, VLANs and more.
CREATE TABLE entities (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    device_id  uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    kind       text NOT NULL,
    key        text NOT NULL,
    name       text NOT NULL DEFAULT '',
    value      double precision,
    unit       text NOT NULL DEFAULT '',
    state      text NOT NULL DEFAULT '' CHECK (state IN ('', 'ok', 'warning', 'critical')),
    state_text text NOT NULL DEFAULT '',
    attrs      jsonb NOT NULL DEFAULT '{}',
    first_seen timestamptz NOT NULL DEFAULT now(),
    last_seen  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (device_id, kind, key)
);
CREATE INDEX entities_tenant_kind_idx ON entities (tenant_id, kind);
CREATE INDEX entities_problem_idx ON entities (tenant_id) WHERE state IN ('warning', 'critical');

ALTER TABLE entities ENABLE ROW LEVEL SECURITY;
ALTER TABLE entities FORCE ROW LEVEL SECURITY;
CREATE POLICY entities_tenant ON entities USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'entity_state'));

-- +goose Down
DELETE FROM alert_rules WHERE kind = 'entity_state';
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use'));
DROP TABLE entities;
ALTER TABLE devices DROP COLUMN device_type, DROP COLUMN vendor, DROP COLUMN profile_id, DROP COLUMN sys_object_id_seen;
ALTER TABLE devices DROP CONSTRAINT devices_snmp_version_check;
ALTER TABLE devices ADD CONSTRAINT devices_snmp_version_check CHECK (snmp_version IN ('2c', '3'));
