-- +goose Up
-- +goose StatementBegin
-- Tenant-owned rows are visible to their tenant, or to background system work like polling.
CREATE FUNCTION row_visible(row_tenant uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT row_tenant = NULLIF(current_setting('app.tenant_id', true), '')::uuid
        OR current_setting('app.system', true) = 'on'
$$;
-- +goose StatementEnd

CREATE TABLE devices (
    id               uuid PRIMARY KEY,
    tenant_id        uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    host             text NOT NULL,
    port             integer NOT NULL DEFAULT 161 CHECK (port BETWEEN 1 AND 65535),
    display_name     text NOT NULL DEFAULT '',
    snmp_version     text NOT NULL CHECK (snmp_version IN ('2c', '3')),
    snmp_secret      bytea NOT NULL,
    poll_interval_s  integer NOT NULL DEFAULT 60 CHECK (poll_interval_s >= 5),
    next_poll_at     timestamptz NOT NULL DEFAULT now(),
    status           text NOT NULL DEFAULT 'unknown' CHECK (status IN ('unknown', 'up', 'down')),
    status_reason    text NOT NULL DEFAULT '',
    sys_name         text NOT NULL DEFAULT '',
    sys_descr        text NOT NULL DEFAULT '',
    sys_object_id    text NOT NULL DEFAULT '',
    sys_location     text NOT NULL DEFAULT '',
    sys_contact      text NOT NULL DEFAULT '',
    uptime_s         bigint NOT NULL DEFAULT 0,
    cpu_percent      real,
    last_polled_at   timestamptz,
    last_poll_ms     integer NOT NULL DEFAULT 0,
    created_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, host, port)
);
CREATE INDEX devices_due_idx ON devices (next_poll_at);

CREATE TABLE ports (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    device_id   uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    if_index    integer NOT NULL,
    name        text NOT NULL DEFAULT '',
    alias       text NOT NULL DEFAULT '',
    if_type     integer NOT NULL DEFAULT 0,
    speed_bps   bigint NOT NULL DEFAULT 0,
    admin_up    boolean NOT NULL DEFAULT false,
    oper_up     boolean NOT NULL DEFAULT false,
    in_bps      double precision NOT NULL DEFAULT 0,
    out_bps     double precision NOT NULL DEFAULT 0,
    in_errors   bigint NOT NULL DEFAULT 0,
    out_errors  bigint NOT NULL DEFAULT 0,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (device_id, if_index)
);
CREATE INDEX ports_tenant_idx ON ports (tenant_id);

CREATE TABLE device_events (
    id        bigserial PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    device_id uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    severity  text NOT NULL CHECK (severity IN ('good', 'warning', 'serious', 'critical')),
    message   text NOT NULL,
    at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX device_events_device_idx ON device_events (device_id, at DESC);
CREATE INDEX device_events_tenant_idx ON device_events (tenant_id, at DESC);

ALTER TABLE devices ENABLE ROW LEVEL SECURITY;
ALTER TABLE devices FORCE ROW LEVEL SECURITY;
CREATE POLICY devices_tenant ON devices USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE ports ENABLE ROW LEVEL SECURITY;
ALTER TABLE ports FORCE ROW LEVEL SECURITY;
CREATE POLICY ports_tenant ON ports USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));
ALTER TABLE device_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_events FORCE ROW LEVEL SECURITY;
CREATE POLICY device_events_tenant ON device_events USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE device_events;
DROP TABLE ports;
DROP TABLE devices;
DROP FUNCTION row_visible(uuid);
