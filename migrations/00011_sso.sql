-- +goose Up
-- The provider's stable subject links an account, never a name or email that could be reassigned.
ALTER TABLE users ADD COLUMN oidc_subject text;
CREATE UNIQUE INDEX users_oidc_subject_key ON users (oidc_subject) WHERE oidc_subject IS NOT NULL;

-- +goose Down
DROP INDEX users_oidc_subject_key;
ALTER TABLE users DROP COLUMN oidc_subject;
