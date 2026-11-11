-- +goose Up
-- What an attack's packets have in common, in words: the protocol, ports, TCP flags and packet
-- size that most of them share. It is what a filter against the attack would match.
ALTER TABLE ddos_events ADD COLUMN fingerprint text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE ddos_events DROP COLUMN fingerprint;
