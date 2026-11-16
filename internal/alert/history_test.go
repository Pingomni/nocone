package alert

import (
	"context"
	"strings"
	"testing"
)

type fakeHistory struct {
	answers map[string]map[string]float64
	asked   []string
}

func (f *fakeHistory) QueryVector(_ context.Context, query, _ string) (map[string]float64, error) {
	f.asked = append(f.asked, query)
	for prefix, answer := range f.answers {
		if strings.HasPrefix(query, prefix) {
			return answer, nil
		}
	}
	return map[string]float64{}, nil
}

func TestConditionsOverAPeriod(t *testing.T) {
	sensor := metricsFor("sensor")
	port := metricsFor("port")
	for text, want := range map[string]string{"avg(value, 5m)": "avg(value,5m)", "MAX(sensor_value,60m)": "max(value,1h)", "nodata(value,1440m)": "nodata(value,1d)"} {
		c := Condition{Metric: text, Op: "gt", Value: "1"}
		if err := normalize(&c, sensor, false); err != nil || c.Metric != want {
			t.Errorf("%s: %q, %v", text, c.Metric, err)
		}
	}
	for text, metrics := range map[string][]Metric{"avg(value,30s)": sensor, "avg(value,8d)": sensor, "median(value,5m)": sensor, "avg(name,5m)": sensor, "delta(in_bps,1h)": port, "avg(in_bps,2m)": port, "avg(nothing,5m)": sensor} {
		c := Condition{Metric: text, Op: "gt", Value: "1"}
		if err := normalize(&c, metrics, false); err == nil {
			t.Errorf("%s was accepted", text)
		}
	}
	// A function compared with another: traffic now against its usual level.
	c := Condition{Metric: "in_bps", Op: "gt", Value: "@avg(in_bps,1d)"}
	if err := normalize(&c, port, false); err != nil || c.Value != "@avg(in_bps,1d)" {
		t.Fatalf("a function as the value: %q %v", c.Value, err)
	}

	f := &fakeHistory{answers: map[string]map[string]float64{
		"avg_over_time(nocone_entity_value": {"e1": 81, "e2": 40},
		"count_over_time(":                  {"e1": 12},
		"rate(nocone_port_in_octets_total":  {"p1": 50},
	}}
	History = f
	defer func() { History = nil }()
	targets := []target{
		{key: "e1", values: map[string]string{"value": "50"}},
		{key: "e2", values: map[string]string{"value": "90"}},
		{key: "e3", values: map[string]string{"value": "10"}},
	}
	conditions := []Condition{{Metric: "avg(value,15m)", Op: "gt", Value: "80"}, {Metric: "nodata(value,10m)", Op: "eq", Value: "1"}}
	withHistory(context.Background(), "tenant-1", conditions, targets)
	if targets[0].values["avg(value,15m)"] != "81" || targets[1].values["avg(value,15m)"] != "40" {
		t.Fatalf("averages %+v", targets)
	}
	if _, ok := targets[2].values["avg(value,15m)"]; ok {
		t.Fatal("a target with no history got an average")
	}
	if targets[0].values["nodata(value,10m)"] != "0" || targets[2].values["nodata(value,10m)"] != "1" {
		t.Fatalf("no data %+v", targets)
	}
	for _, q := range f.asked {
		if !strings.Contains(q, `tenant="tenant-1"`) {
			t.Fatalf("a query reached beyond the tenant: %s", q)
		}
	}
	res := compiled{}
	if failed := failures(conditions, false, targets[0].values, res); len(failed) != 1 || failed[0].Metric != "avg(value,15m)" {
		t.Fatalf("e1 failures %+v", failed)
	}
	// Use of a port's speed is worked out from the rate.
	ports := []target{{key: "p1", values: map[string]string{"speed_bps": "1000"}}}
	withHistory(context.Background(), "tenant-1", []Condition{{Metric: "avg(in_use_percent,5m)", Op: "gt", Value: "10"}}, ports)
	if ports[0].values["avg(in_use_percent,5m)"] != "5" {
		t.Fatalf("use of speed %+v", ports[0].values)
	}
}

func TestVariablesTakeTheDevicesOwnValueFirst(t *testing.T) {
	sensor := metricsFor("sensor")
	c := Condition{Metric: "value", Op: "gt", Value: "{$temp_high}"}
	if err := normalize(&c, sensor, false); err != nil || c.Value != "{$TEMP_HIGH}" {
		t.Fatalf("normalized %q %v", c.Value, err)
	}
	if err := normalize(&Condition{Metric: "value", Op: "gt", Value: "{$bad name}"}, sensor, false); err == nil {
		t.Fatal("a bad variable name was accepted")
	}
	values := map[string]string{"value": "75", variableKey + "temp_high": "70"}
	if ok, _ := c.test(values, compiled{}); !ok {
		t.Fatal("75 over a variable of 70 didn't hold")
	}
	delete(values, variableKey+"temp_high")
	if ok, _ := c.test(values, compiled{}); ok {
		t.Fatal("an unset variable held")
	}
}
