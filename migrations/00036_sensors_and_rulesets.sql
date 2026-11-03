-- +goose Up
ALTER TABLE entities
    ADD COLUMN baseline_value   double precision,
    ADD COLUMN limit_warn_low   double precision,
    ADD COLUMN limit_warn_high  double precision,
    ADD COLUMN limits_auto      boolean NOT NULL DEFAULT true,
    ADD COLUMN event            text NOT NULL DEFAULT '',
    ADD COLUMN event_changed_at timestamptz;

ALTER TABLE ports
    ADD COLUMN in_ucast_rate  double precision NOT NULL DEFAULT 0,
    ADD COLUMN out_ucast_rate double precision NOT NULL DEFAULT 0,
    ADD COLUMN in_mcast_rate  double precision NOT NULL DEFAULT 0,
    ADD COLUMN out_mcast_rate double precision NOT NULL DEFAULT 0,
    ADD COLUMN in_bcast_rate  double precision NOT NULL DEFAULT 0,
    ADD COLUMN out_bcast_rate double precision NOT NULL DEFAULT 0;

-- Associations become a tree of AND and OR groups. No checker used the old form when this was written.
ALTER TABLE alert_rules ADD COLUMN ruleset jsonb NOT NULL DEFAULT '{"condition":"AND","rules":[]}';
ALTER TABLE alert_rules DROP COLUMN associations;

-- What a checker that compares with @previous saw at the last two polls.
CREATE TABLE checker_state (
    rule_id    uuid NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    entity_key text NOT NULL,
    current    jsonb NOT NULL DEFAULT '{}',
    previous   jsonb NOT NULL DEFAULT '{}',
    polled_at  timestamptz,
    PRIMARY KEY (rule_id, entity_key)
);
ALTER TABLE checker_state ENABLE ROW LEVEL SECURITY;
ALTER TABLE checker_state FORCE ROW LEVEL SECURITY;
CREATE POLICY checker_state_tenant ON checker_state USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE checker_state;
ALTER TABLE alert_rules ADD COLUMN associations jsonb NOT NULL DEFAULT '[]';
ALTER TABLE alert_rules DROP COLUMN ruleset;
ALTER TABLE ports DROP COLUMN in_ucast_rate, DROP COLUMN out_ucast_rate, DROP COLUMN in_mcast_rate, DROP COLUMN out_mcast_rate, DROP COLUMN in_bcast_rate, DROP COLUMN out_bcast_rate;
ALTER TABLE entities DROP COLUMN baseline_value, DROP COLUMN limit_warn_low, DROP COLUMN limit_warn_high, DROP COLUMN limits_auto, DROP COLUMN event, DROP COLUMN event_changed_at;
