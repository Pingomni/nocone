-- +goose Up
-- Who an address is for and what it's used for, and fields each network operator defines for itself.
CREATE TABLE ipam_clients (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name        text NOT NULL,
    contact     text NOT NULL DEFAULT '',
    email       text NOT NULL DEFAULT '',
    phone       text NOT NULL DEFAULT '',
    notes       text NOT NULL DEFAULT '',
    source      text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'discovered')),
    custom      jsonb NOT NULL DEFAULT '{}',
    UNIQUE (tenant_id, name)
);
CREATE TABLE ipam_services (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    custom      jsonb NOT NULL DEFAULT '{}',
    UNIQUE (tenant_id, name)
);
CREATE TABLE ipam_fields (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    applies_to text NOT NULL CHECK (applies_to IN ('subnet', 'address', 'vlan', 'vrf', 'client', 'service')),
    name       text NOT NULL,
    kind       text NOT NULL DEFAULT 'text' CHECK (kind IN ('text', 'number', 'date', 'choice', 'link')),
    choices    text[] NOT NULL DEFAULT '{}',
    required   boolean NOT NULL DEFAULT false,
    position   integer NOT NULL DEFAULT 0,
    UNIQUE (tenant_id, applies_to, name)
);
ALTER TABLE ipam_subnets
    ADD COLUMN client_id  uuid REFERENCES ipam_clients (id) ON DELETE SET NULL,
    ADD COLUMN service_id uuid REFERENCES ipam_services (id) ON DELETE SET NULL,
    ADD COLUMN custom     jsonb NOT NULL DEFAULT '{}';
ALTER TABLE ipam_addresses
    ADD COLUMN client_id  uuid REFERENCES ipam_clients (id) ON DELETE SET NULL,
    ADD COLUMN service_id uuid REFERENCES ipam_services (id) ON DELETE SET NULL,
    ADD COLUMN vlan_id    uuid REFERENCES ipam_vlans (id) ON DELETE SET NULL,
    ADD COLUMN vrf_id     uuid REFERENCES ipam_vrfs (id) ON DELETE SET NULL,
    ADD COLUMN custom     jsonb NOT NULL DEFAULT '{}';
ALTER TABLE ipam_vlans
    ADD COLUMN client_id  uuid REFERENCES ipam_clients (id) ON DELETE SET NULL,
    ADD COLUMN service_id uuid REFERENCES ipam_services (id) ON DELETE SET NULL,
    ADD COLUMN custom     jsonb NOT NULL DEFAULT '{}';
ALTER TABLE ipam_vrfs
    ADD COLUMN client_id  uuid REFERENCES ipam_clients (id) ON DELETE SET NULL,
    ADD COLUMN custom     jsonb NOT NULL DEFAULT '{}';
CREATE INDEX ipam_subnets_client_idx ON ipam_subnets (client_id);
CREATE INDEX ipam_addresses_client_idx ON ipam_addresses (client_id);
CREATE INDEX ipam_addresses_vlan_idx ON ipam_addresses (vlan_id);
ALTER TABLE ipam_clients ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_clients FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_clients_tenant ON ipam_clients USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));
ALTER TABLE ipam_services ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_services FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_services_tenant ON ipam_services USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));
ALTER TABLE ipam_fields ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_fields FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_fields_tenant ON ipam_fields USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));

-- +goose Down
ALTER TABLE ipam_vrfs DROP COLUMN client_id, DROP COLUMN custom;
ALTER TABLE ipam_vlans DROP COLUMN client_id, DROP COLUMN service_id, DROP COLUMN custom;
ALTER TABLE ipam_addresses DROP COLUMN client_id, DROP COLUMN service_id, DROP COLUMN vlan_id, DROP COLUMN vrf_id, DROP COLUMN custom;
ALTER TABLE ipam_subnets DROP COLUMN client_id, DROP COLUMN service_id, DROP COLUMN custom;
DROP TABLE ipam_fields;
DROP TABLE ipam_services;
DROP TABLE ipam_clients;
