-- +goose Up
-- The monthly report, a document with a page for each device, can be sent on a schedule too.
ALTER TABLE report_schedules DROP CONSTRAINT report_schedules_report_check;
ALTER TABLE report_schedules ADD CONSTRAINT report_schedules_report_check CHECK (
    report IN ('summary', 'availability', 'capacity', 'billing', 'monthly') AND custom_report_id IS NULL
    OR report = 'custom' AND custom_report_id IS NOT NULL);

-- +goose Down
DELETE FROM report_schedules WHERE report = 'monthly';
ALTER TABLE report_schedules DROP CONSTRAINT report_schedules_report_check;
ALTER TABLE report_schedules ADD CONSTRAINT report_schedules_report_check CHECK (
    report IN ('summary', 'availability', 'capacity', 'billing') AND custom_report_id IS NULL
    OR report = 'custom' AND custom_report_id IS NOT NULL);
