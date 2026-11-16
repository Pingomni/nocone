package sources

import (
	"strings"
	"testing"
)

func TestJSONValuesAreFoundByPath(t *testing.T) {
	body := []byte(`{"status":"ok","data":{"temp":"41.5","fans":[{"rpm":3900},{"rpm":4100}],"up":true,"name":"core"},"big":12345678901234567890}`)
	got, problems := ParseJSON(body, []JSONItem{
		{Name: "Temperature", Path: "$.data.temp", Unit: "°C"},
		{Name: "Fan 2", Path: "data.fans[1].rpm"},
		{Name: "Up", Path: "data.up"},
		{Name: "Name", Path: "data.name"},
		{Name: "Kilo", Path: "data.fans[0].rpm", Scale: 0.001},
		{Name: "Missing", Path: "data.nothing"},
		{Name: "Past the end", Path: "data.fans[5].rpm"},
	})
	if len(got) != 5 || len(problems) != 2 {
		t.Fatalf("got %+v, problems %v", got, problems)
	}
	want := map[string]float64{"Temperature": 41.5, "Fan 2": 4100, "Up": 1, "Kilo": 3.9}
	for _, r := range got {
		if w, ok := want[r.Name]; ok && (r.Value == nil || *r.Value != w) {
			t.Errorf("%s = %v, want %v", r.Name, r.Value, w)
		}
	}
	if got[3].Name != "Name" || got[3].Value != nil || got[3].Text != "core" {
		t.Fatalf("a text value: %+v", got[3])
	}
	if _, problems := ParseJSON([]byte("<html>"), []JSONItem{{Name: "x", Path: "a"}}); len(problems) != 1 {
		t.Fatal("an answer that isn't JSON wasn't reported")
	}
}

func TestPrometheusSeriesAreKeptByNameAndLabel(t *testing.T) {
	body := []byte(`# HELP node_load1 1m load average.
# TYPE node_load1 gauge
node_load1 0.42
node_load5 0.3 1700000000000
node_filesystem_avail_bytes{device="/dev/sda1",fstype="ext4",mountpoint="/"} 1.2e+10
node_filesystem_avail_bytes{device="tmpfs",fstype="tmpfs",mountpoint="/run"} 4e+08
node_cpu_seconds_total{cpu="0",mode="idle"} 1234.5
node_cpu_seconds_total{cpu="0",mode="user"} 99
weird{label="a \"quoted\", value"} 7
broken{label="x" 1
nan_metric NaN
`)
	got, problems := ParseProm(body, PromSpec{Metrics: []string{"node_load*", "node_filesystem_avail_bytes", "weird", "nan_metric"}, Labels: []string{"fstype!=tmpfs"}})
	names := []string{}
	for _, r := range got {
		names = append(names, r.Name)
	}
	joined := strings.Join(names, " | ")
	if len(got) != 4 || len(problems) != 0 || !strings.Contains(joined, `node_filesystem_avail_bytes{device="/dev/sda1",fstype="ext4",mountpoint="/"}`) || strings.Contains(joined, "tmpfs") {
		t.Fatalf("kept %s, problems %v", joined, problems)
	}
	if *got[0].Value != 0.42 || *got[1].Value != 0.3 {
		t.Fatalf("values %v %v", *got[0].Value, *got[1].Value)
	}
	if _, problems := ParseProm(body, PromSpec{Metrics: []string{"nothing_like_this"}}); len(problems) != 1 {
		t.Fatal("no match wasn't reported")
	}
	if _, problems := ParseProm(body, PromSpec{Metrics: []string{"x"}, Labels: []string{"novalue"}}); len(problems) != 1 {
		t.Fatal("a bad label filter wasn't reported")
	}
}

func TestSourcesAreChecked(t *testing.T) {
	base := Input{DeviceID: "d", Name: "API", Kind: "json", URL: "https://api.example.net/status", Items: []JSONItem{{Name: "a", Path: "x"}}}
	if err := base.validate(); err != nil || base.IntervalS != 60 {
		t.Fatalf("a good source: %v %d", err, base.IntervalS)
	}
	for name, change := range map[string]func(*Input){
		"no url":         func(in *Input) { in.URL = "" },
		"ftp":            func(in *Input) { in.URL = "ftp://x/y" },
		"password in it": func(in *Input) { in.URL = "https://u:p@api.example.net/" },
		"metadata":       func(in *Input) { in.URL = "http://169.254.169.254/latest" },
		"too often":      func(in *Input) { in.IntervalS = 5 },
		"no items":       func(in *Input) { in.Items = nil },
		"same name":      func(in *Input) { in.Items = []JSONItem{{Name: "a", Path: "x"}, {Name: "A", Path: "y"}} },
		"bad header":     func(in *Input) { in.Headers = "no colon here" },
		"unknown kind":   func(in *Input) { in.Kind = "xml" },
		"prom no names":  func(in *Input) { in.Kind = "prometheus"; in.Prom = PromSpec{} },
	} {
		in := base
		change(&in)
		if err := in.validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	h, err := parseHeaders("Authorization: Bearer abc:def\n\nX-Key:  1 ")
	if err != nil || h["Authorization"] != "Bearer abc:def" || h["X-Key"] != "1" {
		t.Fatalf("headers %v %v", h, err)
	}
}
