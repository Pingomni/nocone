-- +goose Up
-- IP address management: what's planned, kept beside what devices report. Nothing here is visible to
-- users limited to device groups, because a plan describes the whole network.
CREATE TABLE ipam_sections (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    UNIQUE (tenant_id, name)
);
CREATE TABLE ipam_vrfs (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name        text NOT NULL,
    rd          text NOT NULL DEFAULT '',
    description text NOT NULL DEFAULT '',
    source      text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'discovered')),
    UNIQUE (tenant_id, name)
);
CREATE TABLE ipam_vlans (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    number      integer NOT NULL CHECK (number BETWEEN 1 AND 4094),
    name        text NOT NULL DEFAULT '',
    description text NOT NULL DEFAULT '',
    source      text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'discovered')),
    UNIQUE (tenant_id, number)
);
CREATE TABLE ipam_subnets (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    section_id      uuid NOT NULL REFERENCES ipam_sections (id),
    vrf_id          uuid REFERENCES ipam_vrfs (id) ON DELETE SET NULL,
    vlan_id         uuid REFERENCES ipam_vlans (id) ON DELETE SET NULL,
    cidr            cidr NOT NULL,
    description     text NOT NULL DEFAULT '',
    location        text NOT NULL DEFAULT '',
    threshold       integer NOT NULL DEFAULT 90 CHECK (threshold BETWEEN 0 AND 100),
    scan            boolean NOT NULL DEFAULT false,
    source          text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'discovered')),
    created_at      timestamptz NOT NULL DEFAULT now(),
    scan_started_at timestamptz,
    last_scan_at    timestamptz,
    last_scan_alive integer
);
CREATE UNIQUE INDEX ipam_subnets_unique ON ipam_subnets (tenant_id, cidr, COALESCE(vrf_id, '00000000-0000-0000-0000-000000000000'));
CREATE INDEX ipam_subnets_cidr_idx ON ipam_subnets USING gist (cidr inet_ops);
CREATE TABLE ipam_addresses (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    subnet_id   uuid NOT NULL REFERENCES ipam_subnets (id) ON DELETE CASCADE,
    address     inet NOT NULL,
    state       text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'reserved', 'offline', 'dhcp')),
    hostname    text NOT NULL DEFAULT '',
    description text NOT NULL DEFAULT '',
    owner       text NOT NULL DEFAULT '',
    mac         text NOT NULL DEFAULT '',
    -- The device this address is configured on, and where it was last seen in an ARP table.
    device_id   uuid REFERENCES devices (id) ON DELETE SET NULL,
    port        text NOT NULL DEFAULT '',
    seen_on     text NOT NULL DEFAULT '',
    source      text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'discovered', 'scan')),
    last_seen   timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (subnet_id, address)
);
CREATE INDEX ipam_addresses_address_idx ON ipam_addresses USING gist (address inet_ops);
CREATE INDEX ipam_addresses_tenant_idx ON ipam_addresses (tenant_id);

-- +goose StatementBegin
CREATE FUNCTION ipam_visible(tenant uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT row_visible(tenant) AND COALESCE(current_setting('app.device_scope', true), '') = ''
$$;
-- +goose StatementEnd
ALTER TABLE ipam_sections ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_sections FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_sections_tenant ON ipam_sections USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));
ALTER TABLE ipam_vrfs ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_vrfs FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_vrfs_tenant ON ipam_vrfs USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));
ALTER TABLE ipam_vlans ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_vlans FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_vlans_tenant ON ipam_vlans USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));
ALTER TABLE ipam_subnets ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_subnets FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_subnets_tenant ON ipam_subnets USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));
ALTER TABLE ipam_addresses ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_addresses FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_addresses_tenant ON ipam_addresses USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));

-- +goose Down
DROP TABLE ipam_addresses;
DROP TABLE ipam_subnets;
DROP TABLE ipam_vlans;
DROP TABLE ipam_vrfs;
DROP TABLE ipam_sections;
DROP FUNCTION ipam_visible(uuid);
