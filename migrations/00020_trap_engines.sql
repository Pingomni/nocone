-- +goose Up
-- The newest signed time seen from each SNMPv3 sender, so that an old captured trap can't be replayed,
-- even after a restart. Changing a device's credentials clears its rows.
CREATE TABLE trap_engines (
    device_id   uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    engine_id   bytea NOT NULL,
    boots       bigint NOT NULL,
    engine_time bigint NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (device_id, engine_id)
);
ALTER TABLE trap_engines ENABLE ROW LEVEL SECURITY;
ALTER TABLE trap_engines FORCE ROW LEVEL SECURITY;
CREATE POLICY trap_engines_tenant ON trap_engines USING (row_visible(tenant_id) AND device_in_scope(device_id));

-- +goose Down
DROP TABLE trap_engines;
