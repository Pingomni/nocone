-- +goose Up
-- A response action is a request sent to another system when an alert of chosen rules fires or
-- clears: an automation tool, a ticket system, a router's API. It runs by itself, or waits for
-- someone to approve it. Where it goes and what it carries may hold credentials, so they are sealed.
CREATE TABLE response_actions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    enabled      boolean NOT NULL DEFAULT true,
    on_event     text NOT NULL CHECK (on_event IN ('firing', 'resolved')),
    rule_ids     uuid[] NOT NULL DEFAULT '{}',
    mode         text NOT NULL CHECK (mode IN ('auto', 'approval')),
    -- More runs than this in an hour are skipped, so a flapping alert can't hammer the other system.
    max_per_hour integer NOT NULL DEFAULT 10 CHECK (max_per_hour BETWEEN 1 AND 1000),
    -- Shown in lists: the method and host, never the path, headers or body.
    target       text NOT NULL DEFAULT '',
    config       bytea NOT NULL,
    created_by   text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
ALTER TABLE response_actions ENABLE ROW LEVEL SECURITY;
ALTER TABLE response_actions FORCE ROW LEVEL SECURITY;
CREATE POLICY response_actions_tenant ON response_actions USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

CREATE TABLE action_runs (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    action_id    uuid NOT NULL REFERENCES response_actions (id) ON DELETE CASCADE,
    alert_id     uuid REFERENCES alerts (id) ON DELETE SET NULL,
    event        text NOT NULL,
    -- What the alert said when the run was asked for, kept after the alert is gone.
    summary      text NOT NULL DEFAULT '',
    state        text NOT NULL CHECK (state IN ('awaiting', 'queued', 'running', 'done', 'failed', 'rejected', 'expired', 'skipped')),
    detail       text NOT NULL DEFAULT '',
    status_code  integer,
    requested_at timestamptz NOT NULL DEFAULT now(),
    decided_by   text NOT NULL DEFAULT '',
    decided_at   timestamptz,
    ran_at       timestamptz
);
CREATE INDEX action_runs_tenant_idx ON action_runs (tenant_id, requested_at DESC);
CREATE INDEX action_runs_open_idx ON action_runs (state) WHERE state IN ('awaiting', 'queued', 'running');
ALTER TABLE action_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE action_runs FORCE ROW LEVEL SECURITY;
CREATE POLICY action_runs_tenant ON action_runs USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE action_runs;
DROP TABLE response_actions;
