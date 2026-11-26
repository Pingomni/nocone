package flow

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

func ddosSetup(t *testing.T) (fixture, *DDoS) {
	t.Helper()
	f := setup(t)
	ctx := context.Background()
	if err := db.AsSystem(ctx, f.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM ddos_settings; DELETE FROM ddos_baselines; DELETE FROM ddos_events`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return f, NewDDoS(f.pool)
}

// flood is a minute of traffic to dst, spread over sources, sized as pps packets a second.
func flood(dst string, sources int, pps uint64, protocol uint8, srcPort, dstPort uint16, flags uint8) []Record {
	per := pps * 60 / uint64(sources)
	out := make([]Record, 0, sources)
	for i := range sources {
		out = append(out, Record{
			Src: netip.AddrFrom4([4]byte{198, 51, byte(i / 250), byte(1 + i%250)}), Dst: netip.MustParseAddr(dst),
			Protocol: protocol, SrcPort: srcPort, DstPort: dstPort, TCPFlags: flags, Packets: per, Bytes: per * 500,
		})
	}
	return out
}

func events(t *testing.T, f fixture, tenantID string) []Event {
	t.Helper()
	var out []Event
	if err := db.InTenant(context.Background(), f.pool, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = Events(context.Background(), tx, time.Now().Add(-24*time.Hour), 100)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// after is a time past the warm-up, when the detector judges as well as learns.
var after = time.Now().Add(warmup + time.Minute)

func TestAmplificationAttackIsFoundNamedAndEnds(t *testing.T) {
	f, d := ddosSetup(t)
	ctx := context.Background()
	d.Observe(f.tenantA, f.deviceA, flood("203.0.113.10", 400, 200000, 17, 123, 44321, 0))
	if err := d.Evaluate(ctx, after); err != nil {
		t.Fatal(err)
	}
	list := events(t, f, f.tenantA)
	if len(list) != 1 {
		t.Fatalf("events %+v", list)
	}
	e := list[0]
	if e.Target != "203.0.113.10" || e.Vector != "NTP amplification" || e.EndedAt != nil || e.Sources < 350 || e.DeviceID != f.deviceA || e.PeakPPS < 190000 {
		t.Fatalf("event %+v", e)
	}
	if !strings.Contains(e.Summary, "Possible DDoS on 203.0.113.10: NTP amplification") || !strings.Contains(e.Summary, " sources") {
		t.Fatalf("summary %q", e.Summary)
	}
	if !strings.Contains(string(e.TopPorts), `"123"`) {
		t.Fatalf("an amplification lists the ports it comes from: %s", e.TopPorts)
	}
	// The pattern is what a filter against it would match: every part is shared by most packets.
	if e.Fingerprint != "UDP, from port 123 (NTP), to port 44321, packets of about 504 bytes" || !strings.Contains(e.Summary, "Pattern: UDP, from port 123 (NTP)") {
		t.Fatalf("fingerprint %q, summary %q", e.Fingerprint, e.Summary)
	}
	// The other tenant sees nothing of it.
	if other := events(t, f, f.tenantB); len(other) != 0 {
		t.Fatalf("other tenant saw %+v", other)
	}
	// The /24 isn't reported as well: the host explains its traffic.
	for range quietToEnd {
		if err := d.Evaluate(ctx, after.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	list = events(t, f, f.tenantA)
	if len(list) != 1 || list[0].EndedAt == nil {
		t.Fatalf("after three quiet minutes: %+v", list)
	}
}

func TestBusyServerIsNotAnAttack(t *testing.T) {
	f, d := ddosSetup(t)
	ctx := context.Background()
	start := time.Now()
	// A server that always has 80k pps of TCP replies is learned while warming up...
	for i := range 20 {
		d.Observe(f.tenantA, f.deviceA, flood("203.0.113.20", 50, 80000, 6, 443, 50000, 0x18))
		if err := d.Evaluate(ctx, start.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if list := events(t, f, f.tenantA); len(list) != 0 {
		t.Fatalf("usual traffic reported: %+v", list)
	}
	// ...and stays quiet after it, at its usual level.
	d.Observe(f.tenantA, f.deviceA, flood("203.0.113.20", 50, 90000, 6, 443, 50000, 0x18))
	if err := d.Evaluate(ctx, start.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if list := events(t, f, f.tenantA); len(list) != 0 {
		t.Fatalf("usual traffic reported: %+v", list)
	}
	// A SYN flood five times its usual is an attack.
	d.Observe(f.tenantA, f.deviceA, flood("203.0.113.20", 2000, 450000, 6, 40000, 443, 0x02))
	if err := d.Evaluate(ctx, start.Add(31*time.Minute)); err != nil {
		t.Fatal(err)
	}
	list := events(t, f, f.tenantA)
	if len(list) != 1 || list[0].Vector != "SYN flood" || list[0].UsualPPS < 70000 {
		t.Fatalf("events %+v", list)
	}
	// What the packets share: SYN alone, one source port (the test's flood uses one), port 443.
	if list[0].Fingerprint != "TCP, SYN only, from port 40000, to port 443, packets of about 504 bytes" {
		t.Fatalf("fingerprint %q", list[0].Fingerprint)
	}
	// What was learned survives a restart.
	if err := d.saveBaselines(ctx, start.Add(31*time.Minute)); err != nil {
		t.Fatal(err)
	}
	again := NewDDoS(f.pool)
	if err := again.load(ctx); err != nil {
		t.Fatal(err)
	}
	if u := again.tenants[f.tenantA].usual[target{netip.MustParseAddr("203.0.113.20"), 32}]; u == nil || u.pps < 70000 || !again.tenants[f.tenantA].learned {
		t.Fatalf("baseline not reloaded: %+v", u)
	}
}

func TestSpreadAttackIsFoundOnItsNetwork(t *testing.T) {
	f, d := ddosSetup(t)
	ctx := context.Background()
	// 200 addresses in one /24, each with 1,000 pps of UDP: no host is an attack, the network is.
	var records []Record
	for i := range 200 {
		records = append(records, flood(fmt.Sprintf("203.0.113.%d", i+1), 10, 1000, 17, 5000, 80, 0)...)
	}
	d.Observe(f.tenantA, f.deviceA, records)
	if err := d.Evaluate(ctx, after); err != nil {
		t.Fatal(err)
	}
	list := events(t, f, f.tenantA)
	if len(list) != 1 || list[0].Target != "203.0.113.0/24" || list[0].Vector != "UDP flood" {
		t.Fatalf("events %+v", list)
	}
}

func TestOnlyTheTenantsNetworksAreWatched(t *testing.T) {
	f, d := ddosSetup(t)
	ctx := context.Background()
	if err := db.InTenant(ctx, f.pool, f.tenantA, func(tx pgx.Tx) error {
		s := DefaultSettings()
		s.Networks = "# our space\n198.18.0.0/15\n"
		return SaveSettings(ctx, tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.refreshSettings(ctx); err != nil {
		t.Fatal(err)
	}
	d.Observe(f.tenantA, f.deviceA, flood("203.0.113.30", 100, 300000, 17, 53, 3333, 0))
	d.Observe(f.tenantA, f.deviceA, flood("198.18.5.5", 100, 300000, 17, 53, 3333, 0))
	if err := d.Evaluate(ctx, after); err != nil {
		t.Fatal(err)
	}
	list := events(t, f, f.tenantA)
	if len(list) != 1 || list[0].Target != "198.18.5.5" || list[0].Vector != "DNS amplification" {
		t.Fatalf("events %+v", list)
	}
}

// port puts one port on the fixture's device as the poller would leave it: what it carries now, and
// the level of the minutes before. skips is how many polls the level has been held still for a jump.
func port(t *testing.T, f fixture, index int, name string, pps, bps, recentPPS, recentBPS float64, skips int) string {
	t.Helper()
	var id string
	ctx := context.Background()
	if err := db.InTenant(ctx, f.pool, f.tenantA, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE devices SET status = 'up' WHERE id = $1`, f.deviceA); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO ports (tenant_id, device_id, if_index, name, alias, in_pps, in_bps, pps_recent, bps_recent, recent_samples, recent_skips, updated_at)
			VALUES (current_setting('app.tenant_id')::uuid, $1, $2, $3, 'Uplink', $4, $5, $6, $7, 500, $8, now())
			ON CONFLICT (device_id, if_index) DO UPDATE SET in_pps = $4, in_bps = $5, pps_recent = $6, bps_recent = $7, recent_skips = $8, updated_at = now()
			RETURNING id::text`, f.deviceA, index, name, pps, bps, recentPPS, recentBPS, skips).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPortSurgeIsFoundOverSNMP(t *testing.T) {
	f, d := ddosSetup(t)
	ctx := context.Background()
	evaluate := func(at time.Time) []Event {
		t.Helper()
		if err := d.Evaluate(ctx, at); err != nil {
			t.Fatal(err)
		}
		return events(t, f, f.tenantA)
	}
	now := time.Now()

	// A busy evening: four times the night's traffic, but reached slowly, so the level of the last
	// minutes is close behind. Nothing is held still, and nothing is reported.
	port(t, f, 1, "xe-0/0/0", 60000, 480e6, 57000, 455e6, 0)
	if list := evaluate(now); len(list) != 0 {
		t.Fatalf("ordinary busy traffic reported: %+v", list)
	}
	// A sudden jump of five times, with the same mix of packets: a link took over another's
	// traffic. Sudden, but not a flood.
	port(t, f, 1, "xe-0/0/0", 300000, 2400e6, 60000, 480e6, 1)
	if list := evaluate(now); len(list) != 0 {
		t.Fatalf("moved traffic reported: %+v", list)
	}
	// The same jump made of small packets is a flood. Its sub-interface carries the same traffic,
	// and isn't reported beside it.
	port(t, f, 1, "xe-0/0/0", 300000, 600e6, 60000, 480e6, 1)
	port(t, f, 2, "xe-0/0/0.0", 300000, 600e6, 60000, 480e6, 1)
	list := evaluate(now)
	if len(list) != 1 || list[0].Source != "snmp" || !strings.Contains(list[0].Summary, "port xe-0/0/0: incoming traffic jumped to 300 kpps") || !strings.Contains(list[0].Summary, "from 60 kpps") {
		t.Fatalf("events %+v", list)
	}
	// Still high a few polls later, though less than at first: the same event, kept open.
	port(t, f, 1, "xe-0/0/0", 200000, 500e6, 60000, 480e6, 5)
	port(t, f, 2, "xe-0/0/0.0", 200000, 500e6, 60000, 480e6, 5)
	if list := evaluate(now.Add(time.Minute)); len(list) != 1 || list[0].EndedAt != nil {
		t.Fatalf("events %+v", list)
	}
	// A jump so large needs no change in packet size to count.
	port(t, f, 3, "xe-0/0/1", 900000, 7200e6, 60000, 480e6, 1)
	if list := evaluate(now.Add(time.Minute)); len(list) != 2 {
		t.Fatalf("events %+v", list)
	}
	// Back to the earlier level: both end.
	port(t, f, 1, "xe-0/0/0", 61000, 490e6, 60000, 480e6, 0)
	port(t, f, 2, "xe-0/0/0.0", 61000, 490e6, 60000, 480e6, 0)
	port(t, f, 3, "xe-0/0/1", 61000, 490e6, 60000, 480e6, 0)
	list = evaluate(now.Add(6 * time.Minute))
	if len(list) != 2 || list[0].EndedAt == nil || list[1].EndedAt == nil {
		t.Fatalf("after the surge: %+v", list)
	}

	// With the port check turned off, a flood on a port is left to the flows.
	if err := db.InTenant(ctx, f.pool, f.tenantA, func(tx pgx.Tx) error {
		s := DefaultSettings()
		s.WatchPorts = false
		return SaveSettings(ctx, tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	port(t, f, 1, "xe-0/0/0", 900000, 700e6, 60000, 480e6, 1)
	if list := evaluate(now.Add(7 * time.Minute)); len(list) != 2 {
		t.Fatalf("the port check ran while off: %+v", list)
	}
}

// fakeHistory says how busy every port was around this time on each earlier day.
type fakeHistory struct {
	bps, pps map[int]float64 // by how many days ago
	calls    int
	err      error
}

var historyQuery = regexp.MustCompile(`port=~"([^"]+)".* offset (\d+)m\)$`)

func (h *fakeHistory) QueryVector(_ context.Context, query, label string) (map[string]float64, error) {
	h.calls++
	if h.err != nil {
		return nil, h.err
	}
	m := historyQuery.FindStringSubmatch(query)
	if m == nil || label != "port" {
		return nil, fmt.Errorf("unexpected query %q by %q", query, label)
	}
	minutes, _ := strconv.Atoi(m[2])
	day := (minutes + 60) / (24 * 60)
	level := h.bps[day]
	if strings.Contains(query, "packets") {
		level = h.pps[day]
	}
	out := map[string]float64{}
	for _, id := range strings.Split(m[1], "|") {
		out[id] = level
	}
	return out, nil
}

// A port that fills up at the same time every day isn't under attack every morning.
func TestPortSurgeThatIsUsualForTheHourIsNotReported(t *testing.T) {
	f, d := ddosSetup(t)
	ctx := context.Background()
	now := time.Now()
	evaluate := func(at time.Time) []Event {
		t.Helper()
		if err := d.Evaluate(ctx, at); err != nil {
			t.Fatal(err)
		}
		return events(t, f, f.tenantA)
	}
	// Five working days at about 700 Mbps around this time, and a quiet weekend.
	busy := &fakeHistory{bps: map[int]float64{1: 700e6, 2: 40e6, 3: 45e6, 4: 720e6, 5: 690e6, 6: 750e6, 7: 710e6},
		pps: map[int]float64{1: 95000, 2: 6000, 3: 6500, 4: 97000, 5: 93000, 6: 99000, 7: 96000}}
	d.UseHistory(busy)

	// The working day starts: from 50 to 600 Mbps within minutes, with larger packets.
	port(t, f, 1, "Te0/0/24", 90000, 600e6, 9000, 50e6, 1)
	if list := evaluate(now); len(list) != 0 {
		t.Fatalf("the morning's rise was reported: %+v", list)
	}
	asked := busy.calls
	if asked != 2*usualDays {
		t.Fatalf("%d history queries, want two for each of %d days", asked, usualDays)
	}
	// It isn't looked up again on the next scans, and still isn't reported.
	if list := evaluate(now.Add(time.Minute)); len(list) != 0 || busy.calls != asked {
		t.Fatalf("second scan: %d events, %d queries", len(list), busy.calls-asked)
	}

	// An attack at the same hour that is far above the usual level is reported.
	port(t, f, 2, "Te0/0/27", 400000, 2400e6, 9000, 50e6, 1)
	list := evaluate(now.Add(2 * time.Minute))
	if len(list) != 1 || !strings.Contains(list[0].Summary, "Te0/0/27") {
		t.Fatalf("an attack above the usual level: %+v", list)
	}
	// So is a flood of small packets that the port's bits alone would hide.
	port(t, f, 3, "xe-5/0/0", 400000, 650e6, 9000, 50e6, 1)
	if list = evaluate(now.Add(3 * time.Minute)); len(list) != 2 {
		t.Fatalf("a flood of small packets: %+v", list)
	}

	// Seen on two earlier days only, a surge is still news.
	d.UseHistory(&fakeHistory{bps: map[int]float64{1: 700e6, 2: 710e6}, pps: map[int]float64{1: 95000, 2: 96000}})
	port(t, f, 4, "xe-5/0/11", 90000, 600e6, 9000, 50e6, 1)
	if list = evaluate(now.Add(4 * time.Minute)); len(list) != 3 {
		t.Fatalf("a surge seen on two earlier days: %+v", list)
	}
	// When the history can't be read, the surge is reported rather than missed.
	d.UseHistory(&fakeHistory{err: errors.New("the metric store is down")})
	port(t, f, 5, "xe-5/0/5", 90000, 600e6, 9000, 50e6, 1)
	if list = evaluate(now.Add(5 * time.Minute)); len(list) != 4 {
		t.Fatalf("a surge with no history to read: %+v", list)
	}
}

func TestDetectionMemoryIsBounded(t *testing.T) {
	f, d := ddosSetup(t)
	// A scan of a huge number of destinations stops adding them at the limit.
	var records []Record
	for i := range maxTargetsPerTenant {
		records = append(records, Record{Src: netip.MustParseAddr("198.51.100.1"), Dst: netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)}), Protocol: 17, Packets: 1, Bytes: 60})
	}
	d.Observe(f.tenantA, f.deviceA, records)
	if n := len(d.tenants[f.tenantA].windows); n > maxTargetsPerTenant {
		t.Fatalf("%d targets", n)
	}
}

func TestParseNetworks(t *testing.T) {
	got, err := ParseNetworks("203.0.113.7/24\n\n2001:db8::/32 # v6\n192.0.2.1")
	if err != nil || len(got) != 3 || got[0].String() != "203.0.113.0/24" || got[2].Bits() != 32 {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := ParseNetworks("not a network"); err == nil {
		t.Fatal("accepted nonsense")
	}
}

// many is a minute of small traffic to dst from n different sources, starting at an address.
func many(dst string, n int, from [4]byte, packetsEach uint64, protocol uint8, dstPort uint16, flags uint8) []Record {
	out := make([]Record, 0, n)
	for i := range n {
		src := netip.AddrFrom4([4]byte{from[0], from[1], from[2] + byte(i/250), from[3] + byte(i%250)})
		out = append(out, Record{Src: src, Dst: netip.MustParseAddr(dst), Protocol: protocol, SrcPort: 40000, DstPort: dstPort, TCPFlags: flags, Packets: packetsEach, Bytes: packetsEach * 80})
	}
	return out
}

// An attack needn't be much traffic: one address reached by thousands of different outside
// addresses at once, or flooded with connection attempts, is found by those signs alone.
func TestAttacksAreFoundBySignsOtherThanVolume(t *testing.T) {
	f, d := ddosSetup(t)
	ctx := context.Background()
	if err := db.InTenant(ctx, f.pool, f.tenantA, func(tx pgx.Tx) error {
		s := DefaultSettings()
		s.Networks = "203.0.113.0/24\n10.20.0.0/16"
		return SaveSettings(ctx, tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	minute := 0
	next := func(records ...[]Record) []Event {
		t.Helper()
		for _, r := range records {
			d.Observe(f.tenantA, f.deviceA, r)
		}
		minute++
		if err := d.Evaluate(ctx, start.Add(time.Duration(minute)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		return events(t, f, f.tenantA)
	}
	// A web server with 400 visitors a minute, and a mail server with a few: learned as usual.
	web := func() []Record { return many("203.0.113.80", 400, [4]byte{198, 51, 0, 1}, 20, 6, 443, 0x18) }
	mail := func() []Record { return many("203.0.113.25", 20, [4]byte{198, 51, 100, 1}, 20, 6, 25, 0x18) }
	for range 20 {
		if list := next(web(), mail()); len(list) != 0 {
			t.Fatalf("usual visitors reported: %+v", list)
		}
	}
	// The web server on a busier minute: half again as many visitors is no attack.
	if list := next(many("203.0.113.80", 600, [4]byte{198, 51, 0, 1}, 20, 6, 443, 0x18), mail()); len(list) != 0 {
		t.Fatalf("a busy minute reported: %+v", list)
	}
	// Three thousand different outside addresses reach the mail server, a few packets each: under
	// a thousand packets a second in all, far below any traffic limit.
	list := next(web(), many("203.0.113.25", 3000, [4]byte{192, 0, 0, 1}, 15, 17, 25, 0))
	if len(list) != 1 || list[0].Target != "203.0.113.25" || list[0].Sources < 2900 || list[0].PeakPPS > 2000 {
		t.Fatalf("many sources: %+v", list)
	}
	// A quiet address isn't remembered, so there is no "usually" to quote for it.
	if list[0].Signs != "3000 different outside addresses in a minute" || !strings.Contains(list[0].Summary, "Signs: 3000 different outside addresses") {
		t.Fatalf("signs %q, summary %q", list[0].Signs, list[0].Summary)
	}

	// The tenant's own addresses reaching its own server don't count as outside sources.
	if list := next(web(), mail(), many("203.0.113.26", 2000, [4]byte{10, 20, 0, 1}, 5, 6, 80, 0x18)); len(list) != 1 {
		t.Fatalf("the tenant's own users reported: %+v", list)
	}

	// Connection attempts: 6,000 SYNs a second from a handful of addresses, still little traffic.
	list = next(web(), mail(), many("203.0.113.90", 30, [4]byte{192, 0, 2, 1}, 12000, 6, 22, 0x02))
	var syn *Event
	for i := range list {
		if list[i].Target == "203.0.113.90" {
			syn = &list[i]
		}
	}
	if syn == nil || syn.Vector != "SYN flood" || !strings.Contains(syn.Signs, "new connections a second") {
		t.Fatalf("connection flood: %+v", list)
	}

	// With both rules turned off, the same signs are left alone.
	if err := db.InTenant(ctx, f.pool, f.tenantA, func(tx pgx.Tx) error {
		s := DefaultSettings()
		s.Networks, s.MinSources, s.MinSynPPS = "203.0.113.0/24\n10.20.0.0/16", 0, 0
		return SaveSettings(ctx, tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	before := len(next(web(), mail()))
	if list := next(web(), mail(), many("203.0.113.70", 3000, [4]byte{192, 0, 0, 1}, 15, 17, 53, 0), many("203.0.113.71", 30, [4]byte{192, 0, 2, 1}, 12000, 6, 22, 0x02)); len(list) != before {
		t.Fatalf("rules that are off still fired: %+v", list)
	}
}
