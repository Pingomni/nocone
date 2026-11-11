-- +goose Up
-- Two more signs of an attack than sheer volume: many different outside addresses reaching one of
-- the tenant's own at once, and a high rate of new connection attempts. Each has a minimum, and
-- like volume is compared with what is usual for that address. 0 turns a rule off.
ALTER TABLE ddos_settings ADD COLUMN min_sources integer NOT NULL DEFAULT 300 CHECK (min_sources = 0 OR min_sources BETWEEN 10 AND 10000000);
ALTER TABLE ddos_settings ADD COLUMN min_syn_pps integer NOT NULL DEFAULT 2000 CHECK (min_syn_pps = 0 OR min_syn_pps BETWEEN 10 AND 1000000000);
ALTER TABLE ddos_baselines ADD COLUMN sources double precision NOT NULL DEFAULT 0;
ALTER TABLE ddos_baselines ADD COLUMN syn_pps double precision NOT NULL DEFAULT 0;
-- Which signs opened an attack, for people to read.
ALTER TABLE ddos_events ADD COLUMN signs text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE ddos_events DROP COLUMN signs;
ALTER TABLE ddos_baselines DROP COLUMN syn_pps;
ALTER TABLE ddos_baselines DROP COLUMN sources;
ALTER TABLE ddos_settings DROP COLUMN min_syn_pps;
ALTER TABLE ddos_settings DROP COLUMN min_sources;
