// Package ipam keeps track of IP address space: what's planned, beside what devices actually report.
package ipam

import (
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// ParsePrefix reads a subnet, accepting any address inside it, and returns its network form.
func ParsePrefix(text string) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(text))
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q isn't a subnet like 192.0.2.0/24", text)
	}
	return prefix.Masked(), nil
}

// hostBits is how many bits a subnet leaves for hosts.
func hostBits(p netip.Prefix) int { return p.Addr().BitLen() - p.Bits() }

// Capacity counts a subnet's usable addresses. An IPv4 subnet of /30 or larger loses its network and broadcast.
func Capacity(p netip.Prefix) *big.Int {
	total := new(big.Int).Lsh(big.NewInt(1), uint(hostBits(p)))
	if p.Addr().Is4() && p.Bits() <= 30 {
		total.Sub(total, big.NewInt(2))
	}
	return total
}

func toInt(a netip.Addr) *big.Int { return new(big.Int).SetBytes(a.AsSlice()) }

func toAddr(n *big.Int, v4 bool) netip.Addr {
	size := 16
	if v4 {
		size = 4
	}
	addr, _ := netip.AddrFromSlice(n.FillBytes(make([]byte, size)))
	return addr
}

// lastAddr is the highest address in a subnet.
func lastAddr(p netip.Prefix) netip.Addr {
	top := new(big.Int).Add(toInt(p.Addr()), new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(hostBits(p))), big.NewInt(1)))
	return toAddr(top, p.Addr().Is4())
}

// usableRange is the first and last address that can be given to a host.
func usableRange(p netip.Prefix) (netip.Addr, netip.Addr) {
	first, last := p.Addr(), lastAddr(p)
	if p.Addr().Is4() && p.Bits() <= 30 {
		return first.Next(), last.Prev()
	}
	return first, last
}

// Usable reports whether an address can be given to a host in this subnet.
func Usable(p netip.Prefix, a netip.Addr) bool {
	first, last := usableRange(p)
	return p.Contains(a) && a.Compare(first) >= 0 && a.Compare(last) <= 0
}

// FreeRange is a run of unused addresses.
type FreeRange struct {
	First string `json:"first"`
	Last  string `json:"last"`
	Count string `json:"count"`
}

const maxFreeRanges = 200

// FreeRanges finds the gaps between used addresses and any smaller subnets inside p. It reports at
// most maxFreeRanges, in order.
func FreeRanges(p netip.Prefix, used []netip.Addr, children []netip.Prefix) []FreeRange {
	type block struct{ from, to netip.Addr }
	blocks := make([]block, 0, len(used)+len(children))
	for _, a := range used {
		if p.Contains(a) {
			blocks = append(blocks, block{a, a})
		}
	}
	for _, c := range children {
		if p.Overlaps(c) && c.Bits() > p.Bits() {
			from, to := c.Masked().Addr(), lastAddr(c.Masked())
			blocks = append(blocks, block{from, to})
		}
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i].from.Less(blocks[j].from) })
	out := []FreeRange{}
	add := func(from, to netip.Addr) {
		if len(out) >= maxFreeRanges || to.Less(from) {
			return
		}
		count := new(big.Int).Add(new(big.Int).Sub(toInt(to), toInt(from)), big.NewInt(1))
		out = append(out, FreeRange{First: from.String(), Last: to.String(), Count: count.String()})
	}
	first, last := usableRange(p)
	cursor, done := first, false
	for _, b := range blocks {
		if done {
			break
		}
		if b.to.Less(cursor) {
			continue
		}
		if cursor.Less(b.from) {
			top := b.from.Prev()
			if last.Less(top) {
				top = last
			}
			add(cursor, top)
		}
		if !b.to.Less(last) {
			done = true
			break
		}
		cursor = b.to.Next()
	}
	if !done {
		add(cursor, last)
	}
	return out
}

// longestMatch picks the most specific subnet holding an address, from subnets sorted longest first.
func longestMatch[T any](a netip.Addr, subnets []T, prefix func(T) netip.Prefix) (T, bool) {
	for _, s := range subnets {
		if prefix(s).Contains(a) {
			return s, true
		}
	}
	var none T
	return none, false
}

// worthKeeping leaves out addresses that say nothing about a network's plan.
func worthKeeping(a netip.Addr) bool {
	return a.IsValid() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && !a.IsLinkLocalMulticast() && !a.IsMulticast() && !a.IsUnspecified()
}

// addressFromKey reads the address out of an IP-MIB row, such as 1.4.192.0.2.1 or 2.16 and 16 octets.
func addressFromKey(index string) (netip.Addr, bool) {
	parts := strings.Split(index, ".")
	if len(parts) < 3 {
		return netip.Addr{}, false
	}
	size, err := strconv.Atoi(parts[1])
	if err != nil || (parts[0] != "1" && parts[0] != "2") || len(parts) != size+2 || (size != 4 && size != 16) {
		return netip.Addr{}, false
	}
	raw := make([]byte, size)
	for i, part := range parts[2:] {
		n, err := strconv.ParseUint(part, 10, 8)
		if err != nil {
			return netip.Addr{}, false
		}
		raw[i] = byte(n)
	}
	addr, ok := netip.AddrFromSlice(raw)
	return addr, ok
}

// prefixFromMask joins an IPv4 address and its dotted netmask. It refuses anything not a real mask.
func prefixFromMask(address, mask string) (netip.Addr, netip.Prefix, bool) {
	addr, err := netip.ParseAddr(address)
	if err != nil || !addr.Is4() {
		return netip.Addr{}, netip.Prefix{}, false
	}
	ip := net.ParseIP(mask).To4()
	if ip == nil {
		return netip.Addr{}, netip.Prefix{}, false
	}
	ones, bits := net.IPMask(ip).Size()
	if bits == 0 {
		return netip.Addr{}, netip.Prefix{}, false
	}
	prefix, err := addr.Prefix(ones)
	return addr, prefix, err == nil
}

// CSVSafe stops a spreadsheet from running a cell as a formula.
func CSVSafe(text string) string {
	if text != "" && strings.ContainsAny(text[:1], "=+-@\t\r") {
		return "'" + text
	}
	return text
}
