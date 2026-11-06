-- +goose Up
-- Rules that put devices and ports in a customer's or project's workspace without anyone picking them:
-- whole device groups, and ports whose description matches a pattern.
ALTER TABLE ipam_clients ADD COLUMN port_patterns text[] NOT NULL DEFAULT '{}';
CREATE TABLE ipam_client_groups (
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    client_id  uuid NOT NULL REFERENCES ipam_clients (id) ON DELETE CASCADE,
    group_id   uuid NOT NULL REFERENCES device_groups (id) ON DELETE CASCADE,
    PRIMARY KEY (client_id, group_id)
);
CREATE INDEX ipam_client_groups_group_idx ON ipam_client_groups (group_id);
ALTER TABLE ipam_client_groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_client_groups FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_client_groups_tenant ON ipam_client_groups USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));

-- How people write a search: plain text is found anywhere, ignoring case; with * or ? the whole text must match.
-- +goose StatementBegin
CREATE FUNCTION text_matches(pattern text, value text) RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN btrim(pattern) = '' THEN false
        WHEN pattern ~ '[*?]' THEN value ILIKE replace(replace(replace(replace(replace(btrim(pattern), '\', '\\'), '%', '\%'), '_', '\_'), '*', '%'), '?', '_')
        ELSE value ILIKE '%' || replace(replace(replace(btrim(pattern), '\', '\\'), '%', '\%'), '_', '\_') || '%'
    END
$$;
-- +goose StatementEnd

-- Which customers or projects a device, or one port on it, belongs to, and why. Used for "who is
-- affected" on alerts and problems. It runs with the caller's rights, so it only sees what they may.
-- +goose StatementBegin
CREATE FUNCTION clients_affected(dev uuid, port uuid) RETURNS TABLE (client_id uuid, name text, why text[]) LANGUAGE sql STABLE AS $$
    WITH ports_in AS (
        SELECT p.id, p.name, p.alias, p.pvid, p.vlans FROM ports p WHERE p.device_id = dev AND (port IS NULL OR p.id = port)
    ), hits AS (
        SELECT d.client_id, 'assigned' AS why FROM ipam_client_devices d WHERE d.device_id = dev
        UNION ALL
        SELECT g.client_id, 'group' FROM ipam_client_groups g JOIN device_group_members m ON m.group_id = g.group_id WHERE m.device_id = dev
        UNION ALL
        SELECT cp.client_id, CASE WHEN port IS NULL THEN 'port' ELSE 'assigned' END FROM ipam_client_ports cp JOIN ports_in p ON p.id = cp.port_id
        UNION ALL
        SELECT c.id, 'description' FROM ipam_clients c JOIN ports_in p ON length(c.name) >= 3 AND text_matches(c.name, p.alias)
        UNION ALL
        SELECT c.id, 'pattern' FROM ipam_clients c CROSS JOIN LATERAL unnest(c.port_patterns) pat JOIN ports_in p ON text_matches(pat, p.alias)
        UNION ALL
        SELECT COALESCE(v.client_id, n.client_id), 'vlan' FROM ipam_vlans v LEFT JOIN ipam_subnets n ON n.vlan_id = v.id AND n.client_id IS NOT NULL
            JOIN ports_in p ON p.pvid = v.number OR p.vlans @> jsonb_build_array(jsonb_build_object('id', v.number))
            WHERE COALESCE(v.client_id, n.client_id) IS NOT NULL
        UNION ALL
        SELECT COALESCE(a.client_id, n.client_id), 'address' FROM ipam_addresses a JOIN ipam_subnets n ON n.id = a.subnet_id
            WHERE port IS NULL AND a.device_id = dev
        UNION ALL
        SELECT COALESCE(a.client_id, n.client_id), 'host' FROM entities e
            JOIN ipam_addresses a ON a.mac <> '' AND lower(a.mac) = lower(e.attrs->>'mac') JOIN ipam_subnets n ON n.id = a.subnet_id
            WHERE e.device_id = dev AND e.kind = 'fdb' AND (port IS NULL OR e.attrs->>'port' IN (SELECT p.name FROM ports_in p))
    )
    SELECT c.id, c.name, array_agg(DISTINCT h.why ORDER BY h.why) FROM hits h JOIN ipam_clients c ON c.id = h.client_id
    WHERE dev IS NOT NULL GROUP BY c.id, c.name ORDER BY lower(c.name)
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION clients_affected(uuid, uuid);
DROP FUNCTION text_matches(text, text);
DROP TABLE ipam_client_groups;
ALTER TABLE ipam_clients DROP COLUMN port_patterns;
