-- +goose Up
-- The certificate the web interface serves, when NOCOne serves HTTPS itself. 'installed' is the one
-- the config file names. The private key is encrypted with the server's key.
CREATE TABLE web_certificate (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    source     text NOT NULL DEFAULT 'installed' CHECK (source IN ('installed', 'letsencrypt', 'uploaded', 'self_signed')),
    domain     text NOT NULL DEFAULT '',
    email      text NOT NULL DEFAULT '',
    cert_pem   text NOT NULL DEFAULT '',
    key_sealed bytea,
    updated_at timestamptz NOT NULL DEFAULT now()
);
-- What Let's Encrypt gave: the account key, certificates and challenge answers, encrypted the same way.
-- Every server reads it, so any of them can answer a challenge or serve a renewed certificate.
CREATE TABLE acme_cache (
    name       text PRIMARY KEY,
    data       bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE acme_cache;
DROP TABLE web_certificate;
