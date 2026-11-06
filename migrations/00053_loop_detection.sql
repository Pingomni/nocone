-- +goose Up
-- A path trace can find a routing loop: the same routers repeating until the probes run out of hops.
ALTER TABLE trace_targets DROP CONSTRAINT trace_targets_state_check;
ALTER TABLE trace_targets ADD CONSTRAINT trace_targets_state_check CHECK (state IN ('waiting', 'ok', 'latency', 'loss', 'unreachable', 'loop', 'error'));

-- +goose Down
UPDATE trace_targets SET state = 'unreachable' WHERE state = 'loop';
ALTER TABLE trace_targets DROP CONSTRAINT trace_targets_state_check;
ALTER TABLE trace_targets ADD CONSTRAINT trace_targets_state_check CHECK (state IN ('waiting', 'ok', 'latency', 'loss', 'unreachable', 'error'));
