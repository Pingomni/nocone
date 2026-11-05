-- +goose Up
-- Any SNMP value someone wants graphed, defined once and read from the devices it's added to. Each
-- reading is stored as an entity of kind 'custom', so graphs, history, limits and checkers apply.
CREATE TABLE custom_oids (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name        text NOT NULL,
    oid         text NOT NULL,
    counter     boolean NOT NULL DEFAULT false,
    unit        text NOT NULL DEFAULT '',
    scale       double precision NOT NULL DEFAULT 1,
    description text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
CREATE TABLE device_custom_oids (
    tenant_id     uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    device_id     uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    custom_oid_id uuid NOT NULL REFERENCES custom_oids (id) ON DELETE CASCADE,
    PRIMARY KEY (device_id, custom_oid_id)
);
CREATE INDEX device_custom_oids_oid_idx ON device_custom_oids (custom_oid_id);
ALTER TABLE custom_oids ENABLE ROW LEVEL SECURITY;
ALTER TABLE custom_oids FORCE ROW LEVEL SECURITY;
CREATE POLICY custom_oids_tenant ON custom_oids USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE device_custom_oids ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_custom_oids FORCE ROW LEVEL SECURITY;
CREATE POLICY device_custom_oids_tenant ON device_custom_oids USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE device_custom_oids;
DROP TABLE custom_oids;
