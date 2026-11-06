-- +goose Up
-- Each person's own display choices and saved table views.
ALTER TABLE users ADD COLUMN preferences jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE users DROP COLUMN preferences;
