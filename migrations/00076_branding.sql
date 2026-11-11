-- +goose Up
-- How this installation presents itself: one row, for everyone who uses it. An installation is one
-- client's, so its name, logo and colour are set once here rather than for each tenant.
CREATE TABLE installation_branding (
    id          boolean PRIMARY KEY DEFAULT true CHECK (id),
    name        text NOT NULL DEFAULT '' CHECK (length(name) <= 40),
    accent      text NOT NULL DEFAULT '' CHECK (accent = '' OR accent ~ '^#[0-9A-Fa-f]{6}$'),
    login_note  text NOT NULL DEFAULT '' CHECK (length(login_note) <= 300),
    support_url text NOT NULL DEFAULT '' CHECK (length(support_url) <= 300),
    logo        bytea CHECK (logo IS NULL OR octet_length(logo) <= 524288),
    logo_type   text NOT NULL DEFAULT '' CHECK (logo_type IN ('', 'image/png', 'image/jpeg', 'image/webp')),
    version     bigint NOT NULL DEFAULT 0,
    updated_at  timestamptz NOT NULL DEFAULT now()
);
INSERT INTO installation_branding DEFAULT VALUES;

-- +goose Down
DROP TABLE installation_branding;
