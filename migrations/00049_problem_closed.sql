-- +goose Up
-- Who closed a problem by hand, as opposed to it clearing by itself.
ALTER TABLE problems ADD COLUMN closed_by text NOT NULL DEFAULT '';
ALTER TABLE problems ADD COLUMN closed_at timestamptz;

-- +goose Down
ALTER TABLE problems DROP COLUMN closed_at;
ALTER TABLE problems DROP COLUMN closed_by;
