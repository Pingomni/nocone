-- +goose Up
-- When an installation starts keeping syslog in the log store, the messages already in the
-- database are copied there once, so searches still find them. log_store_copy_to is the last
-- message that was in the database at that moment (NULL until then), and log_store_copied is
-- how far the copy has got, so a restart carries on instead of starting over.
ALTER TABLE installation_settings
    ADD COLUMN log_store_copy_to bigint,
    ADD COLUMN log_store_copied  bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE installation_settings DROP COLUMN log_store_copy_to, DROP COLUMN log_store_copied;
