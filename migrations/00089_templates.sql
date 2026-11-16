-- +goose Up
-- Templates bundle what to watch on a kind of device: custom OIDs, custom metric sources, alert
-- rules and variable values. Linking a template to devices, or to a device group, applies all of it.
CREATE TABLE templates (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    description text NOT NULL DEFAULT '' CHECK (length(description) <= 500),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX templates_name ON templates (tenant_id, lower(name));
ALTER TABLE templates ENABLE ROW LEVEL SECURITY;
ALTER TABLE templates FORCE ROW LEVEL SECURITY;
CREATE POLICY templates_tenant ON templates USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- Where a template applies: a device, or every member of a group.
CREATE TABLE template_links (
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    template_id uuid NOT NULL REFERENCES templates (id) ON DELETE CASCADE,
    device_id   uuid REFERENCES devices (id) ON DELETE CASCADE,
    group_id    uuid REFERENCES device_groups (id) ON DELETE CASCADE,
    CHECK ((device_id IS NULL) <> (group_id IS NULL))
);
CREATE UNIQUE INDEX template_links_device ON template_links (template_id, device_id) WHERE device_id IS NOT NULL;
CREATE UNIQUE INDEX template_links_group ON template_links (template_id, group_id) WHERE group_id IS NOT NULL;
CREATE INDEX template_links_device_idx ON template_links (device_id);
ALTER TABLE template_links ENABLE ROW LEVEL SECURITY;
ALTER TABLE template_links FORCE ROW LEVEL SECURITY;
CREATE POLICY template_links_tenant ON template_links USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- Every device a template applies to, directly or through a group. It reads with the asker's rights.
CREATE VIEW template_devices WITH (security_invoker = true) AS
    SELECT l.tenant_id, l.template_id, l.device_id FROM template_links l WHERE l.device_id IS NOT NULL
    UNION
    SELECT l.tenant_id, l.template_id, m.device_id FROM template_links l JOIN device_group_members m ON m.group_id = l.group_id;

CREATE TABLE template_oids (
    tenant_id     uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    template_id   uuid NOT NULL REFERENCES templates (id) ON DELETE CASCADE,
    custom_oid_id uuid NOT NULL REFERENCES custom_oids (id) ON DELETE CASCADE,
    PRIMARY KEY (template_id, custom_oid_id)
);
ALTER TABLE template_oids ENABLE ROW LEVEL SECURITY;
ALTER TABLE template_oids FORCE ROW LEVEL SECURITY;
CREATE POLICY template_oids_tenant ON template_oids USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- A source to read from each of the template's devices. {host} in the address is the device's.
CREATE TABLE template_sources (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    template_id uuid NOT NULL REFERENCES templates (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    kind        text NOT NULL CHECK (kind IN ('json', 'prometheus')),
    url         text NOT NULL CHECK (length(url) BETWEEN 8 AND 2000),
    headers     bytea,
    interval_s  integer NOT NULL DEFAULT 60 CHECK (interval_s BETWEEN 15 AND 86400),
    spec        jsonb NOT NULL DEFAULT '{}',
    UNIQUE (template_id, name)
);
ALTER TABLE template_sources ENABLE ROW LEVEL SECURITY;
ALTER TABLE template_sources FORCE ROW LEVEL SECURITY;
CREATE POLICY template_sources_tenant ON template_sources USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- The copies made on each device. Their names repeat across devices.
ALTER TABLE metric_sources ADD COLUMN template_source_id uuid REFERENCES template_sources (id) ON DELETE CASCADE;
ALTER TABLE metric_sources DROP CONSTRAINT metric_sources_tenant_id_name_key;
CREATE UNIQUE INDEX metric_sources_name ON metric_sources (tenant_id, name) WHERE template_source_id IS NULL;
CREATE UNIQUE INDEX metric_sources_template_device ON metric_sources (template_source_id, device_id) WHERE template_source_id IS NOT NULL;

-- Values for {$NAME} on the template's devices: a device's own field still wins.
CREATE TABLE template_variables (
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    template_id uuid NOT NULL REFERENCES templates (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (name ~ '^[A-Za-z][A-Za-z0-9_.]{0,39}$'),
    value       text NOT NULL CHECK (length(value) BETWEEN 1 AND 200)
);
CREATE UNIQUE INDEX template_variables_name ON template_variables (template_id, lower(name));
ALTER TABLE template_variables ENABLE ROW LEVEL SECURITY;
ALTER TABLE template_variables FORCE ROW LEVEL SECURITY;
CREATE POLICY template_variables_tenant ON template_variables USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- A rule that belongs to a template applies only to the template's devices.
ALTER TABLE alert_rules ADD COLUMN template_id uuid REFERENCES templates (id) ON DELETE CASCADE;

-- +goose Down
ALTER TABLE alert_rules DROP COLUMN template_id;
DROP TABLE template_variables;
DELETE FROM metric_sources WHERE template_source_id IS NOT NULL;
DROP INDEX metric_sources_template_device;
DROP INDEX metric_sources_name;
ALTER TABLE metric_sources DROP COLUMN template_source_id;
ALTER TABLE metric_sources ADD CONSTRAINT metric_sources_tenant_id_name_key UNIQUE (tenant_id, name);
DROP TABLE template_sources;
DROP TABLE template_oids;
DROP VIEW template_devices;
DROP TABLE template_links;
DROP TABLE templates;
