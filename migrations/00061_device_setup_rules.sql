-- +goose Up
-- Rules that finish setting up a device after its first poll.
CREATE TABLE device_setup_rules (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id         uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    label             text NOT NULL,
    rules             jsonb NOT NULL,
    match_any         boolean NOT NULL DEFAULT false,
    poll_interval_s   integer CHECK (poll_interval_s BETWEEN 5 AND 3600),
    parent_id         uuid REFERENCES devices (id) ON DELETE SET NULL,
    notes             text,
    maintenance_hours integer CHECK (maintenance_hours BETWEEN 1 AND 720),
    applied           integer NOT NULL DEFAULT 0,
    created_by_name   text NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX device_setup_rules_tenant_idx ON device_setup_rules (tenant_id);
ALTER TABLE device_setup_rules ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_setup_rules FORCE ROW LEVEL SECURITY;
CREATE POLICY device_setup_rules_tenant ON device_setup_rules USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- Whether setup rules have run for a device. Devices there now count as set up.
ALTER TABLE devices ADD COLUMN set_up boolean NOT NULL DEFAULT true;
ALTER TABLE devices ALTER COLUMN set_up SET DEFAULT false;

-- +goose Down
ALTER TABLE devices DROP COLUMN set_up;
DROP TABLE device_setup_rules;
