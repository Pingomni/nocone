-- +goose Up
-- DDoS detection. Flow records (NetFlow, IPFIX) are counted per destination as they arrive, and a
-- destination far above its own usual traffic and above the tenant's minimum is an attack. Without
-- flows, a port whose incoming packets jump far above their usual level is reported the same way.

CREATE TABLE ddos_settings (
    tenant_id  uuid PRIMARY KEY REFERENCES tenants (id) ON DELETE CASCADE,
    enabled    boolean NOT NULL DEFAULT true,
    -- An attack is at least this big, in packets or in megabits a second...
    min_pps    integer NOT NULL DEFAULT 50000 CHECK (min_pps BETWEEN 100 AND 1000000000),
    min_mbps   integer NOT NULL DEFAULT 500 CHECK (min_mbps BETWEEN 1 AND 10000000),
    -- ...and this many times the destination's (or port's) usual traffic, once that's known.
    factor     double precision NOT NULL DEFAULT 4 CHECK (factor BETWEEN 1.5 AND 100),
    -- The tenant's own address space, one prefix a line. Empty watches every destination.
    networks   text NOT NULL DEFAULT '' CHECK (length(networks) <= 20000),
    updated_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE ddos_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE ddos_settings FORCE ROW LEVEL SECURITY;
CREATE POLICY ddos_settings_tenant ON ddos_settings USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

CREATE TABLE ddos_events (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    -- The router that saw most of it, or the device whose port is flooded.
    device_id    uuid REFERENCES devices (id) ON DELETE SET NULL,
    port_id      uuid REFERENCES ports (id) ON DELETE SET NULL,
    source       text NOT NULL CHECK (source IN ('flow', 'snmp')),
    target       text NOT NULL,
    vector       text NOT NULL,
    summary      text NOT NULL,
    started_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    ended_at     timestamptz,
    peak_pps     double precision NOT NULL DEFAULT 0,
    peak_bps     double precision NOT NULL DEFAULT 0,
    usual_pps    double precision NOT NULL DEFAULT 0,
    usual_bps    double precision NOT NULL DEFAULT 0,
    sources      integer NOT NULL DEFAULT 0,
    top_sources  jsonb NOT NULL DEFAULT '[]',
    top_ports    jsonb NOT NULL DEFAULT '[]',
    protocols    jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX ddos_events_tenant_idx ON ddos_events (tenant_id, started_at DESC);
CREATE INDEX ddos_events_open_idx ON ddos_events (tenant_id) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX ddos_events_open_port_idx ON ddos_events (port_id) WHERE ended_at IS NULL AND source = 'snmp';
ALTER TABLE ddos_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE ddos_events FORCE ROW LEVEL SECURITY;
CREATE POLICY ddos_events_tenant ON ddos_events USING (row_visible(tenant_id) AND (device_id IS NULL OR device_in_scope(device_id)))
    WITH CHECK (row_visible(tenant_id));

-- The usual traffic of busy destinations, kept so a restart doesn't forget what's normal for them.
-- Quiet destinations aren't kept: anything over the minimum is many times their usual anyway.
CREATE TABLE ddos_baselines (
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    target     text NOT NULL,
    pps        double precision NOT NULL,
    bps        double precision NOT NULL,
    samples    integer NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, target)
);
ALTER TABLE ddos_baselines ENABLE ROW LEVEL SECURITY;
ALTER TABLE ddos_baselines FORCE ROW LEVEL SECURITY;
CREATE POLICY ddos_baselines_tenant ON ddos_baselines USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- Each port's usual incoming packet rate, learned like its usual traffic.
ALTER TABLE ports ADD COLUMN pps_baseline_mean double precision NOT NULL DEFAULT 0;
ALTER TABLE ports ADD COLUMN pps_baseline_samples integer NOT NULL DEFAULT 0;

ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'port_anomaly', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline', 'checker', 'service_down', 'service_restart', 'loop_detected', 'ddos'));
SET LOCAL app.system = 'on';
INSERT INTO alert_rules (tenant_id, name, kind, threshold, for_seconds, severity)
SELECT t.id, 'DDoS attack', 'ddos', NULL, 0, 'critical' FROM tenants t WHERE t.alert_rules_seeded;

-- +goose Down
SET LOCAL app.system = 'on';
DELETE FROM alert_rules WHERE kind = 'ddos';
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_kind_check;
ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_kind_check CHECK (kind IN ('device_down', 'snmp_down', 'device_cpu', 'port_down', 'port_use', 'port_anomaly', 'entity_state', 'syslog_match', 'trap_match', 'check_failed', 'collector_offline', 'checker', 'service_down', 'service_restart', 'loop_detected'));
ALTER TABLE ports DROP COLUMN pps_baseline_samples;
ALTER TABLE ports DROP COLUMN pps_baseline_mean;
DROP TABLE ddos_baselines;
DROP TABLE ddos_events;
DROP TABLE ddos_settings;
