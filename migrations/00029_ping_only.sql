-- +goose Up
ALTER TABLE devices DROP CONSTRAINT devices_snmp_version_check;
ALTER TABLE devices ADD CONSTRAINT devices_snmp_version_check CHECK (snmp_version IN ('1', '2c', '3', 'none'));

-- +goose Down
DELETE FROM devices WHERE snmp_version = 'none';
ALTER TABLE devices DROP CONSTRAINT devices_snmp_version_check;
ALTER TABLE devices ADD CONSTRAINT devices_snmp_version_check CHECK (snmp_version IN ('1', '2c', '3'));
