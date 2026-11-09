// Package netguard keeps connections that tenants aim (notification channels, service checks)
// away from the server's own services. The checks run at connect time, after DNS, so a name that
// resolves to a loopback address, or a redirect to one, is refused as well as a literal address.
package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"
)

// ErrBlocked is returned for a destination that tenants may not reach from this server.
var ErrBlocked = errors.New("that address belongs to this server's own network and can't be used")

// override lets tests decide whether loopback is allowed, whatever the environment says.
var override *bool

// SetAllowLoopback is for tests that need to check the guard itself.
func SetAllowLoopback(allow bool) func() {
	prev := override
	override = &allow
	return func() { override = prev }
}

func allowLoopback() bool {
	if override != nil {
		return *override
	}
	// Tests talk to servers they start on 127.0.0.1; a development server may run its device
	// simulator there too.
	return os.Getenv("NOCONE_OUTBOUND_ALLOW_LOOPBACK") == "true" || testing.Testing()
}

// blockPrivate is set on hosted installations, where private addresses are the provider's own
// network rather than the customer's.
func blockPrivate() bool { return os.Getenv("NOCONE_OUTBOUND_BLOCK_PRIVATE") == "true" }

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Check reports whether a tenant may reach an address.
func Check(addr netip.Addr) error {
	addr = addr.Unmap()
	switch {
	case !addr.IsValid(), addr.IsUnspecified(), addr.IsMulticast(), addr.IsLinkLocalUnicast(),
		addr.IsLinkLocalMulticast(), addr.IsInterfaceLocalMulticast():
		// Link-local covers 169.254.169.254, the metadata service of most clouds.
		return ErrBlocked
	case addr.IsLoopback():
		if !allowLoopback() {
			return ErrBlocked
		}
	case addr.IsPrivate(), cgnat.Contains(addr):
		if blockPrivate() {
			return ErrBlocked
		}
	}
	return nil
}

// CheckHost checks a literal address now, so a form can say so at once. Names are checked when
// they are dialled.
func CheckHost(host string) error {
	if addr, err := netip.ParseAddr(host); err == nil {
		return Check(addr)
	}
	if host == "localhost" || len(host) > 10 && host[len(host)-10:] == ".localhost" {
		return Check(netip.MustParseAddr("127.0.0.1"))
	}
	return nil
}

func control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	return Check(addr)
}

// Dialer returns a dialer that refuses blocked addresses.
func Dialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second, Control: control}
}

// DialContext dials through the guard.
func DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return Dialer(10*time.Second).DialContext(ctx, network, address)
}

// TLSDialer returns a TLS dialer that refuses blocked addresses.
func TLSDialer(cfg *tls.Config) *tls.Dialer {
	return &tls.Dialer{NetDialer: Dialer(10 * time.Second), Config: cfg}
}

// HTTPClient returns a client whose every connection, including after a redirect, goes through
// the guard. It ignores proxy settings, which would otherwise make the proxy dial the address.
func HTTPClient(timeout time.Duration, followRedirects bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = Dialer(10 * time.Second).DialContext
	client := &http.Client{Timeout: timeout, Transport: transport}
	if !followRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return client
}

// Device paths (polling, discovery, subnet scans, gNMI, traceroute) dial what a tenant typed.
// They carry the tenant in the context, and are held to the same rules as channels and checks,
// unless the platform administrator has let that tenant reach internal addresses (the operator's
// own tenant, which monitors this server and its network). A context without a tenant, such as a
// remote collector's own polling, isn't checked.

type tenantKey struct{}

// ForTenant marks the work done with ctx as done for a tenant.
func ForTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantKey{}, tenantID)
}

// InternalLookup reports whether a tenant may reach internal addresses.
type InternalLookup func(ctx context.Context, tenantID string) (bool, error)

var (
	lookupMu  sync.RWMutex
	lookup    InternalLookup
	cache     = map[string]cached{}
	cacheTime = 30 * time.Second
)

type cached struct {
	internal bool
	at       time.Time
}

// SetInternalLookup installs the function that reads a tenant's setting. Without one, every
// tenant is held to the rules.
func SetInternalLookup(f InternalLookup) {
	lookupMu.Lock()
	defer lookupMu.Unlock()
	lookup, cache = f, map[string]cached{}
}

// Forget drops a tenant's cached setting after it changes.
func Forget(tenantID string) {
	lookupMu.Lock()
	defer lookupMu.Unlock()
	delete(cache, tenantID)
}

func internal(ctx context.Context, tenantID string) (bool, error) {
	lookupMu.RLock()
	c, ok := cache[tenantID]
	f := lookup
	lookupMu.RUnlock()
	if ok && time.Since(c.at) < cacheTime {
		return c.internal, nil
	}
	if f == nil {
		return false, nil
	}
	allowed, err := f(ctx, tenantID)
	if err != nil {
		return false, err
	}
	lookupMu.Lock()
	cache[tenantID] = cached{allowed, time.Now()}
	lookupMu.Unlock()
	return allowed, nil
}

// Target checks a host a tenant wants reached, and returns the address to dial: the checked IP
// for a name, so that a second lookup can't answer differently. Without a tenant in ctx, or for a
// tenant allowed internal addresses, the host comes back as it is.
func Target(ctx context.Context, host string) (string, error) {
	tenantID, _ := ctx.Value(tenantKey{}).(string)
	if tenantID == "" {
		return host, nil
	}
	allowed, err := internal(ctx, tenantID)
	if err != nil {
		return "", err
	}
	if allowed {
		return host, nil
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return host, Check(addr)
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return "", err
	}
	for _, addr := range addrs {
		if err := Check(addr); err != nil {
			return "", err
		}
	}
	if len(addrs) == 0 {
		return "", errors.New("no address for " + host)
	}
	return addrs[0].Unmap().String(), nil
}

// TargetDialer dials a tenant's target through Target, for clients that take a dial function.
func TargetDialer(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ip, err := Target(ctx, host)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, network, net.JoinHostPort(ip, port))
}
