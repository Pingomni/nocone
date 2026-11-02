-- +goose Up
CREATE TABLE api_tokens (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         text NOT NULL,
    token_hash   bytea NOT NULL UNIQUE,
    read_only    boolean NOT NULL DEFAULT true,
    expires_at   timestamptz,
    last_used_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX api_tokens_user_idx ON api_tokens (user_id);

CREATE TABLE device_groups (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
CREATE TABLE device_group_members (
    group_id  uuid NOT NULL REFERENCES device_groups (id) ON DELETE CASCADE,
    device_id uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, device_id)
);
CREATE INDEX device_group_members_device_idx ON device_group_members (device_id);
-- A scoped user sees only the devices in their groups. Others see the whole tenant.
ALTER TABLE users ADD COLUMN scoped boolean NOT NULL DEFAULT false;
CREATE TABLE user_group_access (
    user_id  uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    group_id uuid NOT NULL REFERENCES device_groups (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, group_id)
);

ALTER TABLE device_groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_groups FORCE ROW LEVEL SECURITY;
CREATE POLICY device_groups_tenant ON device_groups USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE device_group_members ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_group_members FORCE ROW LEVEL SECURITY;
CREATE POLICY device_group_members_tenant ON device_group_members USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose StatementBegin
-- The device scope lives in the database so that every query obeys it, including ones written later.
CREATE FUNCTION device_in_scope(device uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT current_setting('app.system', true) = 'on'
        OR COALESCE(current_setting('app.device_scope', true), '') = ''
        OR EXISTS (
            SELECT 1 FROM device_group_members m
            WHERE m.device_id = device
              AND m.group_id = ANY (string_to_array(current_setting('app.device_scope', true), ',')::uuid[])
        )
$$;
-- +goose StatementEnd

DROP POLICY devices_tenant ON devices;
CREATE POLICY devices_tenant ON devices USING (row_visible(tenant_id) AND device_in_scope(id)) WITH CHECK (row_visible(tenant_id));
DROP POLICY ports_tenant ON ports;
CREATE POLICY ports_tenant ON ports USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));
DROP POLICY device_events_tenant ON device_events;
CREATE POLICY device_events_tenant ON device_events USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));
DROP POLICY entities_tenant ON entities;
CREATE POLICY entities_tenant ON entities USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));
DROP POLICY alerts_tenant ON alerts;
CREATE POLICY alerts_tenant ON alerts USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP POLICY alerts_tenant ON alerts;
CREATE POLICY alerts_tenant ON alerts USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
DROP POLICY entities_tenant ON entities;
CREATE POLICY entities_tenant ON entities USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
DROP POLICY device_events_tenant ON device_events;
CREATE POLICY device_events_tenant ON device_events USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
DROP POLICY ports_tenant ON ports;
CREATE POLICY ports_tenant ON ports USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
DROP POLICY devices_tenant ON devices;
CREATE POLICY devices_tenant ON devices USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
DROP FUNCTION device_in_scope(uuid);
DROP TABLE user_group_access;
ALTER TABLE users DROP COLUMN scoped;
DROP TABLE device_group_members;
DROP TABLE device_groups;
DROP TABLE api_tokens;
