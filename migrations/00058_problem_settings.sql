-- +goose Up
-- Which automatic checks a tenant turned off, and the limits it changed.
ALTER TABLE tenants ADD COLUMN problem_settings jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE tenants DROP COLUMN problem_settings;
