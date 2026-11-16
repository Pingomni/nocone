package db

// A problem and the alerts on its device are shown as one thing to deal with: alerts sit under the
// device's most urgent open problem, unless they are more urgent than it. Acknowledging either side
// acknowledges the other, so the same incident never needs taking on twice, and alerts someone has
// taken on through their problem stop escalating.

// AckAlertsOfProblem acknowledges the firing alerts shown under a problem. $1 is the problem's id,
// $2 who acknowledged it.
const AckAlertsOfProblem = `
	UPDATE alerts a SET acked_at = now(), acked_by = $2
	FROM problems p
	WHERE p.id = $1 AND p.device_id IS NOT NULL AND a.device_id = p.device_id AND a.state = 'firing' AND a.acked_at IS NULL
	  AND (CASE a.severity WHEN 'critical' THEN 0 WHEN 'serious' THEN 1 WHEN 'warning' THEN 2 ELSE 3 END)
	   >= (CASE p.severity WHEN 'critical' THEN 0 WHEN 'serious' THEN 1 WHEN 'warning' THEN 2 ELSE 3 END)
	  -- Only under its device's most urgent open problem, as the list shows it.
	  AND p.id = (SELECT q.id FROM problems q WHERE q.device_id = p.device_id AND q.state = 'open'
		ORDER BY (CASE q.severity WHEN 'critical' THEN 0 WHEN 'serious' THEN 1 WHEN 'warning' THEN 2 ELSE 3 END), q.opened_at NULLS LAST LIMIT 1)`

// AckProblemOfAlert acknowledges the problem an alert is shown under, if it has one. $1 is the
// alert's id, $2 who acknowledged it.
const AckProblemOfAlert = `
	UPDATE problems p SET acked_by = $2, acked_at = now()
	FROM alerts a
	WHERE a.id = $1 AND a.device_id IS NOT NULL AND p.acked_at IS NULL
	  AND p.id = (SELECT q.id FROM problems q WHERE q.device_id = a.device_id AND q.state = 'open'
		ORDER BY (CASE q.severity WHEN 'critical' THEN 0 WHEN 'serious' THEN 1 WHEN 'warning' THEN 2 ELSE 3 END), q.opened_at NULLS LAST LIMIT 1)
	  AND (CASE a.severity WHEN 'critical' THEN 0 WHEN 'serious' THEN 1 WHEN 'warning' THEN 2 ELSE 3 END)
	   >= (CASE p.severity WHEN 'critical' THEN 0 WHEN 'serious' THEN 1 WHEN 'warning' THEN 2 ELSE 3 END)`
