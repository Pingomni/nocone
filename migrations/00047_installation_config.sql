-- +goose Up
-- Settings for the whole installation that used to live only in the server's config file. A value in
-- that file still wins. Secrets are encrypted with the server's key.
ALTER TABLE installation_settings
    ADD COLUMN syslog_tls_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN syslog_tls_port    integer NOT NULL DEFAULT 6514 CHECK (syslog_tls_port BETWEEN 1 AND 65535),
    ADD COLUMN trap_enabled       boolean NOT NULL DEFAULT false,
    ADD COLUMN trap_port          integer NOT NULL DEFAULT 162 CHECK (trap_port BETWEEN 1 AND 65535),
    ADD COLUMN flow_enabled       boolean NOT NULL DEFAULT false,
    ADD COLUMN flow_port          integer NOT NULL DEFAULT 2055 CHECK (flow_port BETWEEN 1 AND 65535),
    ADD COLUMN listen_address     text NOT NULL DEFAULT '';
CREATE TABLE installation_services (
    kind       text PRIMARY KEY CHECK (kind IN ('ldap', 'saml', 'oidc', 'oxidized', 'syslog_tls')),
    enabled    boolean NOT NULL DEFAULT false,
    config     jsonb NOT NULL DEFAULT '{}',
    secret     bytea,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE installation_services;
ALTER TABLE installation_settings DROP COLUMN syslog_tls_enabled, DROP COLUMN syslog_tls_port, DROP COLUMN trap_enabled, DROP COLUMN trap_port, DROP COLUMN flow_enabled, DROP COLUMN flow_port, DROP COLUMN listen_address;
