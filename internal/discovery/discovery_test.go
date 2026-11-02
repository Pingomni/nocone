package discovery

import (
	"strings"
	"testing"
)

func TestParseTarget(t *testing.T) {
	cases := []struct {
		target string
		count  int
		first  string
	}{{"192.0.2.5", 1, "192.0.2.5"}, {"192.0.2.0/30", 2, "192.0.2.1"}, {"192.0.2.0/31", 2, "192.0.2.0"}, {"192.0.2.9/32", 1, "192.0.2.9"}, {"192.0.2.77/24", 254, "192.0.2.1"}, {"10.0.0.0/22", 1022, "10.0.0.1"}, {"2001:db8::/126", 2, "2001:db8::1"}}
	for _, c := range cases {
		got, err := ParseTarget(c.target)
		if err != nil {
			t.Fatalf("%s: %v", c.target, err)
		}
		if len(got) != c.count || got[0] != c.first {
			t.Fatalf("%s: %d hosts starting %s", c.target, len(got), got[0])
		}
	}
	for _, bad := range []string{"", "banana", "10.0.0.0/8", "10.0.0.0/21", "2001:db8::/64"} {
		if _, err := ParseTarget(bad); err == nil || !strings.Contains(err.Error(), "") {
			t.Fatalf("%q accepted", bad)
		}
	}
}
