-- +goose Up
ALTER TABLE ports
    ADD COLUMN mac            text NOT NULL DEFAULT '',
    ADD COLUMN mtu            integer NOT NULL DEFAULT 0,
    ADD COLUMN last_change_at timestamptz,
    ADD COLUMN in_pps         double precision NOT NULL DEFAULT 0,
    ADD COLUMN out_pps        double precision NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE ports DROP COLUMN mac, DROP COLUMN mtu, DROP COLUMN last_change_at, DROP COLUMN in_pps, DROP COLUMN out_pps;
