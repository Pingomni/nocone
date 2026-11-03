-- +goose Up
ALTER TABLE devices ADD COLUMN notes text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE devices DROP COLUMN notes;
