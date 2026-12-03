package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/metrics"
)

func TestMonthlyReportPage(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	build := func(names ...string) *monthlyReport {
		rep := &monthlyReport{Brand: "NOCOne", Month: month, Start: month, End: month.AddDate(0, 1, 0), Zone: time.UTC, Made: month.AddDate(0, 1, 0)}
		for d := month; d.Before(rep.End); d = d.AddDate(0, 0, 1) {
			rep.Days = append(rep.Days, d)
		}
		for _, name := range names {
			md := &monthlyDevice{Name: name, Device: device.Device{Host: "192.0.2.1", Status: "up", Vendor: "Cisco"}, EventCounts: map[string]int{"port": 12},
				Availability: f(99.2), CPUAvg: f(12), CPUMax: f(81), InBytes: f(3e12), OutBytes: f(1e9),
				DayUp: make([]*float64, 30), DayCPU: make([]*float64, 30), DayBytes: make([]*float64, 30),
				Outages:  []monthlyOutage{{Start: month.Add(50 * time.Hour), End: month.Add(53 * time.Hour)}, {Start: month.Add(700 * time.Hour), End: rep.End, Open: true}},
				Ports:    []monthlyPort{{Name: "Ethernet1/1", Alias: "<b>uplink</b>", SpeedBps: 1e9, InBytes: 2e12, OutBytes: 1e9, InPeak: 4e8, Errors: 3}},
				Readings: []monthlyReading{{Group: "Temperature", Name: "Inlet", Unit: "°C", Min: f(21), Avg: f(23.4), Max: f(31), Now: f(22)}},
				Faults:   []monthlyReading{{Name: "Power supply 2", State: "critical", Unit: "failed"}},
				Alerts:   []monthlyIncident{{Severity: "critical", Text: "Device down", Start: month.Add(50 * time.Hour)}}, AlertCount: 40,
				Changes: []monthlyEvent{{At: month.Add(60 * time.Hour), Text: "Configuration changed"}}, Tunnels: 35, TunnelsDown: 1, TunnelsDownNames: []string{"203.0.113.9"}, PortsTotal: 16, PortsUp: 9}
			for i := range 30 {
				md.DayUp[i], md.DayCPU[i], md.DayBytes[i] = f(1), f(float64(20+i)), f(float64(i)*1e9)
			}
			md.DayUp[2], md.DayUp[5], md.DayCPU[7] = f(0.95), nil, nil
			md.finish(rep)
			rep.Devices = append(rep.Devices, md)
		}
		return rep
	}
	var page bytes.Buffer
	if err := renderMonthly(&page, build("core-fw", `<script>alert(1)</script>`)); err != nil {
		t.Fatal(err)
	}
	html := page.String()
	if !strings.Contains(html, `<p class="brand"><svg`) || strings.Contains(html, "<img") {
		t.Error("a report without an uploaded logo should carry the product's mark")
	}
	withLogo := build("core-fw")
	withLogo.Logo = "data:image/png;base64,iVBORw0KGgo="
	var branded bytes.Buffer
	if err := renderMonthly(&branded, withLogo); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(branded.String(), `<img src="data:image/png;base64,iVBORw0KGgo=" alt="">`) || strings.Contains(branded.String(), `<p class="brand"><svg`) {
		t.Error("an uploaded logo should replace the mark in the report")
	}
	for _, want := range []string{"Monthly report, November 2026", "core-fw", "99.200%", "3 h 0 min", "still down", "Ethernet1/1", "&lt;b&gt;uplink&lt;/b&gt;", "Power supply 2", "35 site-to-site tunnels, 1 down now",
		"Inlet", "39 more alerts are not listed", "Configuration changed", `class="day serious"`, `class="day none"`, `class="line"`, `class="bar"`, "Port events", "&lt;script&gt;alert(1)&lt;/script&gt;", `href="#device-1"`} {
		if !strings.Contains(html, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(html, "<script") || strings.Contains(html, "<b>uplink") {
		t.Error("a name from the network reached the page as markup")
	}
	if n := strings.Count(html, `<section class="sheet"`); n != 3 || strings.Count(html, "</section>") != 3 {
		t.Errorf("a summary and two devices should be three sheets, got %d", n)
	}
	page.Reset()
	if err := renderMonthly(&page, build("only-one")); err != nil {
		t.Fatal(err)
	}
	if html := page.String(); strings.Count(html, `<section class="sheet"`) != 1 || strings.Count(html, "</section>") != 1 || strings.Contains(html, "average availability") {
		t.Error("one device should be one sheet with no summary")
	}
	// Devices added after the month are listed, not given a page; one added during it says since when.
	later := build("old-one", "mid-month")
	since := month.Add(26 * 24 * time.Hour)
	later.Devices[1].Since = &since
	later.Devices[1].finish(later)
	later.Later = []monthlyLater{{Name: "brand-new", Host: "192.0.2.9", Added: month.AddDate(0, 1, 2)}}
	page.Reset()
	if err := renderMonthly(&page, later); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Added after this month", "brand-new", "3 December 2026", "Monitored since 27 Nov 00:00", "since 27 November"} {
		if !strings.Contains(page.String(), want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// 0.8% of the four days it was watched, not of the month.
	if got := later.Devices[1].Downtime; got < 40*time.Minute || got > 50*time.Minute {
		t.Errorf("downtime of a device added on the 27th: %v", got)
	}
	// Load given only as processor readings fills the processor figures, and names sort as people count.
	md := &monthlyDevice{Readings: []monthlyReading{{Group: "Processor", Name: "CPU 10", Unit: "%", Avg: f(10), Max: f(40)}, {Group: "Processor", Name: "CPU 2", Unit: "%", Avg: f(20), Max: f(90)}, {Group: "Memory", Name: "Memory", Unit: "%", Avg: f(70), Max: f(99)}}}
	md.finish(later)
	if md.CPUAvg == nil || *md.CPUAvg != 15 || *md.CPUMax != 90 || md.Readings[0].Name != "CPU 2" || md.Readings[1].Name != "CPU 10" {
		t.Errorf("processor figures from readings: %v %v %v", md.CPUAvg, md.CPUMax, md.Readings)
	}
	// Downtime comes from availability when history has it, and from the outages when it doesn't.
	rep := build("x")
	if got := rep.Devices[0].Downtime; got < 5*time.Hour || got > 6*time.Hour {
		t.Errorf("0.8%% of November is about 5.8 hours, got %v", got)
	}
}

func TestMonthlyReport(t *testing.T) {
	var pool *pgxpool.Pool
	var server *Server
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) { pool, server = p, s })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM report_schedules WHERE report = 'monthly'; DELETE FROM notification_channels WHERE name = 'Monthly mail'; DELETE FROM devices WHERE host IN ('192.0.2.81', '192.0.2.82')`)
			return err
		})
	})
	add := func(host, name string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","display_name":"`+name+`","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
		if status != http.StatusCreated {
			t.Fatalf("device %d %s", status, body)
		}
		var d struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(body), &d)
		return d.ID
	}
	fw := add("192.0.2.81", "monthly-fw")
	sw := add("192.0.2.82", "monthly-sw")
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if now.Sub(start) < time.Hour {
		t.Skip("the month has only just begun")
	}
	var portID, sensorID string
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name, alias, speed_bps) VALUES ($1, $2, 1, 'wan0', 'Uplink', 1e9) RETURNING id::text`, tenant, fw).Scan(&portID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO entities (tenant_id, device_id, kind, key, name, value, unit) VALUES ($1, $2, 'sensor', 't1', 'Inlet temperature', 25, '°C') RETURNING id::text`, tenant, fw).Scan(&sensorID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO entities (tenant_id, device_id, kind, key, name, state, state_text) VALUES ($1, $2, 'status', 'psu2', 'Power supply 2', 'critical', 'failed')`, tenant, fw); err != nil {
			return err
		}
		for _, e := range []struct {
			message string
			ago     time.Duration
		}{{"Device stopped responding", 30 * time.Minute}, {"Device is back up", 20 * time.Minute}, {"Device restarted", 19 * time.Minute}, {"Configuration changed", 10 * time.Minute}, {"Port wan0 went down", 5 * time.Minute}} {
			if _, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message, at) VALUES ($1, $2, 'warning', $3, $4)`, tenant, fw, e.message, now.Add(-e.ago)); err != nil {
				return err
			}
		}
		// The switch has been here for months. It came back from an SNMP failure this month, which is
		// not an outage: it never stopped answering.
		if _, err := tx.Exec(ctx, `UPDATE devices SET created_at = now() - interval '100 days' WHERE id = $1`, sw); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message, at) VALUES ($1, $2, 'good', 'Device is back up', $3)`, tenant, sw, now.Add(-40*time.Minute)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO problems (tenant_id, device_id, key, kind, severity, state, title, first_seen, last_seen, opened_at) VALUES ($1, $2, 'monthly-test', 'test', 'serious', 'open', 'Fan is failing', $3, $3, $3)`, tenant, fw, now.Add(-15*time.Minute))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var samples []metrics.Sample
	for i := range 20 {
		at := now.Add(time.Duration(i-20) * time.Minute)
		labels := map[string]string{"tenant": tenant, "device": fw}
		up := 1.0
		if i < 5 {
			up = 0
		}
		samples = append(samples,
			metrics.Sample{Name: "nocone_device_up", Labels: labels, Value: up, At: at},
			metrics.Sample{Name: "nocone_device_cpu_percent", Labels: labels, Value: 30 + float64(i), At: at},
			metrics.Sample{Name: "nocone_device_latency_ms", Labels: labels, Value: 4, At: at},
			metrics.Sample{Name: "nocone_port_in_octets_total", Labels: map[string]string{"tenant": tenant, "device": fw, "port": portID}, Value: float64(i) * 60 * 1e6, At: at},
			metrics.Sample{Name: "nocone_entity_value", Labels: map[string]string{"tenant": tenant, "device": fw, "entity": sensorID}, Value: 20 + float64(i), At: at},
		)
	}
	if err := metrics.New(os.Getenv("NOCONE_VM_URL")).Write(ctx, samples); err != nil {
		t.Fatal(err)
	}
	// Wait until every back-dated sample can be read, as the custom report test does.
	deadline := time.Now().Add(20 * time.Second)
	for {
		res, err := http.PostForm(os.Getenv("NOCONE_VM_URL")+"/api/v1/query", url.Values{"query": {`count_over_time(nocone_entity_value{tenant="` + tenant + `",entity="` + sensorID + `"}[1h])`}})
		if err == nil {
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if strings.Contains(string(body), `"20"`) {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the samples never became readable")
		}
		time.Sleep(200 * time.Millisecond)
	}

	get := func(query string) (int, http.Header, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, base+"/reports/monthly?"+query, nil)
		req.AddCookie(admin)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header, string(body)
	}
	month := now.Format("2006-01")
	status, header, page := get("month=" + month + "&device=" + fw)
	if status != http.StatusOK || !strings.HasPrefix(header.Get("Content-Type"), "text/html") {
		t.Fatalf("report %d %s %s", status, header.Get("Content-Type"), page)
	}
	if csp := header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("the page should be allowed nothing but its own styles: %s", csp)
	}
	for _, want := range []string{"monthly-fw", "192.0.2.81", "month in progress", "10 min", "1 outages, 1 restarts", "Configuration changed", "Device restarted", "Fan is failing", "Power supply 2",
		"Inlet temperature", "wan0", "Uplink", "1 ports, 0 up now", "4.0 ms", "Port events", "Monitored since"} {
		if !strings.Contains(page, want) {
			t.Errorf("the report lacks %q", want)
		}
	}
	if strings.Contains(page, "monthly-sw") || strings.Contains(page, "Device stopped responding") {
		t.Error("the report holds another device, or lists going down among the changes")
	}
	// The reading's month: 20 to 39.
	if !regexp.MustCompile(`Inlet temperature</td><td class="n">20</td><td class="n">29\.5</td><td class="n">39</td><td class="n">25</td>`).MatchString(page) {
		t.Errorf("the reading's lowest, average, highest and present values are wrong: %s", regexp.MustCompile(`Inlet temperature.{0,160}`).FindString(page))
	}
	// Everything, as a file to keep.
	status, header, page = get("month=" + month + "&download=1")
	if status != http.StatusOK || !strings.Contains(header.Get("Content-Disposition"), "monthly-report-"+month+".html") || !strings.Contains(page, "monthly-sw") || !strings.Contains(page, "average availability") {
		t.Errorf("whole report %d %s", status, header.Get("Content-Disposition"))
	}
	for _, bad := range []string{"month=2999-01", "month=last", "month=" + month + "&device=nonsense", "month=" + month + "&device=11111111-1111-4111-8111-111111111111"} {
		if status, _, _ := get(bad); status != http.StatusBadRequest {
			t.Errorf("%s gave %d", bad, status)
		}
	}
	// Last month by default: the switch was here, the firewall was added since.
	status, _, page = get("device=" + sw)
	if status != http.StatusOK || strings.Contains(page, "<td>Went down</td>") || strings.Contains(page, "Came back") {
		t.Errorf("last month for the switch gave %d, or an outage it never had", status)
	}
	if status, _, page = get("month=" + month + "&device=" + sw); status != http.StatusOK || !strings.Contains(page, "The device did not stop answering this month") {
		t.Errorf("coming back from an SNMP failure was counted as an outage: %d", status)
	}
	if status, _, page := get("device=" + fw); status != http.StatusBadRequest || !strings.Contains(page, "was added on") {
		t.Errorf("a device added since last month: %d %s", status, page)
	}

	// On a schedule it goes out as a page attached to the mail, early on the first of the month.
	port, inbox := mailbox(t)
	if status, body := call(t, http.MethodPost, base+"/channels", fmt.Sprintf(`{"name":"Monthly mail","kind":"email","min_severity":"warning","config":{"smtp_host":"127.0.0.1","smtp_port":%d,"from":"noc@example.net","to":"boss@example.net"}}`, port), admin); status/100 != 2 {
		t.Fatalf("channel %d %s", status, body)
	}
	_, list := call(t, http.MethodGet, base+"/channels", "", admin)
	channel := regexp.MustCompile(`"id":"([0-9a-f-]+)"[^}]*"name":"Monthly mail"`).FindStringSubmatch(list)
	if channel == nil {
		t.Fatalf("no channel in %s", list)
	}
	if status, body := call(t, http.MethodPost, base+"/report-schedules", fmt.Sprintf(`{"report":"monthly","days":1,"frequency":"daily","channel_id":%q}`, channel[1]), admin); status != http.StatusCreated {
		t.Fatalf("schedule %d %s", status, body)
	}
	var next time.Time
	var frequency string
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT next_run_at, frequency FROM report_schedules WHERE report = 'monthly'`).Scan(&next, &frequency)
	}); err != nil {
		t.Fatal(err)
	}
	if next = next.UTC(); next.Day() != 1 || next.Hour() != 6 || !next.After(now) || frequency != "monthly" {
		t.Errorf("it should first go out on the first of next month, monthly: %v %s", next, frequency)
	}
	if err := server.SendDueReports(ctx, next.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	select {
	case mail := <-inbox:
		attachment := regexp.MustCompile(`(?s)Content-Type: text/html[^\r]*\r\n[^\r]*\r\nContent-Disposition: attachment; filename="monthly-report-` + month + `\.html"\r\n\r\n(.*?)\r\n--`).FindStringSubmatch(mail)
		if attachment == nil || !strings.Contains(mail, "monthly report") {
			t.Fatalf("mail %.600s", mail)
		}
		page, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(attachment[1], "\r\n", ""))
		if err != nil || !strings.Contains(string(page), "monthly-fw") || !strings.Contains(string(page), "<!DOCTYPE html>") {
			t.Fatalf("attachment %.200s %v", page, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("nothing was sent")
	}
}
