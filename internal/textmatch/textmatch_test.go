package textmatch

import "testing"

func TestMatch(t *testing.T) {
	cases := []struct {
		pattern, text string
		want          bool
	}{
		{"", "anything", true},
		{"link down", "Interface ether1 LINK DOWN now", true},
		{"link down", "link up", false},
		{"%LINK-3-*", "%LINK-3-UPDOWN: Interface Gi0/1", true},
		{"%LINK-3-*", "x %LINK-3-UPDOWN", false},
		{"*dhcp*lease*", "dhcp1 assigned lease 10.0.0.5", true},
		{"a.b", "axb", false},
		{"user ? logged", "user x logged", true},
		{"user ? logged", "user x logged in", false},
		{"user ? logged*", "user x logged in", true},
	}
	for _, c := range cases {
		p, err := Compile(c.pattern)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Match(c.text); got != c.want {
			t.Errorf("%q on %q: %v", c.pattern, c.text, got)
		}
	}
}
