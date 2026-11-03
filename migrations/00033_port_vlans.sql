-- +goose Up
ALTER TABLE ports ADD COLUMN vlans jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE ports DROP COLUMN vlans;
