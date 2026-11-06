-- +goose Up
-- Filters applied to syslog as it arrives: drop a message, or change its severity.
CREATE TABLE syslog_filters (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    label           text NOT NULL,
    text_pattern    text NOT NULL DEFAULT '',
    app_pattern     text NOT NULL DEFAULT '',
    device_id       uuid REFERENCES devices (id) ON DELETE CASCADE,
    action          text NOT NULL CHECK (action IN ('drop', 'severity')),
    severity        integer CHECK (severity BETWEEN 0 AND 7),
    hits            bigint NOT NULL DEFAULT 0,
    last_hit_at     timestamptz,
    created_by_name text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (action = 'drop' OR severity IS NOT NULL)
);
CREATE INDEX syslog_filters_tenant_idx ON syslog_filters (tenant_id);
ALTER TABLE syslog_filters ENABLE ROW LEVEL SECURITY;
ALTER TABLE syslog_filters FORCE ROW LEVEL SECURITY;
CREATE POLICY syslog_filters_tenant ON syslog_filters USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE syslog_filters;
