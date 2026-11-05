package ipam

import (
	"net/netip"
	"strings"
	"testing"
)

func addrs(texts ...string) []netip.Addr {
	out := []netip.Addr{}
	for _, t := range texts {
		out = append(out, netip.MustParseAddr(t))
	}
	return out
}

func TestCapacity(t *testing.T) {
	for cidr, want := range map[string]string{
		"192.0.2.0/24": "254", "192.0.2.0/30": "2", "192.0.2.0/31": "2", "192.0.2.1/32": "1",
		"2001:db8::/64": "18446744073709551616", "2001:db8::1/128": "1",
	} {
		if got := Capacity(netip.MustParsePrefix(cidr)).String(); got != want {
			t.Errorf("%s: %s, want %s", cidr, got, want)
		}
	}
}

func TestFreeRanges(t *testing.T) {
	p := netip.MustParsePrefix("192.0.2.0/24")
	check := func(name string, got []FreeRange, want ...FreeRange) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %+v", name, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s %d: %+v, want %+v", name, i, got[i], want[i])
			}
		}
	}
	check("empty", FreeRanges(p, nil, nil), FreeRange{"192.0.2.1", "192.0.2.254", "254"})
	check("gaps", FreeRanges(p, addrs("192.0.2.1", "192.0.2.5", "192.0.2.6", "192.0.2.254"), nil),
		FreeRange{"192.0.2.2", "192.0.2.4", "3"}, FreeRange{"192.0.2.7", "192.0.2.253", "247"})
	check("around a smaller subnet", FreeRanges(p, addrs("192.0.2.3"), []netip.Prefix{netip.MustParsePrefix("192.0.2.128/25")}),
		FreeRange{"192.0.2.1", "192.0.2.2", "2"}, FreeRange{"192.0.2.4", "192.0.2.127", "124"})
	check("point to point /31 uses both", FreeRanges(netip.MustParsePrefix("192.0.2.0/31"), nil, nil), FreeRange{"192.0.2.0", "192.0.2.1", "2"})
	check("full /30", FreeRanges(netip.MustParsePrefix("192.0.2.0/30"), addrs("192.0.2.1", "192.0.2.2"), nil))
	check("IPv6", FreeRanges(netip.MustParsePrefix("2001:db8::/126"), addrs("2001:db8::1"), nil),
		FreeRange{"2001:db8::", "2001:db8::", "1"}, FreeRange{"2001:db8::2", "2001:db8::3", "2"})
	if got := FreeRanges(netip.MustParsePrefix("2001:db8::/64"), nil, nil); got[0].Count != "18446744073709551616" {
		t.Errorf("huge: %+v", got)
	}
	used := []netip.Addr{}
	for i := 2; i < 1000; i += 2 {
		used = append(used, netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)}))
	}
	if got := FreeRanges(netip.MustParsePrefix("10.0.0.0/20"), used, nil); len(got) != maxFreeRanges {
		t.Errorf("not limited: %d", len(got))
	}
}

func TestReadingDeviceAddresses(t *testing.T) {
	if a, ok := addressFromKey("1.4.158.173.160.81"); !ok || a.String() != "158.173.160.81" {
		t.Errorf("v4: %v %v", a, ok)
	}
	if a, ok := addressFromKey("2.16.32.1.13.184.0.0.0.0.0.0.0.0.0.0.0.1"); !ok || a.String() != "2001:db8::1" {
		t.Errorf("v6: %v %v", a, ok)
	}
	for _, bad := range []string{"", "1.4.1.2.3", "3.4.1.2.3.4", "1.4.1.2.3.999", "x.y.z"} {
		if _, ok := addressFromKey(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, p, ok := prefixFromMask("10.1.0.2", "255.255.255.252"); !ok || p.Masked().String() != "10.1.0.0/30" {
		t.Errorf("mask: %v %v", p, ok)
	}
	if _, _, ok := prefixFromMask("10.1.0.2", "255.0.255.0"); ok {
		t.Error("accepted a broken mask")
	}
	if worthKeeping(netip.MustParseAddr("127.0.0.1")) || worthKeeping(netip.MustParseAddr("169.254.1.1")) || !worthKeeping(netip.MustParseAddr("10.0.0.1")) {
		t.Error("worthKeeping")
	}
	if CSVSafe("=cmd()") != "'=cmd()" || CSVSafe("host") != "host" {
		t.Error("CSVSafe")
	}
}

func strs(ps []netip.Prefix) string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.String())
	}
	return strings.Join(out, " ")
}

func TestFreeBlocksFromASlash24(t *testing.T) {
	p := netip.MustParsePrefix("192.0.2.0/24")
	if got := strs(FreeBlocks(p, nil, nil)); got != "192.0.2.0/24" {
		t.Errorf("empty: %s", got)
	}
	// One address taken at .1: everything else, in the fewest pieces.
	got := FreeBlocks(p, addrs("192.0.2.1"), nil)
	if s := strs(got); s != "192.0.2.0/32 192.0.2.2/31 192.0.2.4/30 192.0.2.8/29 192.0.2.16/28 192.0.2.32/27 192.0.2.64/26 192.0.2.128/25" {
		t.Errorf("one taken: %s", s)
	}
	levels := Levels(p, got)
	want := map[int]string{25: "1", 26: "3", 27: "7", 28: "15", 29: "31", 30: "63", 31: "127", 32: "253"}
	if len(levels) != 8 {
		t.Fatalf("levels: %+v", levels)
	}
	for _, l := range levels {
		if l.Count != want[l.Prefix] {
			t.Errorf("/%d: %s, want %s", l.Prefix, l.Count, want[l.Prefix])
		}
	}
	// The /32 row never offers the network or broadcast address.
	singles := BlocksAt(p, got, 32, 1000)
	if len(singles) != 253 || singles[0] != "192.0.2.2/32" || singles[252] != "192.0.2.254/32" {
		t.Errorf("singles: %d %v %v", len(singles), singles[0], singles[len(singles)-1])
	}
	// Blocks of a size are real, aligned subnets.
	if got := BlocksAt(p, got, 26, 10); strings.Join(got, " ") != "192.0.2.64/26 192.0.2.128/26 192.0.2.192/26" {
		t.Errorf("/26: %v", got)
	}
	// A smaller subnet takes its whole block.
	got = FreeBlocks(p, nil, []netip.Prefix{netip.MustParsePrefix("192.0.2.64/26")})
	if s := strs(got); s != "192.0.2.0/26 192.0.2.128/25" {
		t.Errorf("around a child: %s", s)
	}
	if l := Levels(p, got); l[0].Count != "1" || l[1].Count != "3" {
		t.Errorf("around a child: %+v", l)
	}
	if got := FreeBlocks(netip.MustParsePrefix("192.0.2.0/30"), addrs("192.0.2.1", "192.0.2.2"), nil); strs(got) != "192.0.2.0/32 192.0.2.3/32" {
		t.Errorf("/30: %s", strs(got))
	}
	// Nothing left at all.
	if got := FreeBlocks(p, nil, []netip.Prefix{netip.MustParsePrefix("192.0.2.0/25"), netip.MustParsePrefix("192.0.2.128/25")}); len(got) != 0 {
		t.Errorf("full: %s", strs(got))
	}
	if got := BlocksAt(p, FreeBlocks(p, addrs("192.0.2.1"), nil), 32, 3); len(got) != 3 {
		t.Errorf("limit: %v", got)
	}
}

func TestFreeBlocksIPv6(t *testing.T) {
	p := netip.MustParsePrefix("2001:db8::/48")
	got := FreeBlocks(p, nil, []netip.Prefix{netip.MustParsePrefix("2001:db8::/64")})
	if len(got) != 16 || got[len(got)-1].String() != "2001:db8:0:8000::/49" {
		t.Errorf("%s", strs(got))
	}
	levels := Levels(p, got)
	if levels[0].Prefix != 49 || levels[0].Count != "1" || levels[len(levels)-1].Prefix != 128 {
		t.Errorf("%+v", levels[0])
	}
	whole := FreeBlocks(netip.MustParsePrefix("::/0"), nil, nil)
	if strs(whole) != "::/0" {
		t.Errorf("whole: %s", strs(whole))
	}
}

func TestReadingPortDescriptions(t *testing.T) {
	for text, want := range map[string]string{
		"Cust: Skrapar [1312] {internet 1G}":   "Skrapar",
		"Cust:TS-Fibank-6400089":               "TS-Fibank-6400089",
		"Cust: Raiffeisen TS [1G]{data} ~987~": "Raiffeisen TS",
		"Customer - Acme Ltd":                  "Acme Ltd",
		"Cust: Ambasada Japoneze TS":           "Ambasada Japoneze TS",
		"Tibo-ptp-BGP":                         "",
		"Custom uplink":                        "",
		"":                                     "",
	} {
		if got := ClientFromDescription(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	for name, want := range map[string]int{
		"irb.3104": 3104, "vlan120": 120, "BD710": 710, "ae10.712": 712, "vlan377-ISANET-PPPOE": 377, "vlan1100-PPPOE": 1100, "Vlanif20": 20,
		"xe-5/0/3.0": 0, "ether1": 0, "sfp-sfpplus1": 0, "mgmt": 0, "irb.9999": 0,
	} {
		if got := VLANFromPort(name); got != want {
			t.Errorf("%q: %d, want %d", name, got, want)
		}
	}
}
