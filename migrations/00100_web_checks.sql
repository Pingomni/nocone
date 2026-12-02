-- +goose Up
-- A website check also watches the site's certificate, so one entry covers both. It can follow
-- redirects, fail when the site is too slow or shows text it shouldn't, and keeps what the last run
-- found: where the time went, what answered, and the certificate in full.
ALTER TABLE service_checks
    ADD COLUMN follow_redirects boolean NOT NULL DEFAULT false,
    ADD COLUMN slow_ms          integer NOT NULL DEFAULT 0 CHECK (slow_ms BETWEEN 0 AND 60000),
    ADD COLUMN not_contains     text NOT NULL DEFAULT '' CHECK (length(not_contains) <= 200),
    ADD COLUMN cert_warn_days   integer NOT NULL DEFAULT 30 CHECK (cert_warn_days BETWEEN 1 AND 365),
    ADD COLUMN info             jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN cert_fingerprint text NOT NULL DEFAULT '',
    ADD COLUMN cert_changed_at  timestamptz;

-- +goose Down
ALTER TABLE service_checks DROP COLUMN follow_redirects, DROP COLUMN slow_ms, DROP COLUMN not_contains, DROP COLUMN cert_warn_days, DROP COLUMN info, DROP COLUMN cert_fingerprint, DROP COLUMN cert_changed_at;
