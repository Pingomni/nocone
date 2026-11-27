// Package snmp is a small client over gosnmp: credentials, gets and table walks.
package snmp

import (
	"context"
	"errors"
	"fmt"
	"github.com/Pingomni/nocone/internal/netguard"
	"math/big"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Credentials holds what is needed to talk to a device. It is encrypted at rest.
type Credentials struct {
	Version   string `json:"version"` // "1", "2c" or "3"
	Community string `json:"community,omitempty"`
	Username  string `json:"username,omitempty"`
	AuthProto string `json:"auth_proto,omitempty"` // SHA256, SHA512, SHA or MD5
	AuthPass  string `json:"auth_pass,omitempty"`
	PrivProto string `json:"priv_proto,omitempty"` // AES, AES256 or empty for no privacy
	PrivPass  string `json:"priv_pass,omitempty"`
}

var authProtos = map[string]gosnmp.SnmpV3AuthProtocol{
	"SHA256": gosnmp.SHA256, "SHA512": gosnmp.SHA512, "SHA": gosnmp.SHA, "MD5": gosnmp.MD5,
}

var privProtos = map[string]gosnmp.SnmpV3PrivProtocol{
	"AES": gosnmp.AES, "AES256": gosnmp.AES256,
}

// VersionNone marks a host that's only pinged, for equipment without SNMP.
const VersionNone = "none"

// Validate reports the first problem with the credentials, in words fit for a form.
func (c Credentials) Validate() error {
	switch c.Version {
	case VersionNone:
		// A ping-only device may still send traps, checked against a community or a v3 user.
		if c.Username != "" {
			return Credentials{Version: "3", Username: c.Username, AuthProto: c.AuthProto, AuthPass: c.AuthPass, PrivProto: c.PrivProto, PrivPass: c.PrivPass}.Validate()
		}
	case "1", "2c":
		if c.Community == "" {
			return errors.New("community is required for SNMP v" + c.Version)
		}
	case "3":
		if c.Username == "" {
			return errors.New("username is required for SNMP v3")
		}
		if _, ok := authProtos[c.AuthProto]; !ok {
			return errors.New("choose an SNMP v3 authentication protocol")
		}
		if len(c.AuthPass) < 8 {
			return errors.New("SNMP v3 authentication password must be at least 8 characters")
		}
		if c.PrivProto != "" {
			if _, ok := privProtos[c.PrivProto]; !ok {
				return errors.New("choose an SNMP v3 privacy protocol")
			}
			if len(c.PrivPass) < 8 {
				return errors.New("SNMP v3 privacy password must be at least 8 characters")
			}
		}
	default:
		return errors.New("SNMP version must be 1, 2c or 3, or none for ping only")
	}
	return nil
}

// Var is one returned value.
type Var struct {
	OID   string
	Type  gosnmp.Asn1BER
	Value any
}

// Exists reports whether the agent actually returned data for the OID.
func (v Var) Exists() bool {
	return v.Type != gosnmp.NoSuchObject && v.Type != gosnmp.NoSuchInstance && v.Type != gosnmp.EndOfMibView && v.Type != gosnmp.Null
}

// String returns a textual value, or "" for other types.
func (v Var) String() string {
	switch val := v.Value.(type) {
	case []byte:
		return strings.ToValidUTF8(string(val), "")
	case string:
		return val
	}
	return ""
}

// Uint64 returns a numeric value, handling 32-bit and 64-bit counters alike.
func (v Var) Uint64() uint64 {
	if !v.Exists() || v.Value == nil {
		return 0
	}
	if _, isBytes := v.Value.([]byte); isBytes {
		return 0
	}
	n := gosnmp.ToBigInt(v.Value)
	if n.Sign() < 0 {
		return 0
	}
	return new(big.Int).Set(n).Uint64()
}

// Client is a connection to one device. It is not safe for concurrent use.
type Client struct {
	g       *gosnmp.GoSNMP
	useBulk bool
}

// Options controls request behaviour.
type Options struct {
	Timeout time.Duration
	Retries int
	// MaxRepetitions is the bulk request size to start from; 0 means the default. Poor agents
	// time out on large requests, so Walk lowers this and the caller can remember the result.
	MaxRepetitions uint32
	// NoBulk starts with single-step walks, for an agent already known to mishandle bulk requests.
	NoBulk bool
}

// Dial prepares a client and opens its socket. SNMP over UDP sends nothing until the first request.
func Dial(ctx context.Context, host string, port int, creds Credentials, opts Options) (*Client, error) {
	if err := creds.Validate(); err != nil {
		return nil, err
	}
	// A tenant can't point a device at this server's own services or the provider's network.
	target, err := netguard.Target(ctx, host)
	if err != nil {
		return nil, err
	}
	g := &gosnmp.GoSNMP{
		Target:         target,
		Port:           uint16(port),
		Context:        ctx,
		Timeout:        opts.Timeout,
		Retries:        opts.Retries,
		MaxOids:        gosnmp.MaxOids,
		MaxRepetitions: DefaultMaxRepetitions,
		AppOpts:        map[string]any{"c": true}, // tolerate agents returning out-of-order OIDs
	}
	if opts.MaxRepetitions > 0 {
		g.MaxRepetitions = opts.MaxRepetitions
	}
	switch creds.Version {
	case "1":
		g.Version = gosnmp.Version1
		g.Community = creds.Community
	case "2c":
		g.Version = gosnmp.Version2c
		g.Community = creds.Community
	case "3":
		g.Version = gosnmp.Version3
		g.SecurityModel = gosnmp.UserSecurityModel
		usm, flags := creds.USM()
		g.MsgFlags = flags
		g.SecurityParameters = usm
	}
	if err := g.Connect(); err != nil {
		return nil, fmt.Errorf("open connection: %w", err)
	}
	return &Client{g: g, useBulk: creds.Version != "1" && !opts.NoBulk}, nil
}

// TrapUser says whether SNMPv3 traps from the device are checked against these credentials'
// user: a v3 device's own, or one given to a ping-only device for its traps.
func (c Credentials) TrapUser() bool {
	return c.Username != "" && (c.Version == "3" || c.Version == VersionNone)
}

// USM returns SNMPv3 security settings for these credentials.
func (c Credentials) USM() (*gosnmp.UsmSecurityParameters, gosnmp.SnmpV3MsgFlags) {
	flags := gosnmp.AuthNoPriv
	usm := &gosnmp.UsmSecurityParameters{
		UserName:                 c.Username,
		AuthenticationProtocol:   authProtos[c.AuthProto],
		AuthenticationPassphrase: c.AuthPass,
	}
	if c.PrivProto != "" {
		flags = gosnmp.AuthPriv
		usm.PrivacyProtocol = privProtos[c.PrivProto]
		usm.PrivacyPassphrase = c.PrivPass
	}
	return usm, flags
}

// Close releases the socket.
func (c *Client) Close() error { return c.g.Conn.Close() }

// DefaultMaxRepetitions is the bulk size used until an agent shows it can't cope.
const DefaultMaxRepetitions = 25

const minMaxRepetitions = 5

// Tuning returns the settings this client ended up with, so the next poll can start from them.
func (c *Client) Tuning() (maxRepetitions uint32, noBulk bool) {
	return c.g.MaxRepetitions, !c.useBulk
}

// walkAdaptive halves the bulk size when an agent fails on large requests and finally falls
// back to single-step walks, which even poor agents answer.
func (c *Client) walkAdaptive(oid string) ([]gosnmp.SnmpPDU, error) {
	for c.useBulk {
		res, err := c.g.BulkWalkAll(oid)
		if err == nil {
			return res, nil
		}
		if c.g.MaxRepetitions > minMaxRepetitions {
			c.g.MaxRepetitions = max(c.g.MaxRepetitions/2, minMaxRepetitions)
			continue
		}
		c.useBulk = false
	}
	return c.g.WalkAll(oid)
}

// Get fetches scalar OIDs and returns them keyed by OID.
func (c *Client) Get(oids ...string) (map[string]Var, error) {
	res, err := c.g.Get(oids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Var, len(res.Variables))
	for _, v := range res.Variables {
		out[strings.TrimPrefix(v.Name, ".")] = Var{OID: strings.TrimPrefix(v.Name, "."), Type: v.Type, Value: v.Value}
	}
	return out, nil
}

// Walk reads a table column or subtree. An agent that doesn't have it returns no rows, not an error.
func (c *Client) Walk(oid string) ([]Var, error) {
	res, err := c.walkAdaptive(oid)
	if err != nil {
		return nil, err
	}
	out := make([]Var, 0, len(res))
	for _, v := range res {
		item := Var{OID: strings.TrimPrefix(v.Name, "."), Type: v.Type, Value: v.Value}
		if item.Exists() {
			out = append(out, item)
		}
	}
	return out, nil
}
