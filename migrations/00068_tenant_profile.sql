-- +goose Up
-- How a tenant uses NOCOne, which sets what it calls the things it groups its network by, and
-- which parts are shown. NULL means not chosen yet; it then works as an ISP does.
ALTER TABLE tenants ADD COLUMN org_type text CHECK (org_type IN ('isp', 'datacenter', 'hosting', 'company'));
ALTER TABLE tenants ADD COLUMN term_singular text NOT NULL DEFAULT '';
ALTER TABLE tenants ADD COLUMN term_plural text NOT NULL DEFAULT '';
ALTER TABLE tenants ADD COLUMN billing_enabled boolean;

-- +goose Down
ALTER TABLE tenants DROP COLUMN billing_enabled;
ALTER TABLE tenants DROP COLUMN term_plural;
ALTER TABLE tenants DROP COLUMN term_singular;
ALTER TABLE tenants DROP COLUMN org_type;
