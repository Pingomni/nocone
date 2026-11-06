-- +goose Up
-- A channel can be on duty only at certain times: {"tz": "Europe/Tirane", "windows": [{"days": [1,2,3,4,5],
-- "from": "08:00", "to": "18:00"}]}, days counted 1 for Monday to 7 for Sunday. NULL means always.
ALTER TABLE notification_channels ADD COLUMN duty jsonb;

-- +goose StatementBegin
-- A window whose end is before its start runs overnight, into the next day; one that starts and
-- ends at the same time lasts the whole day.
CREATE FUNCTION channel_on_duty(duty jsonb, at timestamptz) RETURNS boolean LANGUAGE plpgsql STABLE AS $$
DECLARE
    local timestamp;
    dow   int;
    prev  int;
    t     time;
    w     jsonb;
    f     time;
    e     time;
    days  int[];
BEGIN
    IF duty IS NULL OR jsonb_array_length(COALESCE(duty->'windows', '[]')) = 0 THEN
        RETURN true;
    END IF;
    local := at AT TIME ZONE COALESCE(NULLIF(duty->>'tz', ''), 'UTC');
    dow := extract(isodow FROM local);
    prev := CASE WHEN dow = 1 THEN 7 ELSE dow - 1 END;
    t := local::time;
    FOR w IN SELECT * FROM jsonb_array_elements(duty->'windows') LOOP
        days := ARRAY(SELECT jsonb_array_elements_text(w->'days')::int);
        f := (w->>'from')::time;
        e := (w->>'to')::time;
        IF f < e THEN
            IF dow = ANY (days) AND t >= f AND t < e THEN RETURN true; END IF;
        ELSE
            IF dow = ANY (days) AND t >= f THEN RETURN true; END IF;
            IF prev = ANY (days) AND t < e THEN RETURN true; END IF;
        END IF;
    END LOOP;
    RETURN false;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION channel_on_duty(jsonb, timestamptz);
ALTER TABLE notification_channels DROP COLUMN duty;
