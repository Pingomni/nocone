package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/metrics"
)

func TestCustomReports(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant, tenantName string
	if err := pool.QueryRow(ctx, `SELECT u.tenant_id::text, t.name FROM users u JOIN tenants t ON t.id = u.tenant_id WHERE u.username = 'admin'`).Scan(&tenant, &tenantName); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM custom_reports`)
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
	core, edge := add("192.0.2.71", "core-r1"), add("192.0.2.72", "edge-r2")
	ports := map[string]string{}
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		for _, p := range []struct{ device, name, alias string }{{core, "xe-0/0/0", "Transit: HE"}, {core, "xe-0/0/1", "Cust: Acme"}, {edge, "ether1", "Cust: Beta"}} {
			var id string
			if err := tx.QueryRow(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name, alias, speed_bps) VALUES ($1, $2, (SELECT count(*) + 1 FROM ports WHERE device_id = $2), $3, $4, 1e9) RETURNING id::text`,
				tenant, p.device, p.name, p.alias).Scan(&id); err != nil {
				return err
			}
			ports[p.name] = id
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Twenty minutes of history: core always up, edge down half the time; port traffic at steady rates.
	now := time.Now()
	var samples []metrics.Sample
	for i := range 20 {
		at := now.Add(time.Duration(i-20) * time.Minute)
		up := 1.0
		if i%2 == 0 {
			up = 0
		}
		dev := func(id string) map[string]string { return map[string]string{"tenant": tenant, "device": id} }
		port := func(id, name string) map[string]string {
			return map[string]string{"tenant": tenant, "device": id, "port": ports[name]}
		}
		samples = append(samples,
			metrics.Sample{Name: "nocone_device_up", Labels: dev(core), Value: 1, At: at},
			metrics.Sample{Name: "nocone_device_up", Labels: dev(edge), Value: up, At: at},
			metrics.Sample{Name: "nocone_device_latency_ms", Labels: dev(core), Value: 2, At: at},
			metrics.Sample{Name: "nocone_device_latency_ms", Labels: dev(edge), Value: 30, At: at},
			metrics.Sample{Name: "nocone_device_cpu_percent", Labels: dev(core), Value: 10 + float64(i), At: at},
			// 1 MB/s in on transit, 0.1 MB/s on the customer port, 0.5 MB/s on the edge.
			metrics.Sample{Name: "nocone_port_in_octets_total", Labels: port(core, "xe-0/0/0"), Value: float64(i) * 60 * 1e6, At: at},
			metrics.Sample{Name: "nocone_port_out_octets_total", Labels: port(core, "xe-0/0/0"), Value: float64(i) * 60 * 2e5, At: at},
			metrics.Sample{Name: "nocone_port_in_octets_total", Labels: port(core, "xe-0/0/1"), Value: float64(i) * 60 * 1e5, At: at},
			metrics.Sample{Name: "nocone_port_in_octets_total", Labels: port(edge, "ether1"), Value: float64(i) * 60 * 5e5, At: at},
			metrics.Sample{Name: "nocone_port_in_errors_total", Labels: port(core, "xe-0/0/1"), Value: float64(i) * 3, At: at},
		)
	}
	if err := metrics.New(os.Getenv("NOCONE_VM_URL")).Write(ctx, samples); err != nil {
		t.Fatal(err)
	}
	// The samples are back-dated, and the metric store caches what it works out over a window: a
	// report run before all of them are searchable would keep a half-filled answer. So the test waits
	// for every sample, read raw, before running any report.
	visible := func() int {
		form := url.Values{"query": {`{__name__=~"nocone_device_up|nocone_port_in_octets_total",tenant="` + tenant + `",device=~"` + core + "|" + edge + `"}[1h]`}}
		res, err := http.PostForm(os.Getenv("NOCONE_VM_URL")+"/api/v1/query", form)
		if err != nil {
			return 0
		}
		defer res.Body.Close()
		var parsed struct {
			Data struct {
				Result []struct {
					Values [][2]any `json:"values"`
				} `json:"result"`
			} `json:"data"`
		}
		_ = json.NewDecoder(res.Body).Decode(&parsed)
		n := 0
		for _, r := range parsed.Data.Result {
			n += len(r.Values)
		}
		return n
	}
	for i := 0; visible() < 100 && i < 200; i++ {
		time.Sleep(100 * time.Millisecond)
	}

	// The menu of columns comes with the list.
	status, body := call(t, http.MethodGet, base+"/reports/custom", "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"id":"latency_p95"`) || !strings.Contains(body, `"id":"billable_p95"`) || !strings.Contains(body, `"reports":[]`) {
		t.Fatalf("list %d %s", status, body)
	}
	for name, bad := range map[string]string{
		"no columns":               `{"name":"x","level":"device","columns":[]}`,
		"a port column per device": `{"name":"x","level":"device","columns":["in_peak"]}`,
		"an unknown column":        `{"name":"x","level":"port","columns":["mood"]}`,
		"sort by a missing one":    `{"name":"x","level":"device","columns":["availability"],"sort_by":"cpu_max"}`,
		"another's group":          `{"name":"x","level":"device","columns":["availability"],"group_id":"11111111-1111-4111-8111-111111111111"}`,
	} {
		if status, body := call(t, http.MethodPost, base+"/reports/custom", bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}

	type result struct {
		Columns []string   `json:"columns"`
		Rows    [][]string `json:"rows"`
	}
	// The metric store takes a while to make everything just written searchable, so a report is run
	// until it shows what the test wrote, and the test then checks the rest of it.
	run := func(path, body string, ready func(result) bool) result {
		t.Helper()
		var out result
		// The metric store takes a moment to make what was written searchable.
		for range 120 {
			method := http.MethodGet
			if body != "" {
				method = http.MethodPost
			}
			status, text := call(t, method, base+path, body, admin)
			if status != http.StatusOK {
				t.Fatalf("%s %d %s", path, status, text)
			}
			out = result{}
			_ = json.Unmarshal([]byte(text), &out)
			if ready(out) {
				return out
			}
			time.Sleep(250 * time.Millisecond)
		}
		return out
	}

	// Per device, worst availability first.
	devices := run("/reports/custom/run?days=1", `{"name":"Uptime","level":"device","columns":["availability","latency_avg","cpu_max"],"sort_by":"availability","sort_desc":false}`,
		func(r result) bool {
			return len(r.Rows) == 2 && r.Rows[1][2] == "100.000" && r.Rows[0][2] == "50.000" && r.Rows[1][4] == "29.0"
		})
	if strings.Join(devices.Columns, "|") != "Device|Address|Availability %|Latency avg (ms)|CPU max %" || len(devices.Rows) != 2 {
		t.Fatalf("device report %+v", devices)
	}
	if devices.Rows[0][0] != "edge-r2" || devices.Rows[0][2] != "50.000" || devices.Rows[1][0] != "core-r1" || devices.Rows[1][2] != "100.000" || devices.Rows[1][3] != "2.0" || devices.Rows[1][4] != "29.0" {
		t.Fatalf("device rows %v", devices.Rows)
	}

	// Per port, only customer ports, busiest first; one device chosen leaves the other out.
	status, body = call(t, http.MethodPost, base+"/reports/custom", `{"name":"Customer ports","level":"port","columns":["in_peak","errors","peak_use"],"port_match":"cust","sort_by":"in_peak","sort_desc":true,"days":1}`, admin)
	if status != http.StatusOK {
		t.Fatalf("save %d %s", status, body)
	}
	var saved struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &saved)
	portReport := run("/reports/custom/"+saved.ID, "", func(r result) bool {
		return len(r.Rows) == 2 && r.Rows[0][4] == "4.0" && r.Rows[1][5] == "57"
	})
	if len(portReport.Rows) != 2 || portReport.Rows[0][1] != "ether1" || portReport.Rows[0][4] != "4.0" || portReport.Rows[1][1] != "xe-0/0/1" || portReport.Rows[1][5] != "57" {
		t.Fatalf("port rows %v", portReport.Rows)
	}
	if portReport.Rows[0][6] != "0.4" {
		t.Fatalf("peak use of a 1 Gbps port at 4 Mbps: %v", portReport.Rows[0])
	}
	only := run("/reports/custom/run?days=1", `{"name":"x","level":"port","columns":["in_peak"],"port_match":"cust","device_ids":["`+core+`"]}`, func(r result) bool { return len(r.Rows) == 1 && r.Rows[0][4] != "" })
	if len(only.Rows) != 1 || only.Rows[0][1] != "xe-0/0/1" {
		t.Fatalf("one device %v", only.Rows)
	}

	// CSV downloads, and a viewer can run a saved report but not change it.
	res := get(t, base+"/reports/custom/"+saved.ID+"?format=csv", admin)
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Disposition"), "Customer-ports-") {
		t.Fatalf("csv %d %v", res.StatusCode, res.Header)
	}
	res.Body.Close()
	addUser(t, tenantName, "report-viewer", "viewer")
	viewer := loginAs(t, srv.URL, "report-viewer")
	if status, _ := call(t, http.MethodGet, base+"/reports/custom/"+saved.ID, "", viewer); status != http.StatusOK {
		t.Fatalf("viewer run %d", status)
	}
	if status, _ := call(t, http.MethodDelete, base+"/reports/custom/"+saved.ID, "", viewer); status != http.StatusForbidden {
		t.Fatalf("viewer deleted %d", status)
	}

	// A saved report can be scheduled; a schedule for a report that doesn't exist can't.
	status, body = call(t, http.MethodPost, base+"/channels", `{"name":"Mail","kind":"email","min_severity":"critical","config":{"smtp_host":"192.0.2.25","smtp_port":587,"from":"noc@example.com","to":"ops@example.com"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("channel %d %s", status, body)
	}
	_, body = call(t, http.MethodGet, base+"/channels", "", admin)
	var channels []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &channels)
	if status, body := call(t, http.MethodPost, base+"/report-schedules", `{"report":"custom","custom_report_id":"11111111-1111-4111-8111-111111111111","days":7,"frequency":"weekly","channel_id":"`+channels[0].ID+`"}`, admin); status != http.StatusBadRequest {
		t.Fatalf("schedule for nothing %d %s", status, body)
	}
	if status, body := call(t, http.MethodPost, base+"/report-schedules", `{"report":"custom","custom_report_id":"`+saved.ID+`","days":7,"frequency":"weekly","channel_id":"`+channels[0].ID+`"}`, admin); status != http.StatusCreated {
		t.Fatalf("schedule %d %s", status, body)
	}
	if _, body := call(t, http.MethodGet, base+"/report-schedules", "", admin); !strings.Contains(body, `"custom_name":"Customer ports"`) {
		t.Fatalf("schedules %s", body)
	}
	// Deleting the report takes its schedule with it.
	if status, _ := call(t, http.MethodDelete, base+"/reports/custom/"+saved.ID, "", admin); status != http.StatusNoContent {
		t.Fatal("delete")
	}
	if _, body := call(t, http.MethodGet, base+"/report-schedules", "", admin); strings.TrimSpace(body) != "[]" {
		t.Fatalf("schedule left behind: %s", body)
	}
}
