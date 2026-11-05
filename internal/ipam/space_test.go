package ipam

import (
	"net/netip"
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
