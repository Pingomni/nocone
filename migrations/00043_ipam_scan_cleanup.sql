-- +goose Up
-- Scanning a subnet used to file every host in it, even those belonging in a smaller subnet inside it,
-- which counted them twice. Only scan results are changed: nothing a person wrote is touched.
SET LOCAL app.system = 'on';
DELETE FROM ipam_addresses a USING ipam_subnets sa, ipam_addresses b, ipam_subnets sb
WHERE a.source = 'scan' AND sa.id = a.subnet_id AND b.address = a.address AND b.id <> a.id AND sb.id = b.subnet_id
  AND sb.tenant_id = sa.tenant_id AND sb.vrf_id IS NOT DISTINCT FROM sa.vrf_id AND masklen(sb.cidr) > masklen(sa.cidr);
DELETE FROM ipam_addresses a USING ipam_subnets sa, ipam_subnets c
WHERE a.source = 'scan' AND sa.id = a.subnet_id AND c.tenant_id = sa.tenant_id AND c.vrf_id IS NOT DISTINCT FROM sa.vrf_id
  AND masklen(c.cidr) > masklen(sa.cidr) AND family(c.cidr) = 4 AND masklen(c.cidr) <= 30
  AND (host(a.address) = host(network(c.cidr)) OR host(a.address) = host(broadcast(c.cidr)));
UPDATE ipam_addresses a SET subnet_id = (
    SELECT c.id FROM ipam_subnets c JOIN ipam_subnets sa ON sa.id = a.subnet_id
    WHERE c.tenant_id = sa.tenant_id AND c.vrf_id IS NOT DISTINCT FROM sa.vrf_id AND c.cidr >>= a.address ORDER BY masklen(c.cidr) DESC LIMIT 1)
WHERE a.source = 'scan';

-- +goose Down
SELECT 1;
