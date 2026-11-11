-- +goose Up
-- An escalation policy is a chain: if an alert stays unacknowledged, tell these channels after ten
-- minutes, those after thirty, and so on. Rules share policies, so the chain is set once.
-- steps: [{"after_s": 600, "channel_ids": ["..."]}, ...], in order of after_s.
CREATE TABLE escalation_policies (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    steps      jsonb NOT NULL DEFAULT '[]',
    -- After the last step, tell its channels again this often until someone acknowledges. 0 is never.
    repeat_s   integer NOT NULL DEFAULT 0 CHECK (repeat_s = 0 OR repeat_s BETWEEN 300 AND 604800),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
ALTER TABLE escalation_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE escalation_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY escalation_policies_tenant ON escalation_policies USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

ALTER TABLE alert_rules ADD COLUMN escalation_policy_id uuid REFERENCES escalation_policies (id) ON DELETE SET NULL;
-- How many of its policy's steps an alert has been through.
ALTER TABLE alerts ADD COLUMN escalation_step integer NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE alerts DROP COLUMN escalation_step;
ALTER TABLE alert_rules DROP COLUMN escalation_policy_id;
DROP TABLE escalation_policies;
