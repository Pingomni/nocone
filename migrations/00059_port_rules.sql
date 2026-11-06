-- +goose Up
-- Rules that leave ports out, or turn their alerts off, on every device at once.
CREATE TABLE port_rules (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    label           text NOT NULL,
    name_pattern    text NOT NULL DEFAULT '',
    descr_pattern   text NOT NULL DEFAULT '',
    if_types        integer[] NOT NULL DEFAULT '{}',
    group_id        uuid REFERENCES device_groups (id) ON DELETE CASCADE,
    action          text NOT NULL CHECK (action IN ('skip', 'mute')),
    created_by_name text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX port_rules_tenant_idx ON port_rules (tenant_id);
ALTER TABLE port_rules ENABLE ROW LEVEL SECURITY;
ALTER TABLE port_rules FORCE ROW LEVEL SECURITY;
CREATE POLICY port_rules_tenant ON port_rules USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- Which rule turned a port's alerts off, so deleting the rule can turn them back on.
ALTER TABLE ports ADD COLUMN ignored_by_rule uuid REFERENCES port_rules (id) ON DELETE SET NULL;
-- Whether rules have looked at a port yet. Ports there now count as seen.
ALTER TABLE ports ADD COLUMN rules_applied boolean NOT NULL DEFAULT true;
ALTER TABLE ports ALTER COLUMN rules_applied SET DEFAULT false;

-- +goose Down
ALTER TABLE ports DROP COLUMN rules_applied;
ALTER TABLE ports DROP COLUMN ignored_by_rule;
DROP TABLE port_rules;
