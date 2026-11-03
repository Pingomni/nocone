-- +goose Up
-- A port's usual traffic for each hour of the week, in UTC, so that a port busy every morning isn't
-- called unusual every morning.
CREATE TABLE port_baseline_hours (
    port_id      uuid NOT NULL REFERENCES ports (id) ON DELETE CASCADE,
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    hour_of_week smallint NOT NULL CHECK (hour_of_week BETWEEN 0 AND 167),
    mean         double precision NOT NULL,
    variance     double precision NOT NULL DEFAULT 0,
    samples      integer NOT NULL DEFAULT 1,
    updated_at   timestamptz NOT NULL,
    PRIMARY KEY (port_id, hour_of_week)
);
ALTER TABLE port_baseline_hours ENABLE ROW LEVEL SECURITY;
ALTER TABLE port_baseline_hours FORCE ROW LEVEL SECURITY;
CREATE POLICY port_baseline_hours_tenant ON port_baseline_hours USING (row_visible(tenant_id)) WITH CHECK (row_visible(tenant_id));

-- +goose Down
DROP TABLE port_baseline_hours;
