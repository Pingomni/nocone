-- +goose Up
-- A user limited to some devices can be given whole groups or single devices, each with full use
-- of their role or as view only.
ALTER TABLE user_group_access ADD COLUMN view_only boolean NOT NULL DEFAULT false;
CREATE TABLE user_device_access (
    user_id   uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    device_id uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    view_only boolean NOT NULL DEFAULT false,
    PRIMARY KEY (user_id, device_id)
);
CREATE INDEX user_device_access_device_idx ON user_device_access (device_id);

-- The scope may now name devices as well as groups.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION device_in_scope(device uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT current_setting('app.system', true) = 'on'
        OR COALESCE(current_setting('app.device_scope', true), '') = ''
        OR device = ANY (string_to_array(current_setting('app.device_scope', true), ',')::uuid[])
        OR EXISTS (
            SELECT 1 FROM device_group_members m
            WHERE m.device_id = device
              AND m.group_id = ANY (string_to_array(current_setting('app.device_scope', true), ',')::uuid[])
        )
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION device_in_scope(device uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT current_setting('app.system', true) = 'on'
        OR COALESCE(current_setting('app.device_scope', true), '') = ''
        OR EXISTS (
            SELECT 1 FROM device_group_members m
            WHERE m.device_id = device
              AND m.group_id = ANY (string_to_array(current_setting('app.device_scope', true), ',')::uuid[])
        )
$$;
-- +goose StatementEnd
DROP TABLE user_device_access;
ALTER TABLE user_group_access DROP COLUMN view_only;
