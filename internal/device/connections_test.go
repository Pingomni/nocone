package device

import (
	"reflect"
	"testing"
	"time"
)

func TestParseDescription(t *testing.T) {
	cases := []struct {
		text string
		want Description
		ok   bool
	}{
		{"Cust: Acme Corp [100M] {C-42} (Rack 7)", Description{Role: "customer", Name: "Acme Corp", Circuit: "C-42", Note: "Rack 7", Tags: []string{}, ContractBps: 100_000_000}, true},
		{"transit: Cogent [10G]", Description{Role: "transit", Name: "Cogent", Tags: []string{}, ContractBps: 10_000_000_000}, true},
		{"Link:_FTD-2[150][Trunk](Eth1/5)", Description{Role: "core", Name: "FTD-2", Note: "Eth1/5", Tags: []string{"150", "Trunk"}}, true},
		{"PEER: Some_IX", Description{Role: "peering", Name: "Some IX", Tags: []string{}}, true},
		{"Server: db1 [1.5Gbps]", Description{Role: "server", Name: "db1", Tags: []string{}, ContractBps: 1_500_000_000}, true},
		{"UPLINK: Telia [10G] {T-7}", Description{Role: "uplink", Name: "Telia", Circuit: "T-7", Tags: []string{}, ContractBps: 10_000_000_000}, true},
		{"EX: ANIX", Description{Role: "exchange", Name: "ANIX", Tags: []string{}}, true},
		{"ex:: RIPE", Description{Role: "exchange", Name: "RIPE", Tags: []string{}}, true},
		{"Existing: management VLAN", Description{}, false},
		{"Existing management VLAN 10", Description{}, false},
		{"Uplink to rack 1", Description{}, false},
		{"", Description{}, false},
		{"Note: something else", Description{}, false},
		{"Cust:", Description{}, false},
		{"Cust: [100M]", Description{}, false},
		{"http://example.net:8080/", Description{}, false},
	}
	for _, c := range cases {
		got, ok := ParseDescription(c.text)
		if ok != c.ok || (ok && !reflect.DeepEqual(got, c.want)) {
			t.Errorf("%q: got %+v, %v; want %+v, %v", c.text, got, ok, c.want, c.ok)
		}
	}
}

func TestCurrentPeriod(t *testing.T) {
	at := func(day, hour int) time.Time { return time.Date(2026, 11, day, hour, 0, 0, 0, time.UTC) }
	starts, ends := at(10, 2), at(10, 4)
	cases := []struct {
		name    string
		repeats string
		now     time.Time
		start   time.Time
		status  string
	}{
		{"one-off, before", "none", at(9, 12), at(10, 2), "scheduled"},
		{"one-off, at the start", "none", at(10, 2), at(10, 2), "active"},
		{"one-off, during", "none", at(10, 3), at(10, 2), "active"},
		{"one-off, at the end", "none", at(10, 4), at(10, 2), "finished"},
		{"one-off, after", "none", at(20, 0), at(10, 2), "finished"},
		{"daily, before the first", "daily", at(9, 3), at(10, 2), "scheduled"},
		{"daily, during the first", "daily", at(10, 3), at(10, 2), "active"},
		{"daily, between", "daily", at(10, 12), at(11, 2), "scheduled"},
		{"daily, days later", "daily", at(15, 3), at(15, 2), "active"},
		{"weekly, between", "weekly", at(12, 3), at(17, 2), "scheduled"},
		{"weekly, a week later", "weekly", at(17, 3), at(17, 2), "active"},
	}
	for _, c := range cases {
		start, end, status := currentPeriod(starts, ends, c.repeats, c.now)
		if !start.Equal(c.start) || status != c.status || !end.Equal(start.Add(2*time.Hour)) {
			t.Errorf("%s: %v to %v, %s; want %v, %s", c.name, start, end, status, c.start, c.status)
		}
	}
}

func TestCheckWindow(t *testing.T) {
	start := time.Date(2026, 11, 10, 2, 0, 0, 0, time.UTC)
	good := NewWindow{Name: "Upgrade", StartsAt: start, EndsAt: start.Add(2 * time.Hour)}
	if err := good.CheckWindow(); err != nil || good.Repeats != "none" {
		t.Errorf("good: %v, %q", err, good.Repeats)
	}
	for name, bad := range map[string]NewWindow{
		"no name":             {StartsAt: start, EndsAt: start.Add(time.Hour)},
		"ends before":         {Name: "x", StartsAt: start, EndsAt: start.Add(-time.Hour)},
		"too long":            {Name: "x", StartsAt: start, EndsAt: start.Add(31 * 24 * time.Hour)},
		"unknown repeat":      {Name: "x", StartsAt: start, EndsAt: start.Add(time.Hour), Repeats: "hourly"},
		"overlaps its repeat": {Name: "x", StartsAt: start, EndsAt: start.Add(25 * time.Hour), Repeats: "daily"},
		"device and group":    {Name: "x", StartsAt: start, EndsAt: start.Add(time.Hour), DeviceID: "a", GroupID: "b"},
	} {
		if err := bad.CheckWindow(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
