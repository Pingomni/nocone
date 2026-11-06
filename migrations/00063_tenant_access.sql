-- +goose Up
-- A user can be let into tenants other than their own, each with its own role. Like users and
-- sessions, this is read before a tenant is known, so it has no row-level security and every
-- query filters it.
CREATE TABLE user_tenant_access (
    user_id         uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    tenant_id       uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    role            text NOT NULL CHECK (role IN ('admin', 'operator', 'viewer')),
    created_by_name text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, tenant_id)
);
CREATE INDEX user_tenant_access_tenant_idx ON user_tenant_access (tenant_id);
-- The tenant a session is working in, when it isn't the user's own.
ALTER TABLE sessions ADD COLUMN tenant_id uuid REFERENCES tenants (id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE sessions DROP COLUMN tenant_id;
DROP TABLE user_tenant_access;
