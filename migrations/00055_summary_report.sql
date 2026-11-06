-- +goose Up
-- A network summary, which can also go to Telegram.
ALTER TABLE report_schedules DROP CONSTRAINT report_schedules_report_check;
ALTER TABLE report_schedules ADD CONSTRAINT report_schedules_report_check CHECK (report IN ('summary', 'availability', 'capacity', 'billing'));

-- +goose Down
DELETE FROM report_schedules WHERE report = 'summary';
ALTER TABLE report_schedules DROP CONSTRAINT report_schedules_report_check;
ALTER TABLE report_schedules ADD CONSTRAINT report_schedules_report_check CHECK (report IN ('availability', 'capacity', 'billing'));
