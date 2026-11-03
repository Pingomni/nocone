-- +goose Up
CREATE TABLE dashboards (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    owner_id   uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       text NOT NULL,
    shared     boolean NOT NULL DEFAULT false,
    layout     jsonb NOT NULL DEFAULT '[]',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX dashboards_tenant_idx ON dashboards (tenant_id);
ALTER TABLE dashboards ENABLE ROW LEVEL SECURITY;
ALTER TABLE dashboards FORCE ROW LEVEL SECURITY;
CREATE POLICY dashboards_tenant ON dashboards USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- Everyone's one saved layout becomes their first dashboard.
SET LOCAL app.system = 'on';
INSERT INTO dashboards (tenant_id, owner_id, name, layout)
SELECT tenant_id, id, 'My dashboard', dashboard FROM users WHERE dashboard <> '[]';

-- +goose Down
DROP TABLE dashboards;
