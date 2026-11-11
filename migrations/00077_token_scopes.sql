-- +goose Up
-- A token can be limited to some of what its owner may do, and to the networks it may be used from.
-- permissions NULL means everything the owner can do (or, for a read-only token, only reading).
ALTER TABLE api_tokens ADD COLUMN permissions text[];
ALTER TABLE api_tokens ADD COLUMN allowed_networks text[] NOT NULL DEFAULT '{}' CHECK (cardinality(allowed_networks) <= 20);
ALTER TABLE api_tokens ADD COLUMN last_used_ip text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE api_tokens DROP COLUMN last_used_ip;
ALTER TABLE api_tokens DROP COLUMN allowed_networks;
ALTER TABLE api_tokens DROP COLUMN permissions;
