package profile

import (
	"strconv"
	"strings"
)

// nsExtendOutLine is each line a Net-SNMP "extend" command printed, indexed by the command's name
// and the line's number (NET-SNMP-EXTEND-MIB).
const nsExtendOutLine = "1.3.6.1.4.1.8072.1.3.2.4.1.2"

// extendIndex is the part of an nsExtendOutLine index naming the command: its length, then its bytes.
func extendIndex(name string) string {
	parts := []string{strconv.Itoa(len(name))}
	for _, b := range []byte(name) {
		parts = append(parts, strconv.Itoa(int(b)))
	}
	return strings.Join(parts, ".")
}

// runExtend reads what one extend command printed and turns each line into a row.
func runExtend(w Walker, s Spec) ([]Entity, error) {
	vars, err := w.Walk(nsExtendOutLine)
	if err != nil {
		return nil, err
	}
	prefix := nsExtendOutLine + "." + extendIndex(s.Extend) + "."
	var out []Entity
	for _, v := range vars {
		oid := strings.TrimPrefix(v.OID, ".")
		if !strings.HasPrefix(oid, prefix) {
			continue
		}
		if row, ok := serviceLine(s, rawText(v)); ok {
			out = append(out, row)
		}
		if len(out) >= maxServiceRows {
			break
		}
	}
	return out, nil
}

const maxServiceRows = 500

// serviceLine reads one line of nocone-service-states:
//
//	unit|load|active|sub|unit file|type|result|since|restarts|pid|watched
//
// Only long-running services are kept: one-off tasks that ran at boot and finished aren't services
// anyone watches. A stopped one that's enabled at boot comes back marked "stopped", and is kept only
// if it had been seen running, or is on the watch list, so stopping one is noticed without every idle
// unit appearing.
func serviceLine(s Spec, line string) (Entity, bool) {
	f := strings.Split(strings.TrimSpace(line), "|")
	if len(f) < 11 || !strings.HasSuffix(f[0], ".service") {
		return Entity{}, false
	}
	unit, load, active, sub, unitFile, kind, since, restarts, pid, watched := f[0], f[1], f[2], f[3], f[4], f[5], f[7], f[8], f[9], f[10] == "1"
	name := strings.TrimSuffix(unit, ".service")
	e := Entity{Kind: s.Kind, Key: s.ID + ":" + name, Name: name, Attrs: map[string]string{"sub": sub, "unit_file": unitFile}}
	if n, err := strconv.ParseInt(since, 10, 64); err == nil && n > 0 {
		e.Attrs["since"] = since
	}
	if n, err := strconv.Atoi(restarts); err == nil {
		e.Attrs["restarts"] = strconv.Itoa(n)
	}
	if n, err := strconv.Atoi(pid); err == nil && n > 0 {
		e.Attrs["pid"] = pid
	}
	if watched {
		e.Attrs["watched"] = "1"
	}
	switch {
	case load == "not-found":
		if !watched {
			return Entity{}, false
		}
		e.State, e.StateText = "critical", "Not installed"
	case active == "failed":
		e.State, e.StateText = "critical", "Failed"
	case active == "active" && sub == "running":
		e.State, e.StateText = "ok", "Running"
	case active == "active":
		// A one-off that finished and stays "active (exited)" is only worth showing if asked for.
		if !watched {
			return Entity{}, false
		}
		e.State, e.StateText = "ok", "Active"
	case active == "activating":
		e.State, e.StateText = "warning", "Starting"
	case active == "reloading":
		e.State, e.StateText = "ok", "Reloading"
	case active == "deactivating":
		e.State, e.StateText = "warning", "Stopping"
	case active == "inactive":
		// Only a service meant to run counts as stopped: one enabled at boot, or watched. Others
		// start on demand and stop when idle, as packagekit and fwupd do, and that's normal.
		if !watched && (kind == "oneshot" || unitFile != "enabled") {
			return Entity{}, false
		}
		e.State, e.StateText = "critical", "Stopped"
		e.Attrs["stopped"] = "1"
	default:
		return Entity{}, false
	}
	return e, true
}
