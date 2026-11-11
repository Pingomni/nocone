-- +goose Up
SET LOCAL app.system = 'on';
-- The port check compared a port with a long average that stopped learning once traffic rose,
-- so an ordinary busy evening looked like a flood. It now looks for a sudden jump from the last
-- few minutes' level, together with a change in packet size. recent is that level: a short
-- running average, held still for at most thirty polls while a jump lasts.
ALTER TABLE ports ADD COLUMN pps_recent double precision NOT NULL DEFAULT 0;
ALTER TABLE ports ADD COLUMN bps_recent double precision NOT NULL DEFAULT 0;
ALTER TABLE ports ADD COLUMN recent_samples integer NOT NULL DEFAULT 0;
ALTER TABLE ports ADD COLUMN recent_skips integer NOT NULL DEFAULT 0;
ALTER TABLE ports DROP COLUMN pps_baseline_mean;
ALTER TABLE ports DROP COLUMN pps_baseline_samples;

-- A tenant with flows can turn the port check off and rely on them alone.
ALTER TABLE ddos_settings ADD COLUMN watch_ports boolean NOT NULL DEFAULT true;

-- What the old check reported was mostly ordinary traffic: it is closed, and removed from history.
DELETE FROM ddos_events WHERE source = 'snmp';

-- +goose Down
ALTER TABLE ddos_settings DROP COLUMN watch_ports;
ALTER TABLE ports ADD COLUMN pps_baseline_mean double precision NOT NULL DEFAULT 0;
ALTER TABLE ports ADD COLUMN pps_baseline_samples integer NOT NULL DEFAULT 0;
ALTER TABLE ports DROP COLUMN recent_skips;
ALTER TABLE ports DROP COLUMN recent_samples;
ALTER TABLE ports DROP COLUMN bps_recent;
ALTER TABLE ports DROP COLUMN pps_recent;
