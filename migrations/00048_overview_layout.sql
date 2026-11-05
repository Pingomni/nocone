-- +goose Up
-- Someone's own arrangement of the overview page. Empty means they use the standard one.
ALTER TABLE users ADD COLUMN overview_layout jsonb;

-- +goose Down
ALTER TABLE users DROP COLUMN overview_layout;
