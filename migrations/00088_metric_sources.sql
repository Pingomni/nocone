-- +goose Up
-- Measures read from somewhere other than SNMP, such as a web API's JSON or a Prometheus endpoint.
-- What they read is kept on the device they belong to, as its own measures, with history.
CREATE TABLE metric_sources (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    device_id   uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    kind        text NOT NULL CHECK (kind IN ('json', 'prometheus')),
    url         text NOT NULL CHECK (length(url) BETWEEN 8 AND 2000),
    -- Request headers, such as an API key, sealed.
    headers     bytea,
    interval_s  integer NOT NULL DEFAULT 60 CHECK (interval_s BETWEEN 15 AND 86400),
    -- For JSON, the values to read: [{"name","path","unit","scale"}]. For Prometheus, {"metrics","labels"}.
    spec        jsonb NOT NULL DEFAULT '{}',
    enabled     boolean NOT NULL DEFAULT true,
    next_run_at timestamptz NOT NULL DEFAULT now(),
    last_run_at timestamptz,
    last_error  text NOT NULL DEFAULT '',
    last_count  integer NOT NULL DEFAULT 0,
    created_by  text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
CREATE INDEX metric_sources_due_idx ON metric_sources (next_run_at) WHERE enabled;
ALTER TABLE metric_sources ENABLE ROW LEVEL SECURITY;
ALTER TABLE metric_sources FORCE ROW LEVEL SECURITY;
CREATE POLICY metric_sources_tenant ON metric_sources USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));

-- Defaults for {$NAME} in alert rule conditions. A device's own field of the same name wins.
CREATE TABLE alert_variables (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (name ~ '^[A-Za-z][A-Za-z0-9_.]{0,39}$'),
    value       text NOT NULL CHECK (length(value) BETWEEN 1 AND 200),
    description text NOT NULL DEFAULT '' CHECK (length(description) <= 300),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX alert_variables_name ON alert_variables (tenant_id, lower(name));
ALTER TABLE alert_variables ENABLE ROW LEVEL SECURITY;
ALTER TABLE alert_variables FORCE ROW LEVEL SECURITY;
CREATE POLICY alert_variables_tenant ON alert_variables USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE alert_variables;
DROP TABLE metric_sources;
