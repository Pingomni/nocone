-- +goose Up
ALTER TABLE notification_channels DROP CONSTRAINT notification_channels_kind_check;
ALTER TABLE notification_channels ADD CONSTRAINT notification_channels_kind_check CHECK (kind IN ('webhook', 'slack', 'telegram', 'email', 'ntfy', 'pagerduty', 'servicenow', 'jira', 'splunk', 'kafka'));

-- +goose Down
DELETE FROM notification_channels WHERE kind IN ('servicenow', 'jira', 'splunk', 'kafka');
ALTER TABLE notification_channels DROP CONSTRAINT notification_channels_kind_check;
ALTER TABLE notification_channels ADD CONSTRAINT notification_channels_kind_check CHECK (kind IN ('webhook', 'slack', 'telegram', 'email', 'ntfy', 'pagerduty'));
