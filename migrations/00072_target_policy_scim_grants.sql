-- +goose Up
SET LOCAL app.system = 'on';

-- Whether a tenant's devices, scans, gNMI targets and traceroutes may reach this server's own
-- loopback and, on a hosted server, the provider's private network. Off for customers; on for the
-- operator's own tenant, which monitors this server and its network. Tenants that already monitor
-- such addresses keep doing so.
ALTER TABLE tenants ADD COLUMN internal_targets boolean NOT NULL DEFAULT false;
UPDATE tenants t SET internal_targets = true
WHERE (SELECT count(*) FROM tenants) = 1
   OR EXISTS (
        SELECT 1 FROM devices d WHERE d.tenant_id = t.id AND CASE WHEN pg_input_is_valid(d.host, 'inet') THEN
            d.host::inet << '127.0.0.0/8' OR d.host::inet << '10.0.0.0/8' OR d.host::inet << '172.16.0.0/12'
            OR d.host::inet << '192.168.0.0/16' OR d.host::inet << '169.254.0.0/16' OR d.host::inet << '100.64.0.0/10'
            OR d.host::inet = '::1'::inet OR d.host::inet << 'fc00::/7'::inet OR d.host::inet << 'fe80::/10'::inet
        ELSE false END);

-- Device group access given by a SCIM group remembers which group gave it, so leaving that group
-- takes exactly that access away, even after the device group is renamed.
ALTER TABLE user_group_access ADD COLUMN scim_group_id uuid REFERENCES scim_groups (id) ON DELETE CASCADE;
UPDATE user_group_access a SET scim_group_id = g.id
FROM scim_groups g, scim_group_members m, device_groups dg
WHERE m.group_id = g.id AND m.user_id = a.user_id AND dg.id = a.group_id AND dg.tenant_id = g.tenant_id AND dg.name = g.display_name;
CREATE INDEX user_group_access_scim_idx ON user_group_access (scim_group_id) WHERE scim_group_id IS NOT NULL;

-- +goose Down
DROP INDEX user_group_access_scim_idx;
ALTER TABLE user_group_access DROP COLUMN scim_group_id;
ALTER TABLE tenants DROP COLUMN internal_targets;
