-- +goose Up
-- Two lookups that tie what NOCOne sees by address to what it knows: which of the organization's
-- devices has an address, and which customer it belongs to. They read with the asker's rights, so
-- each organization only ever finds its own.

CREATE INDEX entities_ip_address_name ON entities (name) WHERE kind = 'ip_address';

-- The device with this address: as the address it is polled at, or on one of its interfaces.
-- +goose StatementBegin
CREATE FUNCTION device_with_address(addr text) RETURNS uuid LANGUAGE sql STABLE AS $$
    SELECT id FROM (
        SELECT d.id, 0 AS rank FROM devices d WHERE d.host = addr
        UNION ALL
        SELECT e.device_id, 1 FROM entities e WHERE e.kind = 'ip_address' AND e.name = addr
    ) found ORDER BY rank LIMIT 1
$$;
-- +goose StatementEnd

-- The customer behind an address or network: the client of the address in the address plan, or
-- else of the narrowest subnet that holds it.
-- +goose StatementBegin
CREATE FUNCTION client_of_address(target text) RETURNS text LANGUAGE sql STABLE AS $$
    WITH t AS (SELECT CASE WHEN target ~ '^[0-9A-Fa-f.:]+(/[0-9]+)?$' THEN target::inet END AS addr)
    SELECT COALESCE(
        (SELECT c.name FROM ipam_addresses a JOIN ipam_clients c ON c.id = a.client_id, t
            WHERE a.address = t.addr LIMIT 1),
        (SELECT c.name FROM ipam_subnets n JOIN ipam_clients c ON c.id = n.client_id, t
            WHERE n.cidr >>= t.addr ORDER BY masklen(n.cidr) DESC LIMIT 1))
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION client_of_address(text);
DROP FUNCTION device_with_address(text);
DROP INDEX entities_ip_address_name;
