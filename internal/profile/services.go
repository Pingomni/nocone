package profile

import (
	"regexp"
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

// runExtend reads what one extend command printed and turns each line into rows.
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
		switch s.Extend {
		case "nocone-versions":
			if row, ok := versionLine(s, rawText(v)); ok {
				out = append(out, row)
			}
		case "nocone-app-stats":
			if row, ok := appLine(s, rawText(v)); ok {
				out = append(out, row)
			}
		default:
			if row, ok := serviceLine(s, rawText(v)); ok {
				out = append(out, row)
				out = append(out, serviceUsage(s, row, rawText(v))...)
			}
		}
		if len(out) >= maxServiceRows {
			break
		}
	}
	return out, nil
}

const maxServiceRows = 500

// mainServices are the applications a server is usually there to run. Only these, services someone
// installed by hand, and whatever is on the server's watch list are reported, so the operating
// system's own units don't bury them.
var mainServices = []string{
	// Web and proxies
	"nginx", "apache2", "httpd", "haproxy", "caddy", "lighttpd", "traefik", "varnish", "squid", "tomcat*",
	// Databases and caches
	"mysql", "mysqld", "mariadb", "postgresql@*", "mongod", "redis-server", "redis", "redis@*", "valkey*", "memcached",
	"elasticsearch", "opensearch", "clickhouse-server", "influxdb", "cassandra", "rabbitmq-server", "kafka",
	// DNS and DHCP
	"named", "bind9", "pdns", "pdns-recursor", "dnsdist", "unbound", "dnsmasq", "kea-dhcp4-server", "kea-dhcp6-server", "isc-dhcp-server",
	// Mail
	"postfix", "postfix@*", "dovecot", "exim4", "opendkim", "spamassassin", "rspamd",
	// Applications and containers
	"php*-fpm", "docker", "containerd", "podman", "gunicorn*", "uwsgi*", "node*", "pm2-*", "supervisor",
	// Remote access, and NOCOne itself
	"ssh", "sshd", "nocone", "nocone-collector",
	// Network services
	"freeradius", "radiusd", "openvpn*", "openvpn-server@*", "strongswan*", "wg-quick@*", "keepalived", "frr", "bird", "chronyd", "ntp", "ntpsec",
	"vsftpd", "proftpd", "pure-ftpd", "samba", "smbd", "nfs-server", "zabbix-agent*", "grafana-server", "prometheus", "victoria-metrics",
}

// isMainService is true for a well-known application, by name with * matching any text.
func isMainService(name string) bool {
	for _, pattern := range mainServices {
		if matchStar(pattern, name) {
			return true
		}
	}
	return false
}

func matchStar(pattern, name string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == name
	}
	if !strings.HasPrefix(name, parts[0]) {
		return false
	}
	rest := name[len(parts[0]):]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, part)
		if i < 0 {
			return false
		}
		rest = rest[i+len(part):]
	}
	return strings.HasSuffix(rest, parts[len(parts)-1])
}

// serviceLine reads one line of nocone-service-states, for a main application or a watched service:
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
	// A unit file in /etc/systemd/system was put there by an administrator or an installer script,
	// not by the system's packages, so it's someone's own application.
	ownUnit := len(f) > 11 && strings.HasPrefix(f[11], "/etc/systemd/system/")
	if !watched && !ownUnit && !isMainService(name) {
		return Entity{}, false
	}
	// A one-off job, often run by a timer, isn't a service that stays up: caught mid-run it would
	// flicker between starting and gone.
	if kind == "oneshot" && !watched {
		return Entity{}, false
	}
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

// serviceUsage is what a service uses, from systemd's own accounting: processor time as a share of
// one core, memory, and threads. Every service has these, whatever the application.
func serviceUsage(s Spec, service Entity, line string) []Entity {
	f := strings.Split(strings.TrimSpace(line), "|")
	if len(f) < 15 || service.State != "ok" {
		return nil
	}
	var out []Entity
	add := func(field, metric, label, unit string, scale float64, counter bool) {
		n, err := strconv.ParseFloat(field, 64)
		if err != nil || field == "" {
			return
		}
		v := n * scale
		out = append(out, Entity{Kind: "app_metric", Key: service.Key + ":" + metric, Name: service.Name + " " + label, Unit: unit, Value: &v, Counter: counter,
			Attrs: map[string]string{"app": service.Name, "metric": metric, "label": label, "source": "systemd"}})
	}
	add(f[12], "cpu", "processor", "%", 1e-7, true) // nanoseconds per second, as a percentage of one core
	add(f[13], "memory", "memory", "MB", 1.0/1048576, false)
	add(f[14], "tasks", "threads", "", 1, false)
	return out
}

var metricName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,40}$`)

// appLine reads one line of nocone-app-stats: app|metric|value|kind|unit|label, kind "c" for a running
// total that becomes a rate, or "g" for a level.
func appLine(s Spec, line string) (Entity, bool) {
	f := strings.Split(strings.TrimSpace(line), "|")
	if len(f) < 6 || !metricName.MatchString(f[0]) || !metricName.MatchString(f[1]) || (f[3] != "c" && f[3] != "g") {
		return Entity{}, false
	}
	v, err := strconv.ParseFloat(f[2], 64)
	if err != nil || v < 0 {
		return Entity{}, false
	}
	label := f[5]
	if len(label) > 80 {
		label = label[:80]
	}
	if label == "" {
		label = f[1]
	}
	unit := f[4]
	if len(unit) > 8 {
		unit = ""
	}
	return Entity{Kind: s.Kind, Key: s.ID + ":" + f[0] + ":" + f[1], Name: label, Unit: unit, Value: &v, Counter: f[3] == "c",
		Attrs: map[string]string{"app": f[0], "metric": f[1], "label": label}}, true
}

// runtimes are the languages nocone-versions reports, by the name it uses.
var runtimes = map[string]string{"php": "PHP", "nodejs": "Node.js", "python": "Python", "java": "Java", "ruby": "Ruby", "go": "Go", "dotnet": ".NET", "perl": "Perl"}

var versionText = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+~_-]{0,40}$`)

// versionLine reads "app|unit|version|package|package version" or
// "runtime|language|version|path|processes" from nocone-versions.
func versionLine(s Spec, line string) (Entity, bool) {
	f := strings.Split(strings.TrimSpace(line), "|")
	if len(f) < 5 || !versionText.MatchString(f[2]) {
		return Entity{}, false
	}
	switch f[0] {
	case "app":
		if !unitName.MatchString(f[1]) {
			return Entity{}, false
		}
		return Entity{Kind: "app_version", Key: s.ID + ":app:" + f[1], Name: f[1],
			Attrs: map[string]string{"unit": f[1], "version": f[2], "package": f[3], "package_version": f[4]}}, true
	case "runtime":
		title, known := runtimes[f[1]]
		if !known {
			return Entity{}, false
		}
		processes, err := strconv.ParseFloat(f[4], 64)
		if err != nil || processes < 0 {
			processes = 0
		}
		return Entity{Kind: "runtime", Key: s.ID + ":runtime:" + f[1] + ":" + f[2], Name: title + " " + f[2], Value: &processes, Unit: "processes",
			Attrs: map[string]string{"runtime": f[1], "version": f[2], "path": f[3]}}, true
	}
	return Entity{}, false
}

// unitName is a systemd unit's name without .service, such as postgresql@16-main.
var unitName = regexp.MustCompile(`^[A-Za-z0-9:_.@\\-]{1,128}$`)
