package ingest

import (
	"context"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Some equipment reports its faults only by trap: a tape library says a drive needs cleaning or its
// robot is stuck this way, and nowhere a poll can read. Those traps become lines in the device's
// event log, in words, so that they show on its page and can raise alerts.

const (
	smlRoot       = "1.3.6.1.4.1.14851.3.1"
	smlTrapValues = smlRoot + ".16"
	ts4300Trap    = "1.3.6.1.4.1.2.6.263.1.0.1"
	ts4300Event   = "1.3.6.1.4.1.2.6.263.1.2.21"
)

// trapValue finds a trap's value by its OID, with or without an instance after it.
func trapValue(vars map[string]string, oid string) string {
	if v, ok := vars[oid]; ok {
		return strings.TrimSpace(v)
	}
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.HasPrefix(k, oid+".") {
			return strings.TrimSpace(vars[k])
		}
	}
	return ""
}

// trapEvent says what a fault trap means. An empty message means the trap isn't one of these.
func trapEvent(oid string, vars map[string]string) (severity, message string) {
	switch oid {
	case smlRoot + ".0.0", smlRoot + ".0.1":
		names, what, number, unit := tapeDriveAlerts, "Tape drive", trapValue(vars, smlTrapValues+".2"), trapValue(vars, smlTrapValues+".3")
		if oid == smlRoot+".0.1" {
			names, what, number, unit = tapeLibraryAlerts, "Library", trapValue(vars, smlTrapValues+".4"), ""
		}
		name := names[number]
		if name == "" {
			if number == "" {
				return "", ""
			}
			name = "alert " + number
		}
		if unit != "" && unit != "0" {
			what += " " + unit
		}
		severity = "warning"
		switch trapValue(vars, smlTrapValues+".6") {
		case "5":
			severity = "serious"
		case "6", "7":
			severity = "critical"
		}
		return severity, what + " alert: " + name
	case ts4300Trap:
		text := trapValue(vars, ts4300Event+".2")
		if text == "" {
			return "", ""
		}
		// 1 is an error and 2 a warning. Changes to settings and plain information aren't faults.
		switch trapValue(vars, ts4300Event+".3") {
		case "1":
			severity = "serious"
		case "2":
			severity = "warning"
		default:
			return "", ""
		}
		message = "Library reports: " + text
		if code := trapValue(vars, ts4300Event+".1"); code != "" {
			message += " (event " + code + ")"
		}
		return severity, message
	}
	return "", ""
}

// noteTrapEvent writes a fault trap to the device's event log, once in ten minutes for the same fault.
func noteTrapEvent(ctx context.Context, tx pgx.Tx, ref deviceRef, oid string, vars map[string]string) error {
	severity, message := trapEvent(oid, vars)
	if message == "" {
		return nil
	}
	if len(message) > 300 {
		message = message[:300]
	}
	_, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message)
		SELECT $1, $2, $3, $4 WHERE NOT EXISTS (SELECT 1 FROM device_events WHERE device_id = $2 AND message = $4 AND at > now() - interval '10 minutes')`,
		ref.tenantID, ref.deviceID, severity, strings.ToValidUTF8(message, ""))
	return err
}
