-- +goose Up
CREATE TABLE report_schedules (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    report      text NOT NULL CHECK (report IN ('availability', 'capacity', 'billing')),
    days        integer NOT NULL CHECK (days BETWEEN 1 AND 400),
    frequency   text NOT NULL CHECK (frequency IN ('daily', 'weekly', 'monthly')),
    channel_id  uuid NOT NULL REFERENCES notification_channels (id) ON DELETE CASCADE,
    next_run_at timestamptz NOT NULL,
    last_run_at timestamptz,
    last_error  text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX report_schedules_due_idx ON report_schedules (next_run_at);
ALTER TABLE report_schedules ENABLE ROW LEVEL SECURITY;
ALTER TABLE report_schedules FORCE ROW LEVEL SECURITY;
CREATE POLICY report_schedules_tenant ON report_schedules USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- A running average and variance of each port's traffic, updated by every poll, so that
-- unusual traffic can be recognised without querying months of history.
ALTER TABLE ports
    ADD COLUMN baseline_mean double precision NOT NULL DEFAULT 0,
    ADD COLUMN baseline_var double precision NOT NULL DEFAULT 0,
    ADD COLUMN baseline_samples integer NOT NULL DEFAULT 0;

ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline', 'port_anomaly'));

-- +goose Down
DELETE FROM alert_rules WHERE kind = 'port_anomaly';
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline'));
ALTER TABLE ports DROP COLUMN baseline_mean, DROP COLUMN baseline_var, DROP COLUMN baseline_samples;
DROP TABLE report_schedules;
