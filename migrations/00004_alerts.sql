-- +goose Up
ALTER TABLE tenants ADD COLUMN alert_rules_seeded boolean NOT NULL DEFAULT false;
ALTER TABLE devices ADD COLUMN maintenance_until timestamptz;

CREATE TABLE alert_rules (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name        text NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('device_down', 'device_cpu', 'port_down', 'port_use')),
    threshold   double precision,
    for_seconds integer NOT NULL DEFAULT 0 CHECK (for_seconds BETWEEN 0 AND 86400),
    severity    text NOT NULL CHECK (severity IN ('warning', 'serious', 'critical')),
    enabled     boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX alert_rules_tenant_idx ON alert_rules (tenant_id);

CREATE TABLE alerts (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    rule_id     uuid NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
    device_id   uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    entity_key  text NOT NULL,
    state       text NOT NULL CHECK (state IN ('pending', 'firing', 'resolved')),
    severity    text NOT NULL,
    message     text NOT NULL,
    started_at  timestamptz NOT NULL,
    fired_at    timestamptz,
    resolved_at timestamptz,
    acked_at    timestamptz,
    acked_by    text NOT NULL DEFAULT ''
);
-- At most one open alert per rule and device or port.
CREATE UNIQUE INDEX alerts_open_key ON alerts (rule_id, entity_key) WHERE state <> 'resolved';
CREATE INDEX alerts_tenant_state_idx ON alerts (tenant_id, state, fired_at DESC);
CREATE INDEX alerts_device_idx ON alerts (device_id);

CREATE TABLE notification_channels (
    id           uuid PRIMARY KEY,
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name         text NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('webhook', 'slack', 'telegram', 'email')),
    config       bytea NOT NULL,
    target       text NOT NULL DEFAULT '',
    min_severity text NOT NULL DEFAULT 'warning' CHECK (min_severity IN ('warning', 'serious', 'critical')),
    enabled      boolean NOT NULL DEFAULT true,
    last_error   text NOT NULL DEFAULT '',
    last_sent_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notification_channels_tenant_idx ON notification_channels (tenant_id);

-- Outbox: written in the same transaction as the alert change, so a crash can't lose one.
CREATE TABLE notifications (
    id              bigserial PRIMARY KEY,
    tenant_id       uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    channel_id      uuid NOT NULL REFERENCES notification_channels (id) ON DELETE CASCADE,
    alert_id        uuid NOT NULL REFERENCES alerts (id) ON DELETE CASCADE,
    event           text NOT NULL CHECK (event IN ('firing', 'resolved')),
    attempts        integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    sent_at         timestamptz,
    failed_at       timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notifications_due_idx ON notifications (next_attempt_at) WHERE sent_at IS NULL AND failed_at IS NULL;

ALTER TABLE alert_rules ENABLE ROW LEVEL SECURITY;
ALTER TABLE alert_rules FORCE ROW LEVEL SECURITY;
CREATE POLICY alert_rules_tenant ON alert_rules USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE alerts ENABLE ROW LEVEL SECURITY;
ALTER TABLE alerts FORCE ROW LEVEL SECURITY;
CREATE POLICY alerts_tenant ON alerts USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE notification_channels ENABLE ROW LEVEL SECURITY;
ALTER TABLE notification_channels FORCE ROW LEVEL SECURITY;
CREATE POLICY notification_channels_tenant ON notification_channels USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE notifications FORCE ROW LEVEL SECURITY;
CREATE POLICY notifications_tenant ON notifications USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE notifications;
DROP TABLE notification_channels;
DROP TABLE alerts;
DROP TABLE alert_rules;
ALTER TABLE devices DROP COLUMN maintenance_until;
ALTER TABLE tenants DROP COLUMN alert_rules_seeded;
