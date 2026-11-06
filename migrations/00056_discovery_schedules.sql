-- +goose Up
-- Scans that repeat on their own, so new devices on a network are added without anyone asking.
-- The SNMP credentials to try are sealed with the server's key, like a device's.
CREATE TABLE discovery_schedules (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    target          text NOT NULL, -- an address or range, or 'neighbours'
    port            integer NOT NULL DEFAULT 161 CHECK (port BETWEEN 1 AND 65535),
    credentials     bytea NOT NULL,
    poll_interval_s integer NOT NULL DEFAULT 0,
    every_minutes   integer NOT NULL DEFAULT 60 CHECK (every_minutes BETWEEN 15 AND 10080),
    enabled         boolean NOT NULL DEFAULT true,
    created_by      uuid REFERENCES users (id) ON DELETE SET NULL,
    created_by_name text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_run_at     timestamptz,
    last_job_id     uuid
);
CREATE INDEX discovery_schedules_tenant_idx ON discovery_schedules (tenant_id);
ALTER TABLE discovery_schedules ENABLE ROW LEVEL SECURITY;
ALTER TABLE discovery_schedules FORCE ROW LEVEL SECURITY;
CREATE POLICY discovery_schedules_tenant ON discovery_schedules USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

ALTER TABLE discovery_jobs ADD COLUMN schedule_id uuid REFERENCES discovery_schedules (id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE discovery_jobs DROP COLUMN schedule_id;
DROP TABLE discovery_schedules;
