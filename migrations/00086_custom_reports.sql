-- +goose Up
-- Reports people put together themselves: one row per device or per port, the columns they chose,
-- for all devices, a device group or a chosen few, sorted as they like. Saved for the whole
-- tenant, run for any period, and sent on a schedule like the built-in ones.
CREATE TABLE custom_reports (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    level      text NOT NULL CHECK (level IN ('device', 'port')),
    columns    text[] NOT NULL CHECK (cardinality(columns) BETWEEN 1 AND 20),
    group_id   uuid REFERENCES device_groups (id) ON DELETE SET NULL,
    device_ids uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(device_ids) <= 500),
    -- For a port report: only ports whose name or description contains this.
    port_match text NOT NULL DEFAULT '' CHECK (length(port_match) <= 100),
    sort_by    text NOT NULL DEFAULT '',
    sort_desc  boolean NOT NULL DEFAULT true,
    row_limit  integer NOT NULL DEFAULT 500 CHECK (row_limit BETWEEN 1 AND 5000),
    days       integer NOT NULL DEFAULT 30 CHECK (days BETWEEN 1 AND 400),
    created_by text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
ALTER TABLE custom_reports ENABLE ROW LEVEL SECURITY;
ALTER TABLE custom_reports FORCE ROW LEVEL SECURITY;
CREATE POLICY custom_reports_tenant ON custom_reports USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

ALTER TABLE report_schedules ADD COLUMN custom_report_id uuid REFERENCES custom_reports (id) ON DELETE CASCADE;
ALTER TABLE report_schedules DROP CONSTRAINT report_schedules_report_check;
ALTER TABLE report_schedules ADD CONSTRAINT report_schedules_report_check CHECK (
    report IN ('summary', 'availability', 'capacity', 'billing') AND custom_report_id IS NULL
    OR report = 'custom' AND custom_report_id IS NOT NULL);

-- +goose Down
DELETE FROM report_schedules WHERE report = 'custom';
ALTER TABLE report_schedules DROP CONSTRAINT report_schedules_report_check;
ALTER TABLE report_schedules ADD CONSTRAINT report_schedules_report_check CHECK (report IN ('summary', 'availability', 'capacity', 'billing'));
ALTER TABLE report_schedules DROP COLUMN custom_report_id;
DROP TABLE custom_reports;
