-- +goose Up
-- A channel's message template, kept apart from its encrypted settings because it isn't a secret
-- and people change it without re-entering passwords. NULL means the one in the settings, if any.
ALTER TABLE notification_channels ADD COLUMN template text;

-- +goose Down
ALTER TABLE notification_channels DROP COLUMN template;
