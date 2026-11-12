-- +goose Up
-- Notifications to the installed app. The server signs what it sends with one key pair of its
-- own; a browser that subscribes is given the public half.
CREATE TABLE push_keys (
    id          boolean PRIMARY KEY DEFAULT true CHECK (id),
    private_key bytea NOT NULL,
    public_key  text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- One row for each browser or installed app a person turned notifications on in.
CREATE TABLE push_subscriptions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    endpoint     text NOT NULL UNIQUE CHECK (length(endpoint) BETWEEN 20 AND 2000),
    p256dh       text NOT NULL CHECK (length(p256dh) BETWEEN 80 AND 100),
    auth         text NOT NULL CHECK (length(auth) BETWEEN 16 AND 40),
    -- Where the person was when they subscribed, which is where a notification opens.
    origin       text NOT NULL CHECK (length(origin) <= 300),
    label        text NOT NULL DEFAULT '' CHECK (length(label) <= 120),
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_sent_at timestamptz,
    last_error   text NOT NULL DEFAULT ''
);
CREATE INDEX push_subscriptions_user_idx ON push_subscriptions (user_id);
ALTER TABLE push_subscriptions ENABLE ROW LEVEL SECURITY;
ALTER TABLE push_subscriptions FORCE ROW LEVEL SECURITY;
CREATE POLICY push_subscriptions_tenant ON push_subscriptions USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

ALTER TABLE notification_channels DROP CONSTRAINT notification_channels_kind_check;
ALTER TABLE notification_channels ADD CONSTRAINT notification_channels_kind_check CHECK (kind IN ('webhook', 'slack', 'telegram', 'email', 'ntfy', 'pagerduty', 'servicenow', 'jira', 'splunk', 'kafka', 'push'));

-- +goose Down
DELETE FROM notification_channels WHERE kind = 'push';
ALTER TABLE notification_channels DROP CONSTRAINT notification_channels_kind_check;
ALTER TABLE notification_channels ADD CONSTRAINT notification_channels_kind_check CHECK (kind IN ('webhook', 'slack', 'telegram', 'email', 'ntfy', 'pagerduty', 'servicenow', 'jira', 'splunk', 'kafka'));
DROP TABLE push_subscriptions;
DROP TABLE push_keys;
