-- +goose Up
-- A group can choose its devices by rules instead of by hand. Its members are still kept in
-- device_group_members, refreshed from the rules, so access, maintenance and checkers work as before.
ALTER TABLE device_groups ADD COLUMN rules jsonb;
ALTER TABLE device_groups ADD COLUMN match_any boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE device_groups DROP COLUMN match_any;
ALTER TABLE device_groups DROP COLUMN rules;
