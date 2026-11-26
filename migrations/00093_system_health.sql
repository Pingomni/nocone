-- +goose Up
-- What goes wrong inside the installation itself, kept where an administrator can see it instead of
-- only in the server's log. The same fault is one row with a count, however often it happens.
-- These belong to the installation, not to a tenant, so only platform administrators read them.
CREATE TABLE system_faults (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    -- The fault with everything that varies (ids, addresses, numbers) taken out, hashed.
    fingerprint text NOT NULL UNIQUE,
    source      text NOT NULL CHECK (source IN ('server', 'browser', 'crash')),
    level       text NOT NULL CHECK (level IN ('error', 'warning')),
    title       text NOT NULL,
    -- The latest occurrence in full: the log line's fields, or a stack.
    detail      text NOT NULL DEFAULT '',
    version     text NOT NULL DEFAULT '',
    count       bigint NOT NULL DEFAULT 1,
    first_seen  timestamptz NOT NULL DEFAULT now(),
    last_seen   timestamptz NOT NULL DEFAULT now(),
    -- Set when someone marks it fixed. Cleared if it happens again.
    resolved_at timestamptz
);
CREATE INDEX system_faults_last_seen_idx ON system_faults (last_seen DESC);

-- What people say went wrong, in their own words, with where they were when they said it.
CREATE TABLE problem_reports (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid REFERENCES tenants (id) ON DELETE SET NULL,
    username    text NOT NULL DEFAULT '',
    description text NOT NULL CHECK (length(description) BETWEEN 1 AND 4000),
    page        text NOT NULL DEFAULT '',
    version     text NOT NULL DEFAULT '',
    browser     text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    closed_at   timestamptz
);
CREATE INDEX problem_reports_created_idx ON problem_reports (created_at DESC);

-- A recording of everything a device answers over SNMP, with what identifies its owner replaced,
-- for sending to support when a model isn't fully supported. One per device: a new one replaces it.
CREATE TABLE device_captures (
    device_id    uuid PRIMARY KEY REFERENCES devices (id) ON DELETE CASCADE,
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    status       text NOT NULL CHECK (status IN ('running', 'done', 'failed')),
    error        text NOT NULL DEFAULT '',
    note         text NOT NULL DEFAULT '',
    value_count  integer NOT NULL DEFAULT 0,
    -- The recording, gzipped.
    data         bytea,
    requested_by text NOT NULL DEFAULT '',
    started_at   timestamptz NOT NULL DEFAULT now(),
    finished_at  timestamptz
);
ALTER TABLE device_captures ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_captures FORCE ROW LEVEL SECURITY;
CREATE POLICY device_captures_tenant ON device_captures USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE device_captures;
DROP TABLE problem_reports;
DROP TABLE system_faults;
