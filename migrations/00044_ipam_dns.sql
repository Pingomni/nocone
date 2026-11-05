-- +goose Up
-- What DNS says about each address, checked in the background.
ALTER TABLE ipam_addresses
    ADD COLUMN dns_name       text NOT NULL DEFAULT '',
    ADD COLUMN dns_status     text NOT NULL DEFAULT '' CHECK (dns_status IN ('', 'match', 'mismatch', 'no_forward', 'none')),
    ADD COLUMN dns_checked_at timestamptz;
CREATE INDEX ipam_addresses_dns_checked_idx ON ipam_addresses (dns_checked_at NULLS FIRST);

-- +goose Down
ALTER TABLE ipam_addresses DROP COLUMN dns_name, DROP COLUMN dns_status, DROP COLUMN dns_checked_at;
