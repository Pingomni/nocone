-- +goose Up
ALTER TABLE ports ADD COLUMN ignored boolean NOT NULL DEFAULT false;
ALTER TABLE devices ADD COLUMN disabled_kinds text[] NOT NULL DEFAULT '{}';
ALTER TABLE devices ADD COLUMN poll_timings jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE devices DROP COLUMN poll_timings;
ALTER TABLE devices DROP COLUMN disabled_kinds;
ALTER TABLE ports DROP COLUMN ignored;
