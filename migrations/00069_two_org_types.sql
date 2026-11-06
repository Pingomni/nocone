-- +goose Up
-- Two ways to use NOCOne: a service provider, working in customers, and a data centre, working in
-- projects. Earlier choices map onto them.
ALTER TABLE tenants DROP CONSTRAINT IF EXISTS tenants_org_type_check;
UPDATE tenants SET org_type = 'provider' WHERE org_type IN ('isp', 'hosting');
UPDATE tenants SET org_type = 'datacenter' WHERE org_type = 'company';
ALTER TABLE tenants ADD CONSTRAINT tenants_org_type_check CHECK (org_type IN ('provider', 'datacenter'));

-- +goose Down
ALTER TABLE tenants DROP CONSTRAINT tenants_org_type_check;
UPDATE tenants SET org_type = 'isp' WHERE org_type = 'provider';
ALTER TABLE tenants ADD CONSTRAINT tenants_org_type_check CHECK (org_type IN ('isp', 'datacenter', 'hosting', 'company'));
