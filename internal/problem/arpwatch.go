package problem

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Address theft and rogue DHCP servers, from what NOCOne already reads: ARP tables, the addresses
// devices have on their own interfaces, MAC address changes, and switches' own syslog.
const (
	arpFlapWindow  = time.Hour
	arpFlapChanges = 3
	rogueWindow    = time.Hour
)

// virtualRouterMAC matches the shared MAC addresses of VRRP, HSRP, GLBP and CARP, which answer for
// an address on purpose.
const virtualRouterMAC = `^(00:00:5e:00:0[12]|00:00:0c:07:ac|00:00:0c:9f:f|00:07:b4:0|03:00:5e)`

// stolenAddress is a monitored device's own address seen in an ARP table on a MAC address that
// device doesn't have.
type stolenAddress struct {
	Address, OwnerID, Owner, Interface, MAC, SeenBy string
}

// arpFlap is an address whose MAC address keeps changing.
type arpFlap struct {
	DeviceID, Address string
	Changes           int
	MACs              []string
}

var (
	rogueDHCP  = regexp.MustCompile(`(?i)rogue dhcp|unknown dhcp server|dhcp.?alert|unauthori[sz]ed dhcp|illegal dhcp|dhcp[ _-]?snooping[^.]{0,60}(untrusted|drop|deny|denied|discard|violat|block)`)
	macText    = regexp.MustCompile(`(?i)\b([0-9a-f]{2}(?::[0-9a-f]{2}){5}|[0-9a-f]{4}\.[0-9a-f]{4}\.[0-9a-f]{4})\b`)
	macChanged = regexp.MustCompile(`^MAC changed: (\S+): (\S+) to (\S+)$`)
)

func loadARPWatch(ctx context.Context, tx pgx.Tx, scope, deviceID string, now time.Time) ([]stolenAddress, []arpFlap, error) {
	// An interface address is named by its plain IPv4 address, or by its index in IP-MIB (1.4.a.b.c.d).
	rows, err := tx.Query(ctx, `
		WITH own AS (
			SELECT DISTINCT i.device_id, regexp_replace(i.name, '^1\.4\.', '') AS address, COALESCE(i.attrs->>'port', '') AS port
			FROM entities i WHERE i.kind = 'ip_address' AND regexp_replace(i.name, '^1\.4\.', '') ~ '^\d+\.\d+\.\d+\.\d+$'
		)
		SELECT DISTINCT ON (own.address, lower(a.attrs->>'mac'))
		       own.address, od.id::text, COALESCE(NULLIF(od.display_name, ''), NULLIF(od.sys_name, ''), od.host), own.port,
		       lower(a.attrs->>'mac'), COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host)
		FROM entities a
		JOIN devices d ON d.id = a.device_id
		JOIN own ON own.address = a.attrs->>'address' AND own.device_id <> a.device_id
		JOIN devices od ON od.id = own.device_id
		WHERE a.kind = 'arp' AND NOT a.ignored AND COALESCE(a.attrs->>'type', '') = 'dynamic' AND COALESCE(a.attrs->>'mac', '') <> ''
		  AND lower(a.attrs->>'mac') !~ $3
		  AND EXISTS (SELECT 1 FROM ports p WHERE p.device_id = own.device_id AND p.mac <> '')
		  AND NOT EXISTS (SELECT 1 FROM ports p WHERE p.device_id = own.device_id AND lower(p.mac) = lower(a.attrs->>'mac'))
		  AND `+scope+`
		ORDER BY own.address, lower(a.attrs->>'mac') LIMIT 50`, deviceID, now, virtualRouterMAC)
	if err != nil {
		return nil, nil, fmt.Errorf("read ARP tables: %w", err)
	}
	stolen, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (stolenAddress, error) {
		var s stolenAddress
		return s, r.Scan(&s.Address, &s.OwnerID, &s.Owner, &s.Interface, &s.MAC, &s.SeenBy)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("read ARP tables: %w", err)
	}
	rows, err = tx.Query(ctx, `
		SELECT e.device_id::text, e.message FROM device_events e JOIN devices d ON d.id = e.device_id
		WHERE e.at > $3 AND e.message LIKE 'MAC changed: %' AND `+scope+` ORDER BY e.at`, deviceID, now, now.Add(-arpFlapWindow))
	if err != nil {
		return nil, nil, fmt.Errorf("read MAC changes: %w", err)
	}
	type key struct{ device, address string }
	counts := map[key]*arpFlap{}
	var order []key
	for rows.Next() {
		var device, message string
		if err := rows.Scan(&device, &message); err != nil {
			rows.Close()
			return nil, nil, err
		}
		m := macChanged.FindStringSubmatch(message)
		if m == nil {
			continue
		}
		k := key{device, m[1]}
		if counts[k] == nil {
			counts[k] = &arpFlap{DeviceID: device, Address: m[1]}
			order = append(order, k)
		}
		f := counts[k]
		f.Changes++
		for _, mac := range m[2:] {
			if !contains(f.MACs, mac) {
				f.MACs = append(f.MACs, mac)
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var flaps []arpFlap
	for _, k := range order {
		if counts[k].Changes >= arpFlapChanges {
			flaps = append(flaps, *counts[k])
		}
	}
	return stolen, flaps, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// arpFindings turns stolen addresses and flapping ARP entries into problems. A stolen address belongs
// to the device that owns it; flapping belongs to the device whose ARP table shows it.
func arpFindings(s Snapshot, names map[string]string) []Finding {
	var out []Finding
	byOwner := map[string][]stolenAddress{}
	var owners []string
	for _, st := range s.Stolen {
		if byOwner[st.OwnerID] == nil {
			owners = append(owners, st.OwnerID)
		}
		byOwner[st.OwnerID] = append(byOwner[st.OwnerID], st)
	}
	sort.Strings(owners)
	stolenAt := map[string]bool{}
	for _, owner := range owners {
		var evidence []string
		for _, st := range byOwner[owner] {
			stolenAt[st.Address] = true
			where := ""
			if st.Interface != "" {
				where = " (" + st.Interface + ")"
			}
			evidence = append(evidence, fmt.Sprintf("%s%s is answered by %s, seen by %s", st.Address, where, st.MAC, st.SeenBy))
		}
		out = append(out, Finding{Key: "address_stolen:" + owner, Kind: "address_stolen", DeviceID: owner, Severity: "serious", Hold: 10 * time.Minute,
			Title:    fmt.Sprintf("Another host is answering for %s's address", byOwner[owner][0].Owner),
			Cause:    "A router's ARP table shows this device's own IP address on a MAC address the device doesn't have. That's a duplicate address, a misconfigured host, or someone intercepting its traffic (ARP spoofing). Traffic for it may be going to the wrong place.",
			Advice:   "Find the host with that MAC address (Find a host), and remove the address from it. Where users can plug in, turn on dynamic ARP inspection or DHCP snooping.",
			Evidence: evidence})
	}
	for _, f := range s.ARPFlaps {
		if stolenAt[f.Address] {
			continue // already explained by the address being stolen
		}
		out = append(out, Finding{Key: "arp_flap:" + f.DeviceID + ":" + f.Address, Kind: "arp_flap", DeviceID: f.DeviceID, Severity: "warning",
			Title:    fmt.Sprintf("%s keeps moving between MAC addresses on %s", f.Address, names[f.DeviceID]),
			Cause:    "Two hosts are using the same IP address, taking turns to answer for it. It can also be a failover pair without a shared MAC address, or ARP spoofing.",
			Advice:   "Look up each MAC address under Find a host. If one shouldn't have this address, remove it there.",
			Evidence: []string{fmt.Sprintf("%d changes in the last hour between %s", f.Changes, strings.Join(f.MACs, " and "))}})
	}
	return out
}

// rogueDHCPFinding reads switches' and routers' own reports of a DHCP server that shouldn't be there.
func rogueDHCPFinding(d deviceData, lines []logLine, now time.Time) []Finding {
	var seen, macs []string
	for _, l := range lines {
		if now.Sub(l.At) > rogueWindow || !rogueDHCP.MatchString(l.Message) {
			continue
		}
		seen = append(seen, shorten(l.Message))
		if m := macText.FindStringSubmatch(l.Message); m != nil && !contains(macs, strings.ToLower(m[1])) {
			macs = append(macs, strings.ToLower(m[1]))
		}
	}
	if len(seen) == 0 {
		return nil
	}
	evidence := []string{fmt.Sprintf("%d messages in the last hour", len(seen))}
	if len(macs) > 0 {
		evidence = append(evidence, "From "+strings.Join(macs, ", "))
	}
	evidence = append(evidence, "Latest: "+seen[len(seen)-1])
	return []Finding{{Key: "rogue_dhcp:" + d.ID, Kind: "rogue_dhcp", DeviceID: d.ID, Severity: "serious",
		Title:    fmt.Sprintf("An unknown DHCP server is answering near %s", d.Name),
		Cause:    "A device reports DHCP offers from a server that isn't trusted, such as a home router plugged in the wrong way round. Clients that take its offer get a wrong address and gateway and lose service.",
		Advice:   "Find the MAC address under Find a host and unplug or reconfigure it. Turn on DHCP snooping, trusting only the ports toward the real DHCP servers.",
		Evidence: evidence}}
}
