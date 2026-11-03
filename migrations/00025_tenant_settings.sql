-- +goose Up
-- Settings each tenant's administrators control. They live on tenants, which has no row security,
-- because sign-in reads them before a tenant is known.
ALTER TABLE tenants
    ADD COLUMN organization           text NOT NULL DEFAULT '',
    ADD COLUMN default_poll_interval_s integer NOT NULL DEFAULT 60 CHECK (default_poll_interval_s BETWEEN 5 AND 3600),
    ADD COLUMN idle_minutes           integer CHECK (idle_minutes BETWEEN 5 AND 10080),
    ADD COLUMN require_two_factor     boolean NOT NULL DEFAULT false,
    ADD COLUMN event_retention_days   integer CHECK (event_retention_days BETWEEN 7 AND 3650),
    ADD COLUMN alert_retention_days   integer CHECK (alert_retention_days BETWEEN 7 AND 3650);

-- +goose Down
ALTER TABLE tenants
    DROP COLUMN organization, DROP COLUMN default_poll_interval_s, DROP COLUMN idle_minutes,
    DROP COLUMN require_two_factor, DROP COLUMN event_retention_days, DROP COLUMN alert_retention_days;
