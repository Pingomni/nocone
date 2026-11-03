-- +goose Up
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'port_anomaly', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline', 'checker'));
ALTER TABLE alert_rules
    ADD COLUMN entity_type   text NOT NULL DEFAULT '',
    ADD COLUMN conditions    jsonb NOT NULL DEFAULT '[]',
    ADD COLUMN match_all     boolean NOT NULL DEFAULT true,
    ADD COLUMN associations  jsonb NOT NULL DEFAULT '[]',
    ADD COLUMN message       text NOT NULL DEFAULT '',
    ADD COLUMN send_recovery boolean NOT NULL DEFAULT true,
    ADD COLUMN channel_ids   text[] NOT NULL DEFAULT '{}';

ALTER TABLE alerts
    ADD COLUMN details          jsonb NOT NULL DEFAULT '[]',
    ADD COLUMN ignored_until    timestamptz,
    ADD COLUMN ignored_until_ok boolean NOT NULL DEFAULT false;

-- Limits someone chose for one reading. The poller's updates leave these alone.
ALTER TABLE entities
    ADD COLUMN limit_low  double precision,
    ADD COLUMN limit_high double precision,
    ADD COLUMN ignored    boolean NOT NULL DEFAULT false;

ALTER TABLE ports
    ADD COLUMN in_errors_rate    double precision NOT NULL DEFAULT 0,
    ADD COLUMN out_errors_rate   double precision NOT NULL DEFAULT 0,
    ADD COLUMN in_discards_rate  double precision NOT NULL DEFAULT 0,
    ADD COLUMN out_discards_rate double precision NOT NULL DEFAULT 0;

-- Fires only for readings someone has set limits on, so it's quiet until then.
SET LOCAL app.system = 'on';
INSERT INTO alert_rules (tenant_id, name, kind, for_seconds, severity, entity_type, conditions, match_all)
SELECT id, 'Reading outside its limits', 'checker', 120, 'serious', 'sensor',
    '[{"metric":"value","op":"gt","value":"@limit_high"},{"metric":"value","op":"lt","value":"@limit_low"}]', false
FROM tenants WHERE alert_rules_seeded;

-- +goose Down
SET LOCAL app.system = 'on';
DELETE FROM alert_rules WHERE kind = 'checker';
ALTER TABLE ports DROP COLUMN in_errors_rate, DROP COLUMN out_errors_rate, DROP COLUMN in_discards_rate, DROP COLUMN out_discards_rate;
ALTER TABLE entities DROP COLUMN limit_low, DROP COLUMN limit_high, DROP COLUMN ignored;
ALTER TABLE alerts DROP COLUMN details, DROP COLUMN ignored_until, DROP COLUMN ignored_until_ok;
ALTER TABLE alert_rules DROP COLUMN entity_type, DROP COLUMN conditions, DROP COLUMN match_all, DROP COLUMN associations, DROP COLUMN message, DROP COLUMN send_recovery, DROP COLUMN channel_ids;
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'port_anomaly', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline'));
