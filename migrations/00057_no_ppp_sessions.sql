-- +goose Up
-- Customers' PPP sessions aren't monitored any more: not as ports, not as a count, and not as
-- events. A PPP link of the device's own, such as pppoe-out1, stays.
SET LOCAL app.system = 'on';
DELETE FROM ports WHERE if_type = 23 AND (name LIKE '<%' OR name LIKE 'Virtual-Access%');
DELETE FROM entities WHERE key = 'ppp-sessions';
DELETE FROM device_events WHERE message ~ '^Port (<|Virtual-Access).* session (started|ended|reconnected)$';
DELETE FROM problems WHERE kind = 'session_drop';

-- +goose Down
SELECT 1;
