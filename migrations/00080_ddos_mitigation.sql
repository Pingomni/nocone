-- +goose Up
-- Blackholing an address under attack: its route is announced over BGP to the tenant's routers,
-- marked so they drop the traffic. It is off until a tenant turns it on, only ever for single
-- addresses inside the networks the tenant listed as its own, and always for a limited time.
CREATE TABLE ddos_mitigation_settings (
    tenant_id   uuid PRIMARY KEY REFERENCES tenants (id) ON DELETE CASCADE,
    -- off: nothing. manual: an attack is offered for blackholing and someone decides. auto: it is
    -- blackholed as soon as it is found.
    mode        text NOT NULL DEFAULT 'off' CHECK (mode IN ('off', 'manual', 'auto')),
    minutes     integer NOT NULL DEFAULT 60 CHECK (minutes BETWEEN 5 AND 1440),
    max_active  integer NOT NULL DEFAULT 5 CHECK (max_active BETWEEN 1 AND 100),
    communities text NOT NULL DEFAULT '65535:666' CHECK (length(communities) <= 300),
    next_hop    text NOT NULL DEFAULT '192.0.2.1',
    next_hop6   text NOT NULL DEFAULT '100::1',
    -- Addresses and networks never blackholed, one a line: name servers, routers, this server.
    protected   text NOT NULL DEFAULT '' CHECK (length(protected) <= 20000),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE ddos_mitigation_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE ddos_mitigation_settings FORCE ROW LEVEL SECURITY;
CREATE POLICY ddos_mitigation_settings_tenant ON ddos_mitigation_settings USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

CREATE TABLE bgp_peers (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    address      text NOT NULL,
    port         integer NOT NULL DEFAULT 179 CHECK (port BETWEEN 1 AND 65535),
    local_as     bigint NOT NULL CHECK (local_as BETWEEN 1 AND 4294967295),
    peer_as      bigint NOT NULL CHECK (peer_as BETWEEN 1 AND 4294967295),
    router_id    text NOT NULL,
    enabled      boolean NOT NULL DEFAULT true,
    -- How the session stands, written by the server that holds it.
    established  boolean NOT NULL DEFAULT false,
    state_detail text NOT NULL DEFAULT '',
    state_at     timestamptz,
    announced    integer NOT NULL DEFAULT 0,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
ALTER TABLE bgp_peers ENABLE ROW LEVEL SECURITY;
ALTER TABLE bgp_peers FORCE ROW LEVEL SECURITY;
CREATE POLICY bgp_peers_tenant ON bgp_peers USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

CREATE TABLE ddos_mitigations (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    event_id     uuid REFERENCES ddos_events (id) ON DELETE SET NULL,
    target       text NOT NULL,
    -- proposed: offered, waiting for someone. active: announced. ended: taken back. refused: a
    -- safety rule said no; reason says which.
    state        text NOT NULL CHECK (state IN ('proposed', 'active', 'ended', 'refused')),
    reason       text NOT NULL DEFAULT '',
    requested_at timestamptz NOT NULL DEFAULT now(),
    started_at   timestamptz,
    ends_at      timestamptz,
    ended_at     timestamptz,
    started_by   text NOT NULL DEFAULT '',
    ended_by     text NOT NULL DEFAULT ''
);
CREATE INDEX ddos_mitigations_tenant_idx ON ddos_mitigations (tenant_id, requested_at DESC);
CREATE UNIQUE INDEX ddos_mitigations_live_idx ON ddos_mitigations (tenant_id, target) WHERE state IN ('proposed', 'active');
ALTER TABLE ddos_mitigations ENABLE ROW LEVEL SECURITY;
ALTER TABLE ddos_mitigations FORCE ROW LEVEL SECURITY;
CREATE POLICY ddos_mitigations_tenant ON ddos_mitigations USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE ddos_mitigations;
DROP TABLE bgp_peers;
DROP TABLE ddos_mitigation_settings;
