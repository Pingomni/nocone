-- +goose Up
-- What each table a profile asks a device for gave on the latest try: how many rows, or why it
-- failed. Without this nobody can tell a device that doesn't have a table from one that was never
-- asked or that stopped answering half way. snmp_tuning is what the poller had to fall back to
-- (smaller requests, no bulk reads) to get answers out of the device.
ALTER TABLE devices
    ADD COLUMN poll_parts  jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN snmp_tuning jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE devices DROP COLUMN poll_parts, DROP COLUMN snmp_tuning;
