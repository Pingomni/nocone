-- +goose Up
CREATE TABLE gnmi_targets (
    device_id   uuid PRIMARY KEY REFERENCES devices (id) ON DELETE CASCADE,
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    address     text NOT NULL,
    -- Encrypted like SNMP credentials, as JSON with username and password.
    secret      bytea NOT NULL,
    paths       text[] NOT NULL,
    status      text NOT NULL DEFAULT 'waiting',
    detail      text NOT NULL DEFAULT '',
    last_update timestamptz,
    updated_at  timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE gnmi_targets ENABLE ROW LEVEL SECURITY;
ALTER TABLE gnmi_targets FORCE ROW LEVEL SECURITY;
CREATE POLICY gnmi_targets_tenant ON gnmi_targets USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE gnmi_targets;
