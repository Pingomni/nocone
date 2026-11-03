-- +goose Up
ALTER TABLE tenants ADD COLUMN suspended_at timestamptz;

-- +goose Down
ALTER TABLE tenants DROP COLUMN suspended_at;
