-- +goose Up
-- oidc_subject now also links LDAP and SAML accounts, and SCIM marks accounts an identity provider owns.
-- SCIM can only touch these, so a provider can never take over a local administrator.
ALTER TABLE users ADD COLUMN scim_managed boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE users DROP COLUMN scim_managed;
