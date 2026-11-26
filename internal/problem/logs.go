package problem

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Problems that only syslog shows: routing neighbours going up and down, logins failing over and
// over, and hardware the device says has failed. Messages are sorted here, in Go, so the patterns
// can be tested; the database only narrows them down first with logPrefilter.
const (
	flapLogWindow  = time.Hour
	loginWindow    = 15 * time.Minute
	hardwareWindow = 30 * time.Minute
	maxLogRows     = 5000
)

// logPrefilter is a PostgreSQL pattern (~*) that every message any of these checks wants matches.
const logPrefilter = `dhcp|bgp|ospf|isis|is-is|ldp|adjchg|adjchange|fail|invalid user|denied|power|psu|fan|temperature|overheat`

var (
	routingProtocol = regexp.MustCompile(`(?i)\b(bgp|ospf|ospfv3|isis|is-is|ldp)\b|%bgp|%ospf|bgp_|rpd_bgp|rpd_ospf|ospf_nbr|isis_adj`)
	routingChange   = regexp.MustCompile(`(?i)adjchange|adjchg|state.?change|\b(down|up|established|idle|full|closed|terminated|reset|init)\b`)
	loginFailure    = regexp.MustCompile(`(?i)authentication fail|login fail|failed (password|login|log-in)|invalid user|login_failed|sshd_login_failed|bad password|user .* failed to log ?in|login incorrect|access denied for user|sec_login-4-login_failed`)
	hardwareFault   = regexp.MustCompile(`(?i)\b(power supply|psu|pem|power module)\b[^.]{0,60}(fail|fault|removed|not present|down|lost|off)|\b(fan|fan tray)\b[^.]{0,40}(fail|fault|stopped|removed|not present)|(fail|fault)[^.]{0,30}\b(power supply|psu|fan)\b|pwr_fail|fan_fail|envmon.*(fail|critical|shutdown)|temperature[^.]{0,40}(critical|exceed|too high|shutdown)|overheat`)
	ipv4Text        = regexp.MustCompile(`\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`)
	fromAddress     = regexp.MustCompile(`(?i)\bfrom[: ]+(?:host )?\[?(\d{1,3}(?:\.\d{1,3}){3}|[0-9a-f:]*:[0-9a-f:]+)\]?`)
	// Junos with structured-data writes a failed login as an event with fields and no sentence,
	// beside sshd's own line for the same attempt.
	structuredLogin  = regexp.MustCompile(`(?i)^\S*login_failed \[`)
	structuredUser   = regexp.MustCompile(`(?i)\busername="([^"]{1,40})"`)
	structuredSource = regexp.MustCompile(`(?i)\bsource-address="([^"]{1,45})"`)
	userName         = regexp.MustCompile(`(?i)(?:invalid user|for user|user[: ]+|for(?: invalid user)?)\s*['"]?([a-z0-9._@-]{1,40})`)
)

// logLine is one recent syslog message.
type logLine struct {
	DeviceID, Message string
	At                time.Time
}

func countBy(items []string) []string {
	n := map[string]int{}
	for _, i := range items {
		if i != "" {
			n[i]++
		}
	}
	keys := make([]string, 0, len(n))
	for k := range n {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool { return n[keys[a]] > n[keys[b]] || (n[keys[a]] == n[keys[b]] && keys[a] < keys[b]) })
	out := make([]string, 0, len(keys))
	for _, k := range keys[:min(len(keys), 5)] {
		out = append(out, fmt.Sprintf("%s (%d)", k, n[k]))
	}
	return out
}

var (
	// Junos writes a chassis alarm as an event with numbered arguments: what happened is in
	// trap="...", and the part it happened to is the value after jnxContentsDescr.
	junosTrap     = regexp.MustCompile(`\btrap="([^"]+)"`)
	junosTrapPart = regexp.MustCompile(`"jnxContentsDescr" value\d+="([^"]+)"`)
)

// plain turns a chassis alarm written as an event into what it says: "Power Supply failed: PEM 0".
// Anything else comes back as it is.
func plain(text string) string {
	what := junosTrap.FindStringSubmatch(text)
	if what == nil {
		return text
	}
	if part := junosTrapPart.FindStringSubmatch(text); part != nil {
		return what[1] + ": " + part[1]
	}
	return what[1]
}

// shorten keeps evidence lines readable.
func shorten(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 160 {
		return text[:157] + "..."
	}
	return text
}

// logFindings looks through one device's recent syslog.
func logFindings(d deviceData, lines []logLine, now time.Time, lim Limits) []Finding {
	var out []Finding
	changes := map[string][]string{} // neighbour -> messages
	var failures, sources, users, faults []string
	var events, eventSources, eventUsers []string
	for _, l := range lines {
		age := now.Sub(l.At)
		// A message dated ahead of now came from a device whose clock ran fast, before such
		// times were corrected on arrival. It would count as recent until its time came round.
		if age < -2*time.Minute {
			continue
		}
		switch {
		case routingProtocol.MatchString(l.Message) && routingChange.MatchString(l.Message) && age <= flapLogWindow:
			neighbour := "unnamed neighbour"
			if m := ipv4Text.FindStringSubmatch(l.Message); m != nil {
				neighbour = m[1]
			}
			changes[neighbour] = append(changes[neighbour], l.Message)
		case loginFailure.MatchString(l.Message) && age > loginWindow:
			// An old failed login is nothing now, and never a hardware fault: people try names
			// such as "fanshu" and "power", which read like one.
		case loginFailure.MatchString(l.Message) && age <= loginWindow && structuredLogin.MatchString(l.Message):
			events = append(events, l.Message)
			if m := structuredSource.FindStringSubmatch(l.Message); m != nil {
				eventSources = append(eventSources, m[1])
			}
			if m := structuredUser.FindStringSubmatch(l.Message); m != nil {
				eventUsers = append(eventUsers, m[1])
			}
		case loginFailure.MatchString(l.Message) && age <= loginWindow:
			failures = append(failures, l.Message)
			if m := fromAddress.FindStringSubmatch(l.Message); m != nil {
				sources = append(sources, m[1])
			}
			// sshd leaves the name out when it was empty, and the next word isn't one.
			if m := userName.FindStringSubmatch(l.Message); m != nil && !strings.EqualFold(m[1], "from") {
				users = append(users, m[1])
			}
		case hardwareFault.MatchString(l.Message) && age <= hardwareWindow:
			// The same alarm is sent again every hour while it lasts, and is one line here.
			if line := shorten(plain(l.Message)); !slices.Contains(faults, line) {
				faults = append(faults, line)
			}
		}
	}

	var flapping []string
	names := make([]string, 0, len(changes))
	for n := range changes {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if float64(len(changes[n])) >= lim.v("routing_flap_changes") {
			flapping = append(flapping, fmt.Sprintf("%s: %d changes in the last hour, latest: %s", n, len(changes[n]), shorten(changes[n][len(changes[n])-1])))
		}
	}
	if len(flapping) > 0 {
		out = append(out, Finding{Key: "routing_flap:" + d.ID, Kind: "routing_flap", DeviceID: d.ID, Severity: "serious", Hold: 5 * time.Minute,
			Title:    fmt.Sprintf("Routing neighbours on %s keep going up and down", d.Name),
			Cause:    "BGP, OSPF or IS-IS sessions are dropping and coming back, so routes through them keep being withdrawn and re-learned. A link losing packets, a busy CPU, a timer or MTU mismatch, or a peer hitting its prefix limit can do this.",
			Advice:   "Look at the link to each neighbour for errors and loss, and at the neighbour's own logs for why it closed the session.",
			Evidence: flapping})
	}

	// A device that sends both forms says each attempt twice, so the events count only when
	// they are all there is.
	if len(failures) == 0 {
		failures, sources, users = events, eventSources, eventUsers
	}
	if float64(len(failures)) >= lim.v("login_failures") {
		severity := "warning"
		if float64(len(failures)) >= lim.v("login_failures_serious") {
			severity = "serious"
		}
		evidence := []string{fmt.Sprintf("%d failed logins in %d minutes", len(failures), int(loginWindow.Minutes()))}
		if s := countBy(sources); len(s) > 0 {
			evidence = append(evidence, "From "+strings.Join(s, ", "))
		}
		if u := countBy(users); len(u) > 0 {
			evidence = append(evidence, "As "+strings.Join(u, ", "))
		}
		evidence = append(evidence, "Latest: "+shorten(failures[len(failures)-1]))
		out = append(out, Finding{Key: "login_failures:" + d.ID, Kind: "login_failures", DeviceID: d.ID, Severity: severity,
			Title:    fmt.Sprintf("Many failed logins on %s", d.Name),
			Cause:    "Someone or something keeps trying to log in and failing. It may be password guessing from the internet, or a script or monitoring tool with an old password.",
			Advice:   "Check the sources listed. Allow management logins only from trusted networks, and block or rate-limit the rest.",
			Evidence: evidence})
	}

	if len(faults) > 0 {
		out = append(out, Finding{Key: "hardware_log:" + d.ID, Kind: "hardware_log", DeviceID: d.ID, Severity: "serious",
			Title:    fmt.Sprintf("%s logged a hardware fault", d.Name),
			Cause:    "The device wrote a message about a failed power supply, fan or overheating. With redundant parts it keeps running, but without that redundancy until it's fixed.",
			Advice:   "Check the part named, its cabling and the room's power and cooling, and replace it if it has failed.",
			Evidence: faults})
	}
	return out
}
