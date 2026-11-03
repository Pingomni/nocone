-- +goose Up
-- Each distinct configuration a device has had, encrypted because configurations hold passwords.
CREATE TABLE device_configs (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    device_id  uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    digest     bytea NOT NULL,
    sealed     bytea NOT NULL,
    lines      integer NOT NULL,
    added      integer NOT NULL DEFAULT 0,
    removed    integer NOT NULL DEFAULT 0,
    fetched_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX device_configs_device_idx ON device_configs (device_id, fetched_at DESC);
ALTER TABLE device_configs ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_configs FORCE ROW LEVEL SECURITY;
CREATE POLICY device_configs_tenant ON device_configs USING (row_visible(tenant_id) AND device_in_scope(device_id));

-- +goose Down
DROP TABLE device_configs;
