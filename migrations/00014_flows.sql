-- +goose Up
-- A device's top conversations for each minute, with the rest added up in one row. Whole flows
-- aren't kept, so that a busy network can't fill the database.
CREATE TABLE flow_minutes (
    tenant_id uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    device_id uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    minute    timestamptz NOT NULL,
    src       text NOT NULL,
    dst       text NOT NULL,
    protocol  integer NOT NULL,
    dst_port  integer NOT NULL,
    bytes     bigint NOT NULL,
    packets   bigint NOT NULL,
    PRIMARY KEY (device_id, minute, src, dst, protocol, dst_port)
);
CREATE INDEX flow_minutes_minute_idx ON flow_minutes (minute);
ALTER TABLE flow_minutes ENABLE ROW LEVEL SECURITY;
ALTER TABLE flow_minutes FORCE ROW LEVEL SECURITY;
CREATE POLICY flow_minutes_tenant ON flow_minutes USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE flow_minutes;
