-- +goose Up
-- The same index twice, and one the unique (tenant_id, name) index already covers.
DROP INDEX device_events_tenant_at_idx;
DROP INDEX collectors_tenant_idx;

-- DDoS settings lived in two tables, one for finding attacks and one for blackholing them. They
-- are one tenant's settings for one feature, so they are kept together.
ALTER TABLE ddos_settings
    ADD COLUMN mitigation_mode        text NOT NULL DEFAULT 'off' CHECK (mitigation_mode IN ('off', 'manual', 'auto')),
    ADD COLUMN mitigation_minutes     integer NOT NULL DEFAULT 60 CHECK (mitigation_minutes BETWEEN 5 AND 1440),
    ADD COLUMN mitigation_max_active  integer NOT NULL DEFAULT 5 CHECK (mitigation_max_active BETWEEN 1 AND 100),
    ADD COLUMN mitigation_communities text NOT NULL DEFAULT '65535:666' CHECK (length(mitigation_communities) <= 300),
    ADD COLUMN mitigation_next_hop    text NOT NULL DEFAULT '192.0.2.1',
    ADD COLUMN mitigation_next_hop6   text NOT NULL DEFAULT '100::1',
    ADD COLUMN mitigation_protected   text NOT NULL DEFAULT '' CHECK (length(mitigation_protected) <= 20000);
INSERT INTO ddos_settings (tenant_id, mitigation_mode, mitigation_minutes, mitigation_max_active, mitigation_communities, mitigation_next_hop, mitigation_next_hop6, mitigation_protected)
    SELECT tenant_id, mode, minutes, max_active, communities, next_hop, next_hop6, protected FROM ddos_mitigation_settings
    ON CONFLICT (tenant_id) DO UPDATE SET mitigation_mode = EXCLUDED.mitigation_mode, mitigation_minutes = EXCLUDED.mitigation_minutes,
        mitigation_max_active = EXCLUDED.mitigation_max_active, mitigation_communities = EXCLUDED.mitigation_communities,
        mitigation_next_hop = EXCLUDED.mitigation_next_hop, mitigation_next_hop6 = EXCLUDED.mitigation_next_hop6, mitigation_protected = EXCLUDED.mitigation_protected;
DROP TABLE ddos_mitigation_settings;

-- +goose Down
CREATE TABLE ddos_mitigation_settings (
    tenant_id   uuid PRIMARY KEY REFERENCES tenants (id) ON DELETE CASCADE,
    mode        text NOT NULL DEFAULT 'off' CHECK (mode IN ('off', 'manual', 'auto')),
    minutes     integer NOT NULL DEFAULT 60 CHECK (minutes BETWEEN 5 AND 1440),
    max_active  integer NOT NULL DEFAULT 5 CHECK (max_active BETWEEN 1 AND 100),
    communities text NOT NULL DEFAULT '65535:666' CHECK (length(communities) <= 300),
    next_hop    text NOT NULL DEFAULT '192.0.2.1',
    next_hop6   text NOT NULL DEFAULT '100::1',
    protected   text NOT NULL DEFAULT '' CHECK (length(protected) <= 20000),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE ddos_mitigation_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE ddos_mitigation_settings FORCE ROW LEVEL SECURITY;
CREATE POLICY ddos_mitigation_settings_tenant ON ddos_mitigation_settings USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
INSERT INTO ddos_mitigation_settings (tenant_id, mode, minutes, max_active, communities, next_hop, next_hop6, protected)
    SELECT tenant_id, mitigation_mode, mitigation_minutes, mitigation_max_active, mitigation_communities, mitigation_next_hop, mitigation_next_hop6, mitigation_protected FROM ddos_settings;
ALTER TABLE ddos_settings DROP COLUMN mitigation_mode, DROP COLUMN mitigation_minutes, DROP COLUMN mitigation_max_active,
    DROP COLUMN mitigation_communities, DROP COLUMN mitigation_next_hop, DROP COLUMN mitigation_next_hop6, DROP COLUMN mitigation_protected;
CREATE INDEX collectors_tenant_idx ON collectors (tenant_id);
CREATE INDEX device_events_tenant_at_idx ON device_events (tenant_id, at DESC);
