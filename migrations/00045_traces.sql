-- +goose Up
-- Paths traced over and over, to see which hop adds delay or loses packets. History is in the metric store.
CREATE TABLE trace_targets (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name          text NOT NULL,
    host          text NOT NULL,
    method        text NOT NULL DEFAULT 'icmp' CHECK (method IN ('icmp', 'udp', 'tcp')),
    port          integer NOT NULL DEFAULT 443 CHECK (port BETWEEN 1 AND 65535),
    interval_s    integer NOT NULL DEFAULT 10 CHECK (interval_s IN (5, 10, 30, 60, 300)),
    max_hops      integer NOT NULL DEFAULT 30 CHECK (max_hops BETWEEN 1 AND 64),
    loss_warn     numeric NOT NULL DEFAULT 5 CHECK (loss_warn >= 0 AND loss_warn <= 100),
    latency_warn  numeric NOT NULL DEFAULT 0 CHECK (latency_warn >= 0),
    enabled       boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    next_run_at   timestamptz NOT NULL DEFAULT now(),
    last_run_at   timestamptz,
    last_error    text NOT NULL DEFAULT '',
    address       text NOT NULL DEFAULT '',
    reached       boolean NOT NULL DEFAULT false,
    samples       integer NOT NULL DEFAULT 0,
    final_ms      double precision,
    final_avg_ms  double precision,
    final_loss    double precision NOT NULL DEFAULT 0,
    state         text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'ok', 'latency', 'loss', 'unreachable', 'error')),
    diagnosis     text NOT NULL DEFAULT '',
    UNIQUE (tenant_id, name)
);
CREATE INDEX trace_targets_due_idx ON trace_targets (next_run_at) WHERE enabled;
CREATE TABLE trace_hops (
    target_id  uuid NOT NULL REFERENCES trace_targets (id) ON DELETE CASCADE,
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    hop        integer NOT NULL,
    ip         text NOT NULL DEFAULT '',
    name       text NOT NULL DEFAULT '',
    sent       integer NOT NULL DEFAULT 0,
    lost       integer NOT NULL DEFAULT 0,
    last_ms    double precision,
    avg_ms     double precision,
    min_ms     double precision,
    max_ms     double precision,
    PRIMARY KEY (target_id, hop)
);
CREATE TABLE trace_route_changes (
    id        bigserial PRIMARY KEY,
    target_id uuid NOT NULL REFERENCES trace_targets (id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    at        timestamptz NOT NULL,
    was       text[] NOT NULL,
    now_is    text[] NOT NULL
);
CREATE INDEX trace_route_changes_idx ON trace_route_changes (target_id, at DESC);
ALTER TABLE trace_targets ENABLE ROW LEVEL SECURITY;
ALTER TABLE trace_targets FORCE ROW LEVEL SECURITY;
CREATE POLICY trace_targets_tenant ON trace_targets USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));
ALTER TABLE trace_hops ENABLE ROW LEVEL SECURITY;
ALTER TABLE trace_hops FORCE ROW LEVEL SECURITY;
CREATE POLICY trace_hops_tenant ON trace_hops USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));
ALTER TABLE trace_route_changes ENABLE ROW LEVEL SECURITY;
ALTER TABLE trace_route_changes FORCE ROW LEVEL SECURITY;
CREATE POLICY trace_route_changes_tenant ON trace_route_changes USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));

-- +goose Down
DROP TABLE trace_route_changes;
DROP TABLE trace_hops;
DROP TABLE trace_targets;
