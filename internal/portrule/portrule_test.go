package portrule

import "testing"

func TestMatch(t *testing.T) {
	cases := []struct {
		rule        Rule
		name, descr string
		ifType      int
		want        bool
	}{
		{Rule{NamePattern: "vlan*"}, "VLAN100", "", 135, true},
		{Rule{NamePattern: "vlan*"}, "ether1", "", 6, false},
		{Rule{NamePattern: "<l2tp-* <sstp-*"}, "<sstp-bob>", "", 23, true},
		{Rule{NamePattern: "Gi1/0/*"}, "Gi1/0/24", "", 6, true}, // * crosses the slashes
		{Rule{NamePattern: "Gi1/0/*"}, "Gi1/1/24", "", 6, false},
		{Rule{NamePattern: "ether?"}, "ether5", "", 6, true},
		{Rule{NamePattern: "ether?"}, "ether15", "", 6, false},
		{Rule{DescrPattern: "*customer*"}, "ether3", "Customer Anna", 6, true},
		{Rule{Types: []int{24}}, "lo", "", 24, true},
		{Rule{Types: []int{24}}, "lo", "", 6, false},
		{Rule{NamePattern: "vlan*", Types: []int{6}}, "vlan9", "", 135, false}, // every part must match
		{Rule{NamePattern: "a.b"}, "axb", "", 6, false},                          // a dot is just a dot
	}
	for _, c := range cases {
		if err := c.rule.compile(); err != nil {
			t.Fatal(err)
		}
		if got := c.rule.Match(c.name, c.descr, c.ifType); got != c.want {
			t.Errorf("%+v on %s/%q/%d: %v", c.rule, c.name, c.descr, c.ifType, got)
		}
	}
	rules := []Rule{{Action: Mute, NamePattern: "vlan*"}, {Action: Skip, Types: []int{24}}}
	for i := range rules {
		_ = rules[i].compile()
	}
	if !Skipped(rules, "lo0", "", 24) || Skipped(rules, "vlan1", "", 135) {
		t.Fatal("skipped")
	}
	if _, ok := muting(rules, "vlan1", "", 135); !ok {
		t.Fatal("muting")
	}
}

func TestValidate(t *testing.T) {
	r := Rule{Action: Mute, NamePattern: " vlan* ", Types: []int{135, 136}}
	if err := r.Validate(); err != nil || r.Label != "Ports named vlan*, VLAN" {
		t.Fatalf("%v %q", err, r.Label)
	}
	for _, bad := range []Rule{{Action: Mute}, {Action: "drop", NamePattern: "x"}, {Action: Skip, Types: []int{9999}}} {
		if err := bad.Validate(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
