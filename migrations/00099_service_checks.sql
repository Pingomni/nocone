-- +goose Up
-- Service checks grow up: they can be paused, wait for several failures before alerting, look for
-- text in a page, accept a private certificate, and ping. Each run is kept for a month, for uptime,
-- a response-time graph and a list of outages.
ALTER TABLE service_checks
    ADD COLUMN enabled      boolean NOT NULL DEFAULT true,
    ADD COLUMN fail_after   integer NOT NULL DEFAULT 1 CHECK (fail_after BETWEEN 1 AND 10),
    ADD COLUMN timeout_s    integer NOT NULL DEFAULT 10 CHECK (timeout_s BETWEEN 1 AND 60),
    ADD COLUMN contains     text NOT NULL DEFAULT '' CHECK (length(contains) <= 200),
    ADD COLUMN insecure     boolean NOT NULL DEFAULT false,
    ADD COLUMN cert_days    integer NOT NULL DEFAULT 21 CHECK (cert_days BETWEEN 1 AND 365),
    ADD COLUMN fails        integer NOT NULL DEFAULT 0,
    ADD COLUMN status_since timestamptz;
ALTER TABLE service_checks DROP CONSTRAINT service_checks_kind_check;
ALTER TABLE service_checks ADD CONSTRAINT service_checks_kind_check CHECK (kind IN ('http', 'tcp', 'dns', 'tls', 'ping'));

CREATE TABLE service_check_results (
    id         bigserial PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    check_id   uuid NOT NULL REFERENCES service_checks (id) ON DELETE CASCADE,
    at         timestamptz NOT NULL DEFAULT now(),
    ok         boolean NOT NULL,
    latency_ms real,
    detail     text NOT NULL DEFAULT ''
);
CREATE INDEX service_check_results_check_idx ON service_check_results (check_id, at DESC);
CREATE INDEX service_check_results_at_idx ON service_check_results (at);
ALTER TABLE service_check_results ENABLE ROW LEVEL SECURITY;
ALTER TABLE service_check_results FORCE ROW LEVEL SECURITY;
CREATE POLICY service_check_results_tenant ON service_check_results USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE service_check_results;
DELETE FROM service_checks WHERE kind = 'ping';
ALTER TABLE service_checks DROP CONSTRAINT service_checks_kind_check;
ALTER TABLE service_checks ADD CONSTRAINT service_checks_kind_check CHECK (kind IN ('http', 'tcp', 'dns', 'tls'));
ALTER TABLE service_checks DROP COLUMN enabled, DROP COLUMN fail_after, DROP COLUMN timeout_s, DROP COLUMN contains, DROP COLUMN insecure, DROP COLUMN cert_days, DROP COLUMN fails, DROP COLUMN status_since;
