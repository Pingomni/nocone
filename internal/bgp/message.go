// Package bgp is a small BGP-4 speaker that does one thing: announce and withdraw host routes to
// a router, marked with communities, so the router drops traffic to an address under attack
// (remotely triggered blackholing, RFC 5635 and RFC 7999). It connects out to the router, never
// accepts a connection, and ignores every route the router sends it.
package bgp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// Message types (RFC 4271).
const (
	typeOpen         = 1
	typeUpdate       = 2
	typeNotification = 3
	typeKeepalive    = 4
)

const (
	headerLen  = 19
	maxMessage = 4096
	asTrans    = 23456

	capMultiprotocol = 1
	capFourOctetAS   = 65

	afiIPv4, afiIPv6 = 1, 2
	safiUnicast      = 1

	attrOrigin      = 1
	attrASPath      = 2
	attrNextHop     = 3
	attrLocalPref   = 5
	attrCommunities = 8
	attrMPReach     = 14
	attrMPUnreach   = 15

	flagTransitive = 0x40
	flagOptional   = 0x80
)

var errMalformed = errors.New("malformed BGP message")

func message(kind byte, body []byte) []byte {
	out := make([]byte, headerLen, headerLen+len(body))
	for i := range 16 {
		out[i] = 0xff
	}
	binary.BigEndian.PutUint16(out[16:], uint16(headerLen+len(body)))
	out[18] = kind
	return append(out, body...)
}

// openMessage says who we are and that we carry IPv4 and IPv6 unicast with four-octet AS numbers.
func openMessage(localAS uint32, holdSeconds uint16, routerID netip.Addr) []byte {
	as := uint16(asTrans)
	if localAS <= 0xffff {
		as = uint16(localAS)
	}
	caps := []byte{
		capMultiprotocol, 4, 0, afiIPv4, 0, safiUnicast,
		capMultiprotocol, 4, 0, afiIPv6, 0, safiUnicast,
		capFourOctetAS, 4, 0, 0, 0, 0,
	}
	binary.BigEndian.PutUint32(caps[len(caps)-4:], localAS)
	body := []byte{4, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(body[1:], as)
	binary.BigEndian.PutUint16(body[3:], holdSeconds)
	id := routerID.As4()
	body = append(body, id[:]...)
	// One optional parameter of type 2 (capabilities) holding them all.
	body = append(body, byte(len(caps)+2), 2, byte(len(caps)))
	body = append(body, caps...)
	return message(typeOpen, body)
}

// peerOpen is what the router said about itself.
type peerOpen struct {
	as        uint32
	hold      uint16
	fourOctet bool
	ipv6      bool
}

func parseOpen(body []byte) (peerOpen, error) {
	var p peerOpen
	if len(body) < 10 || body[0] != 4 {
		return p, errMalformed
	}
	p.as = uint32(binary.BigEndian.Uint16(body[1:]))
	p.hold = binary.BigEndian.Uint16(body[3:])
	params := body[10:]
	if int(body[9]) != len(params) {
		return p, errMalformed
	}
	for len(params) >= 2 {
		kind, length := params[0], int(params[1])
		if len(params) < 2+length {
			return p, errMalformed
		}
		value := params[2 : 2+length]
		params = params[2+length:]
		if kind != 2 {
			continue
		}
		for len(value) >= 2 {
			code, n := value[0], int(value[1])
			if len(value) < 2+n {
				return p, errMalformed
			}
			c := value[2 : 2+n]
			value = value[2+n:]
			switch {
			case code == capFourOctetAS && n == 4:
				p.fourOctet = true
				p.as = binary.BigEndian.Uint32(c)
			case code == capMultiprotocol && n == 4 && binary.BigEndian.Uint16(c) == afiIPv6 && c[3] == safiUnicast:
				p.ipv6 = true
			}
		}
	}
	return p, nil
}

func attribute(flags, code byte, value []byte) []byte {
	if len(value) > 255 {
		out := []byte{flags | 0x10, code, 0, 0}
		binary.BigEndian.PutUint16(out[2:], uint16(len(value)))
		return append(out, value...)
	}
	return append([]byte{flags, code, byte(len(value))}, value...)
}

func nlri(p netip.Prefix) []byte {
	bytes := (p.Bits() + 7) / 8
	raw := p.Addr().AsSlice()
	return append([]byte{byte(p.Bits())}, raw[:bytes]...)
}

// Community is a standard BGP community, written as 65535:666.
type Community uint32

// Blackhole is the well-known community that asks for traffic to be dropped (RFC 7999).
const Blackhole Community = 0xFFFF029A

func (c Community) String() string { return fmt.Sprintf("%d:%d", uint32(c)>>16, uint32(c)&0xffff) }

// ParseCommunities reads communities separated by spaces or commas, each as two numbers up to 65535.
func ParseCommunities(text string) ([]Community, error) {
	var out []Community
	for _, field := range strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == ',' }) {
		high, low, ok := strings.Cut(field, ":")
		a, errA := strconv.ParseUint(high, 10, 16)
		b, errB := strconv.ParseUint(low, 10, 16)
		if !ok || errA != nil || errB != nil {
			return nil, fmt.Errorf("%q isn't a community such as 65535:666", field)
		}
		out = append(out, Community(a<<16|b))
	}
	if len(out) > 16 {
		return nil, errors.New("use at most 16 communities")
	}
	return out, nil
}

// session facts an UPDATE depends on.
type updateContext struct {
	localAS   uint32
	internal  bool // the router is in our own AS
	fourOctet bool
	nextHop4  netip.Addr
	nextHop6  netip.Addr
	community []Community
}

func (c updateContext) pathAttributes(v6 netip.Prefix, announceV6 bool) []byte {
	out := attribute(flagTransitive, attrOrigin, []byte{0}) // IGP
	var path []byte
	if !c.internal {
		// One sequence holding our own AS. Without the four-octet capability an AS that doesn't fit
		// two octets is written as AS_TRANS.
		if c.fourOctet {
			path = []byte{2, 1, 0, 0, 0, 0}
			binary.BigEndian.PutUint32(path[2:], c.localAS)
		} else {
			as := uint16(asTrans)
			if c.localAS <= 0xffff {
				as = uint16(c.localAS)
			}
			path = []byte{2, 1, 0, 0}
			binary.BigEndian.PutUint16(path[2:], as)
		}
	}
	out = append(out, attribute(flagTransitive, attrASPath, path)...)
	if !announceV6 {
		hop := c.nextHop4.As4()
		out = append(out, attribute(flagTransitive, attrNextHop, hop[:])...)
	}
	if c.internal {
		out = append(out, attribute(flagTransitive, attrLocalPref, []byte{0, 0, 0, 200})...)
	}
	if len(c.community) > 0 {
		value := make([]byte, 0, 4*len(c.community))
		for _, community := range c.community {
			value = binary.BigEndian.AppendUint32(value, uint32(community))
		}
		out = append(out, attribute(flagOptional|flagTransitive, attrCommunities, value)...)
	}
	if announceV6 {
		hop := c.nextHop6.As16()
		value := []byte{0, afiIPv6, safiUnicast, 16}
		value = append(value, hop[:]...)
		value = append(value, 0) // reserved
		value = append(value, nlri(v6)...)
		out = append(out, attribute(flagOptional, attrMPReach, value)...)
	}
	return out
}

func update(withdrawn, attributes, reach []byte) []byte {
	body := make([]byte, 2, 4+len(withdrawn)+len(attributes)+len(reach))
	binary.BigEndian.PutUint16(body, uint16(len(withdrawn)))
	body = append(body, withdrawn...)
	body = binary.BigEndian.AppendUint16(body, uint16(len(attributes)))
	body = append(body, attributes...)
	return message(typeUpdate, append(body, reach...))
}

// announce builds the UPDATE that advertises one prefix.
func (c updateContext) announce(p netip.Prefix) []byte {
	if p.Addr().Is4() {
		return update(nil, c.pathAttributes(netip.Prefix{}, false), nlri(p))
	}
	return update(nil, c.pathAttributes(p, true), nil)
}

// withdraw builds the UPDATE that takes one prefix back.
func withdraw(p netip.Prefix) []byte {
	if p.Addr().Is4() {
		return update(nlri(p), nil, nil)
	}
	value := append([]byte{0, afiIPv6, safiUnicast}, nlri(p)...)
	return update(nil, attribute(flagOptional, attrMPUnreach, value), nil)
}

// notificationText says what a NOTIFICATION from the router means, in words.
func notificationText(body []byte) string {
	if len(body) < 2 {
		return "the router closed the session"
	}
	code, sub := body[0], body[1]
	switch {
	case code == 2 && sub == 2:
		return "the router expects a different AS number from us"
	case code == 2 && sub == 3:
		return "the router rejects our router ID"
	case code == 2 && sub == 5:
		return "the router wants authentication this session doesn't have"
	case code == 2:
		return "the router rejected how the session was opened (code 2, subcode " + strconv.Itoa(int(sub)) + ")"
	case code == 4:
		return "the router heard nothing from us in time"
	case code == 6 && sub == 2:
		return "the session was shut down on the router"
	case code == 6 && sub == 5:
		return "the router refused the connection: it has no such neighbour configured"
	case code == 6 && sub == 7:
		return "the router is already connected to this neighbour address"
	case code == 6:
		return "the router ended the session (cease, subcode " + strconv.Itoa(int(sub)) + ")"
	}
	return fmt.Sprintf("the router reported an error (code %d, subcode %d)", code, sub)
}
