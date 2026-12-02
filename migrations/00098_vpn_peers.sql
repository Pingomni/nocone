-- +goose Up
-- IPsec tunnels are now kept as one reading for each far end. The old readings were one for each
-- tunnel number, which changes at every rekey, so they're no longer read and would stay behind.
DELETE FROM entities WHERE kind = 'vpn_tunnel' AND (key LIKE 'cisco-ike-tunnel:%' OR key LIKE 'cisco-ipsec-tunnel:%');
UPDATE devices SET poll_parts = poll_parts - 'cisco-ike-tunnel' - 'cisco-ipsec-tunnel' WHERE poll_parts ?| ARRAY['cisco-ike-tunnel', 'cisco-ipsec-tunnel'];

-- +goose Down
SELECT 1;
