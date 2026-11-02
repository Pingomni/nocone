-- +goose Up
ALTER TABLE notification_channels DROP CONSTRAINT notification_channels_kind_check;
ALTER TABLE notification_channels ADD CONSTRAINT notification_channels_kind_check CHECK (kind IN ('webhook', 'slack', 'telegram', 'email', 'ntfy', 'pagerduty'));
ALTER TABLE users ADD COLUMN dashboard jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE users DROP COLUMN dashboard;
DELETE FROM notification_channels WHERE kind IN ('ntfy', 'pagerduty');
ALTER TABLE notification_channels DROP CONSTRAINT notification_channels_kind_check;
ALTER TABLE notification_channels ADD CONSTRAINT notification_channels_kind_check CHECK (kind IN ('webhook', 'slack', 'telegram', 'email'));
