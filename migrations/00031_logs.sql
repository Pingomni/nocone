-- +goose Up
-- What kind of thing an event is, worked out from its text, for filtering the event log.
ALTER TABLE device_events ADD COLUMN category text GENERATED ALWAYS AS (
    CASE
        WHEN message LIKE 'Device %' THEN 'availability'
        WHEN message LIKE 'SNMP %' THEN 'availability'
        WHEN message LIKE 'Port %' THEN 'port'
        WHEN message LIKE 'MAC changed%' THEN 'network'
        WHEN message LIKE 'Configuration changed%' THEN 'config'
        WHEN message LIKE 'New hardware%' OR message LIKE 'Hardware removed%' THEN 'hardware'
        WHEN message LIKE 'Name changed%' OR message LIKE 'Location changed%' OR message LIKE 'Contact changed%' OR message LIKE 'Software or description%' THEN 'system'
        WHEN message LIKE 'Refused an SNMPv3%' THEN 'security'
        ELSE 'health'
    END) STORED;
CREATE INDEX device_events_tenant_at_idx ON device_events (tenant_id, at DESC);

-- Each tenant's choice of what to keep from syslog.
ALTER TABLE tenants
    ADD COLUMN syslog_retention_days integer CHECK (syslog_retention_days BETWEEN 1 AND 365),
    ADD COLUMN syslog_keep_severity integer NOT NULL DEFAULT 7 CHECK (syslog_keep_severity BETWEEN 0 AND 7);

-- Settings for the whole installation, in one row. Listening on a port affects every tenant.
CREATE TABLE installation_settings (
    id                 boolean PRIMARY KEY DEFAULT true CHECK (id),
    syslog_udp_enabled boolean NOT NULL DEFAULT false,
    syslog_udp_port    integer NOT NULL DEFAULT 514 CHECK (syslog_udp_port BETWEEN 1 AND 65535),
    syslog_tcp_enabled boolean NOT NULL DEFAULT false,
    syslog_tcp_port    integer NOT NULL DEFAULT 514 CHECK (syslog_tcp_port BETWEEN 1 AND 65535),
    updated_at         timestamptz NOT NULL DEFAULT now()
);
INSERT INTO installation_settings DEFAULT VALUES;

-- +goose Down
DROP TABLE installation_settings;
ALTER TABLE tenants DROP COLUMN syslog_retention_days, DROP COLUMN syslog_keep_severity;
DROP INDEX device_events_tenant_at_idx;
ALTER TABLE device_events DROP COLUMN category;
