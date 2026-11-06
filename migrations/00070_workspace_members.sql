-- +goose Up
-- Devices and ports a person put in a customer's or project's workspace, beside what's found from its IPs.
CREATE TABLE ipam_client_devices (
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    client_id  uuid NOT NULL REFERENCES ipam_clients (id) ON DELETE CASCADE,
    device_id  uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    added_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (client_id, device_id)
);
CREATE TABLE ipam_client_ports (
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    client_id  uuid NOT NULL REFERENCES ipam_clients (id) ON DELETE CASCADE,
    port_id    uuid NOT NULL REFERENCES ports (id) ON DELETE CASCADE,
    added_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (client_id, port_id)
);
CREATE INDEX ipam_client_devices_device_idx ON ipam_client_devices (device_id);
CREATE INDEX ipam_client_ports_port_idx ON ipam_client_ports (port_id);
ALTER TABLE ipam_client_devices ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_client_devices FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_client_devices_tenant ON ipam_client_devices USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));
ALTER TABLE ipam_client_ports ENABLE ROW LEVEL SECURITY;
ALTER TABLE ipam_client_ports FORCE ROW LEVEL SECURITY;
CREATE POLICY ipam_client_ports_tenant ON ipam_client_ports USING (ipam_visible(tenant_id)) WITH CHECK (ipam_visible(tenant_id));

-- +goose Down
DROP TABLE ipam_client_ports;
DROP TABLE ipam_client_devices;
