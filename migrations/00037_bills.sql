-- +goose Up
CREATE TABLE bills (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name           text NOT NULL,
    kind           text NOT NULL CHECK (kind IN ('cdr', 'quota')),
    commit_bps     bigint NOT NULL DEFAULT 0,
    quota_bytes    bigint NOT NULL DEFAULT 0,
    basis          text NOT NULL DEFAULT 'max' CHECK (basis IN ('max', 'sum')),
    billing_day    integer NOT NULL DEFAULT 1 CHECK (billing_day BETWEEN 1 AND 31),
    customer_id    text NOT NULL DEFAULT '',
    reference      text NOT NULL DEFAULT '',
    notes          text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    last_sample_at timestamptz,
    UNIQUE (tenant_id, name)
);

-- Ports aren't a foreign key, because a port that leaves a device keeps its identity and its history.
CREATE TABLE bill_ports (
    bill_id   uuid NOT NULL REFERENCES bills (id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    port_id   uuid NOT NULL,
    PRIMARY KEY (bill_id, port_id)
);

-- Each five minutes of a bill's traffic, kept for good: the metric store forgets after its retention.
CREATE TABLE bill_samples (
    bill_id   uuid NOT NULL REFERENCES bills (id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    at        timestamptz NOT NULL,
    in_bytes  double precision NOT NULL,
    out_bytes double precision NOT NULL,
    PRIMARY KEY (bill_id, at)
);

-- A finished period, frozen with the terms it was billed on, so that editing a bill can't rewrite it.
CREATE TABLE bill_periods (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    bill_id          uuid NOT NULL REFERENCES bills (id) ON DELETE CASCADE,
    tenant_id        uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    period_start     timestamptz NOT NULL,
    period_end       timestamptz NOT NULL,
    kind             text NOT NULL,
    basis            text NOT NULL,
    commit_bps       bigint NOT NULL,
    quota_bytes      bigint NOT NULL,
    in_95_bps        double precision NOT NULL,
    out_95_bps       double precision NOT NULL,
    rate_95_bps      double precision NOT NULL,
    in_bytes         double precision NOT NULL,
    out_bytes        double precision NOT NULL,
    over_bps         double precision NOT NULL,
    over_bytes       double precision NOT NULL,
    samples          integer NOT NULL,
    expected_samples integer NOT NULL,
    UNIQUE (bill_id, period_start)
);

ALTER TABLE bills ENABLE ROW LEVEL SECURITY;
ALTER TABLE bills FORCE ROW LEVEL SECURITY;
CREATE POLICY bills_tenant ON bills USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE bill_ports ENABLE ROW LEVEL SECURITY;
ALTER TABLE bill_ports FORCE ROW LEVEL SECURITY;
CREATE POLICY bill_ports_tenant ON bill_ports USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE bill_samples ENABLE ROW LEVEL SECURITY;
ALTER TABLE bill_samples FORCE ROW LEVEL SECURITY;
CREATE POLICY bill_samples_tenant ON bill_samples USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE bill_periods ENABLE ROW LEVEL SECURITY;
ALTER TABLE bill_periods FORCE ROW LEVEL SECURITY;
CREATE POLICY bill_periods_tenant ON bill_periods USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE bill_periods;
DROP TABLE bill_samples;
DROP TABLE bill_ports;
DROP TABLE bills;
