-- +goose Up
ALTER TABLE ports
    ADD COLUMN descr             text NOT NULL DEFAULT '',
    ADD COLUMN duplex            text NOT NULL DEFAULT '',
    ADD COLUMN pvid              integer NOT NULL DEFAULT 0,
    ADD COLUMN trunk             boolean NOT NULL DEFAULT false,
    ADD COLUMN in_discards       bigint NOT NULL DEFAULT 0,
    ADD COLUMN out_discards      bigint NOT NULL DEFAULT 0,
    ADD COLUMN in_unknown        bigint NOT NULL DEFAULT 0,
    ADD COLUMN promiscuous       boolean NOT NULL DEFAULT false,
    ADD COLUMN connector_present boolean NOT NULL DEFAULT false,
    ADD COLUMN has_ipv6          boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE ports DROP COLUMN descr, DROP COLUMN duplex, DROP COLUMN pvid, DROP COLUMN trunk, DROP COLUMN in_discards,
    DROP COLUMN out_discards, DROP COLUMN in_unknown, DROP COLUMN promiscuous, DROP COLUMN connector_present, DROP COLUMN has_ipv6;
