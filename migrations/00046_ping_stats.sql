-- +goose Up
-- What a device monitored by ping alone reports: how many pings it lost, and how steady it is.
ALTER TABLE devices
    ADD COLUMN ping_loss      double precision,
    ADD COLUMN ping_loss_avg  double precision,
    ADD COLUMN ping_jitter_ms double precision;

-- +goose Down
ALTER TABLE devices DROP COLUMN ping_loss, DROP COLUMN ping_loss_avg, DROP COLUMN ping_jitter_ms;
