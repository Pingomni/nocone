-- +goose Up
-- A custom role grants actions on top of what a viewer can do. Administrator-only work, such as
-- users and notification channels, can't be granted, so it can't be given away by accident.
CREATE TABLE roles (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name        text NOT NULL,
    permissions text[] NOT NULL DEFAULT '{}',
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
ALTER TABLE roles ENABLE ROW LEVEL SECURITY;
ALTER TABLE roles FORCE ROW LEVEL SECURITY;
CREATE POLICY roles_tenant ON roles USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE users ADD COLUMN custom_role_id uuid REFERENCES roles (id) ON DELETE SET NULL;
-- May create and list tenants, across the whole installation. Only the command line can grant it.
ALTER TABLE users ADD COLUMN platform_admin boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE users DROP COLUMN platform_admin;
ALTER TABLE users DROP COLUMN custom_role_id;
DROP TABLE roles;
