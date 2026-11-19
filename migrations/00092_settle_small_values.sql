-- +goose Up
-- Running averages that a quiet port keeps shrinking (its recent level, its baselines) would, after
-- thousands of polls, reach numbers too small for arithmetic: Postgres then refuses with
-- "value out of range: underflow" and the device's whole poll is lost. Anything this small is zero.
-- +goose StatementBegin
CREATE FUNCTION settle(x double precision) RETURNS double precision LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT CASE WHEN abs(x) < 1e-9 THEN 0 ELSE x END
$$;
-- +goose StatementEnd
UPDATE ports SET pps_recent = settle(pps_recent), bps_recent = settle(bps_recent), baseline_mean = settle(baseline_mean), baseline_var = settle(baseline_var)
    WHERE abs(pps_recent) < 1e-9 AND pps_recent <> 0 OR abs(bps_recent) < 1e-9 AND bps_recent <> 0
       OR abs(baseline_mean) < 1e-9 AND baseline_mean <> 0 OR abs(baseline_var) < 1e-9 AND baseline_var <> 0;
UPDATE port_baseline_hours SET mean = settle(mean), variance = settle(variance)
    WHERE abs(mean) < 1e-9 AND mean <> 0 OR abs(variance) < 1e-9 AND variance <> 0;

-- +goose Down
DROP FUNCTION settle(double precision);
