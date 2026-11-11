package device

import (
	"net/netip"
	"testing"
)

func TestAddressLinksFindsPointToPointAndSharedNetworks(t *testing.T) {
	own := func(device, port, cidr string) ownedAddress {
		p := netip.MustParsePrefix(cidr)
		return ownedAddress{device: device, port: port, prefix: p.Masked(), addr: p.Addr()}
	}
	owned := []ownedAddress{
		own("a", "irb.601", "10.0.0.1/30"), own("b", "BD601", "10.0.0.2/30"),
		own("a", "xe-0/0/1.60", "10.0.1.1/30"), own("b", "Gi0/0/1", "10.0.1.2/30"),
		own("a", "irb.10", "10.10.10.1/24"), own("c", "mgmt", "10.10.10.9/24"),
		// The same address on two devices of one vendor is internal, and on a different subnet anyway.
		own("a", "em0.0", "192.168.5.1/24"), own("c", "ether9", "192.168.6.1/24"),
	}
	heard := []heardAddress{
		{device: "a", port: "irb.601", addr: netip.MustParseAddr("10.0.0.2")},
		{device: "a", port: "xe-0/0/1.60", addr: netip.MustParseAddr("10.0.1.2")},
		{device: "c", port: "mgmt", addr: netip.MustParseAddr("10.10.10.1")},
		{device: "c", port: "ether9", addr: netip.MustParseAddr("192.168.5.1")},
		{device: "a", port: "irb.601", addr: netip.MustParseAddr("10.0.0.1")}, // its own address
	}
	direct, shared := addressLinks(owned, heard)
	if len(direct) != 2 || direct[0].fromPort != "xe-0/0/1.60" {
		t.Fatalf("direct links = %+v, want two with the physical port first", direct)
	}
	if len(shared) != 1 || shared[0].from != "c" || shared[0].to != "a" || shared[0].prefix.String() != "10.10.10.0/24" {
		t.Fatalf("shared networks = %+v", shared)
	}
	if maskBits("255.255.255.252") != 30 || maskBits("192.0.0.0") != 2 || maskBits("") != -1 {
		t.Fatal("maskBits is wrong")
	}
}
