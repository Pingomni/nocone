-- +goose Up
-- Fields a tenant adds to its devices, such as owner, contract or rack, and their values.
CREATE TABLE device_fields (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name         text NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('text', 'number', 'date', 'choice', 'link')),
    choices      text[] NOT NULL DEFAULT '{}',
    show_in_list boolean NOT NULL DEFAULT false,
    position     integer NOT NULL DEFAULT 0,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
ALTER TABLE device_fields ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_fields FORCE ROW LEVEL SECURITY;
CREATE POLICY device_fields_tenant ON device_fields USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
-- Values by field id. Kept on the device so lists and rules read them without a join.
ALTER TABLE devices ADD COLUMN custom jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE devices DROP COLUMN custom;
DROP TABLE device_fields;
