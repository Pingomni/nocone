-- +goose Up
-- Problems NOCOne worked out for itself from what it collects, about one device or the whole network.
CREATE TABLE problems (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    device_id      uuid REFERENCES devices (id) ON DELETE CASCADE,
    key            text NOT NULL,
    kind           text NOT NULL,
    severity       text NOT NULL CHECK (severity IN ('warning', 'serious', 'critical')),
    -- Watching means seen, but not for long enough yet to tell anyone.
    state          text NOT NULL CHECK (state IN ('watching', 'open', 'resolved')),
    title          text NOT NULL,
    cause          text NOT NULL DEFAULT '',
    advice         text NOT NULL DEFAULT '',
    evidence       jsonb NOT NULL DEFAULT '[]',
    occurrences    integer NOT NULL DEFAULT 1,
    first_seen     timestamptz NOT NULL,
    last_seen      timestamptz NOT NULL,
    opened_at      timestamptz,
    resolved_at    timestamptz,
    acked_by       text NOT NULL DEFAULT '',
    acked_at       timestamptz
);
CREATE UNIQUE INDEX problems_one_live ON problems (tenant_id, key) WHERE state <> 'resolved';
CREATE INDEX problems_tenant_idx ON problems (tenant_id, state, opened_at DESC);
CREATE INDEX problems_device_idx ON problems (device_id, state);
ALTER TABLE problems ENABLE ROW LEVEL SECURITY;
ALTER TABLE problems FORCE ROW LEVEL SECURITY;
-- A problem about the whole network names many devices, so device_in_scope(NULL) hides it from scoped users.
CREATE POLICY problems_tenant ON problems USING (row_visible(tenant_id) AND device_in_scope(device_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE problems;
