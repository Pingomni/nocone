-- +goose Up
CREATE TABLE discovery_jobs (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    target      text NOT NULL,
    status      text NOT NULL CHECK (status IN ('running', 'done', 'failed')),
    total       integer NOT NULL DEFAULT 0,
    scanned     integer NOT NULL DEFAULT 0,
    found       integer NOT NULL DEFAULT 0,
    added       integer NOT NULL DEFAULT 0,
    error       text NOT NULL DEFAULT '',
    started_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX discovery_jobs_tenant_idx ON discovery_jobs (tenant_id, started_at DESC);
ALTER TABLE discovery_jobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE discovery_jobs FORCE ROW LEVEL SECURITY;
CREATE POLICY discovery_jobs_tenant ON discovery_jobs USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- Tenants set up before these rule kinds existed get them too.
SET LOCAL app.system = 'on';
INSERT INTO alert_rules (tenant_id, name, kind, for_seconds, severity)
SELECT id, 'SNMP not answering', 'snmp_down', 300, 'warning' FROM tenants t
WHERE alert_rules_seeded AND NOT EXISTS (SELECT 1 FROM alert_rules r WHERE r.tenant_id = t.id AND r.kind = 'snmp_down');
INSERT INTO alert_rules (tenant_id, name, kind, for_seconds, severity)
SELECT id, 'Hardware or routing problem', 'entity_state', 120, 'serious' FROM tenants t
WHERE alert_rules_seeded AND NOT EXISTS (SELECT 1 FROM alert_rules r WHERE r.tenant_id = t.id AND r.kind = 'entity_state');

-- +goose Down
DROP TABLE discovery_jobs;
