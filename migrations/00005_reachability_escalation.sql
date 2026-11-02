-- +goose Up
ALTER TABLE devices DROP CONSTRAINT devices_status_check;
ALTER TABLE devices ADD CONSTRAINT devices_status_check CHECK (status IN ('unknown', 'up', 'snmp_down', 'down'));
ALTER TABLE devices ADD COLUMN parent_id uuid REFERENCES devices (id) ON DELETE SET NULL;
ALTER TABLE devices ADD COLUMN latency_ms real;
CREATE INDEX devices_parent_idx ON devices (parent_id);

ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use'));
ALTER TABLE alert_rules ADD COLUMN escalate_after_s integer NOT NULL DEFAULT 0 CHECK (escalate_after_s BETWEEN 0 AND 604800);
ALTER TABLE alerts ADD COLUMN last_escalated_at timestamptz;

ALTER TABLE notification_channels ADD COLUMN escalation_only boolean NOT NULL DEFAULT false;
ALTER TABLE notifications DROP CONSTRAINT notifications_event_check;
ALTER TABLE notifications ADD CONSTRAINT notifications_event_check CHECK (event IN ('firing', 'resolved', 'escalated'));

-- +goose Down
ALTER TABLE notifications DROP CONSTRAINT notifications_event_check;
DELETE FROM notifications WHERE event = 'escalated';
ALTER TABLE notifications ADD CONSTRAINT notifications_event_check CHECK (event IN ('firing', 'resolved'));
ALTER TABLE notification_channels DROP COLUMN escalation_only;
ALTER TABLE alerts DROP COLUMN last_escalated_at;
ALTER TABLE alert_rules DROP COLUMN escalate_after_s;
DELETE FROM alert_rules WHERE kind = 'snmp_down';
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'device_cpu', 'port_down', 'port_use'));
DROP INDEX devices_parent_idx;
ALTER TABLE devices DROP COLUMN latency_ms;
ALTER TABLE devices DROP COLUMN parent_id;
UPDATE devices SET status = 'down' WHERE status = 'snmp_down';
ALTER TABLE devices DROP CONSTRAINT devices_status_check;
ALTER TABLE devices ADD CONSTRAINT devices_status_check CHECK (status IN ('unknown', 'up', 'down'));
