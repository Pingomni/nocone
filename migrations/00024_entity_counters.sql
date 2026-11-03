-- +goose Up
-- The last raw reading of a counter, for values shown as a rate.
ALTER TABLE entities ADD COLUMN counter_raw double precision, ADD COLUMN counter_at timestamptz;

-- +goose Down
ALTER TABLE entities DROP COLUMN counter_raw, DROP COLUMN counter_at;
