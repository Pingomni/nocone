-- +goose Up
-- Ports that have gone from their device. The ID is the port's own, because its graphs are stored
-- under it, so a port that comes back picks up its history.
CREATE TABLE deleted_ports (
    id         uuid PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    device_id  uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    if_index   integer NOT NULL,
    name       text NOT NULL,
    alias      text NOT NULL DEFAULT '',
    if_type    integer NOT NULL DEFAULT 0,
    speed_bps  bigint NOT NULL DEFAULT 0,
    mac        text NOT NULL DEFAULT '',
    mtu        integer NOT NULL DEFAULT 0,
    deleted_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX deleted_ports_device_idx ON deleted_ports (device_id, name, deleted_at DESC);
CREATE INDEX deleted_ports_age_idx ON deleted_ports (deleted_at);
ALTER TABLE deleted_ports ENABLE ROW LEVEL SECURITY;
ALTER TABLE deleted_ports FORCE ROW LEVEL SECURITY;
CREATE POLICY deleted_ports_tenant ON deleted_ports USING (row_visible(tenant_id) AND device_in_scope(device_id));

-- +goose Down
DROP TABLE deleted_ports;
