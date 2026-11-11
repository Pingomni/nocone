-- +goose Up
-- The audit log can be sent on as it is written, to a SIEM or any system that wants to know what
-- people and the system did: over syslog, to Splunk, or as JSON to a web address. Where it goes
-- may hold a token, so it is sealed. cursor is the last audit record sent.
CREATE TABLE audit_forwarders (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    kind         text NOT NULL CHECK (kind IN ('syslog', 'webhook', 'splunk')),
    enabled      boolean NOT NULL DEFAULT true,
    -- Shown in lists: the host, never a path or token.
    target       text NOT NULL DEFAULT '',
    config       bytea NOT NULL,
    cursor       bigint NOT NULL DEFAULT 0,
    sent         bigint NOT NULL DEFAULT 0,
    last_sent_at timestamptz,
    last_error   text NOT NULL DEFAULT '',
    failing_since timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
ALTER TABLE audit_forwarders ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_forwarders FORCE ROW LEVEL SECURITY;
CREATE POLICY audit_forwarders_tenant ON audit_forwarders USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE audit_forwarders;
