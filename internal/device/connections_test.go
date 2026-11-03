package device

import (
	"reflect"
	"testing"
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
