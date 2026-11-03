-- +goose Up
CREATE TABLE maintenance_windows (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name       text NOT NULL,
    starts_at  timestamptz NOT NULL,
    ends_at    timestamptz NOT NULL,
    repeats    text NOT NULL DEFAULT 'none' CHECK (repeats IN ('none', 'daily', 'weekly')),
    -- Neither set means every device in the tenant.
    device_id  uuid REFERENCES devices (id) ON DELETE CASCADE,
    group_id   uuid REFERENCES device_groups (id) ON DELETE CASCADE,
    created_by text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (ends_at > starts_at),
    CHECK (device_id IS NULL OR group_id IS NULL)
);
CREATE INDEX maintenance_windows_tenant_idx ON maintenance_windows (tenant_id);
ALTER TABLE maintenance_windows ENABLE ROW LEVEL SECURITY;
ALTER TABLE maintenance_windows FORCE ROW LEVEL SECURITY;
CREATE POLICY maintenance_windows_tenant ON maintenance_windows USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE maintenance_windows;
