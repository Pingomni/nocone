-- +goose Up
SET LOCAL app.system = 'on';

-- 00072 let any tenant that already monitored a private, loopback or shared address reach this
-- server's own network. That includes customers whose private devices are polled by their own
-- remote collector, which never needed it. On a shared installation only the operator's tenant,
-- the one an installation administrator belongs to, keeps it; a platform administrator can grant
-- it again where it's really needed.
UPDATE tenants t SET internal_targets = false
WHERE internal_targets
  AND (SELECT count(*) FROM tenants) > 1
  AND NOT EXISTS (SELECT 1 FROM users u WHERE u.tenant_id = t.id AND u.platform_admin);

-- +goose Down
SELECT 1;
