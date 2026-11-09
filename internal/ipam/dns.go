package ipam

import (
	"context"
	"errors"
	"github.com/Pingomni/nocone/internal/netguard"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

const (
	dnsTimeout     = 4 * time.Second
	dnsWorkers     = 16
	dnsRecheck     = 24 * time.Hour
	dnsBatch       = 500
	maxHostnameLen = 253
)

var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9_-]{0,62}[A-Za-z0-9_])?(\.[A-Za-z0-9_]([A-Za-z0-9_-]{0,62}[A-Za-z0-9_])?)*\.?$`)

// Resolver is the part of a DNS client that lookups use. *net.Resolver is one.
type Resolver interface {
	LookupAddr(ctx context.Context, addr string) ([]string, error)
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
	LookupCNAME(ctx context.Context, host string) (string, error)
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupNS(ctx context.Context, name string) ([]*net.NS, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// ResolverFor asks one DNS server, or the server's own resolver when server is empty.
func ResolverFor(server string) (Resolver, error) {
	server = strings.TrimSpace(server)
	if server == "" {
		return net.DefaultResolver, nil
	}
	if addr, err := netip.ParseAddr(server); err == nil {
		if addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
			return nil, auth.FormError("That isn't an address a DNS server can have.")
		}
	} else if len(server) > maxHostnameLen || !hostnamePattern.MatchString(server) {
		return nil, auth.FormError("Enter the DNS server as an IP address or name.")
	}
	// The server is the tenant's choice, so it's held to the tenant's address policy.
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return netguard.TargetDialer(ctx, network, net.JoinHostPort(server, "53"))
	}}, nil
}

// ForwardName is a name found for an address, and where that name points back to.
type ForwardName struct {
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
	Matches   bool     `json:"matches"`
}

// MailServer is a domain's mail record.
type MailServer struct {
	Host       string `json:"host"`
	Preference uint16 `json:"preference"`
}

// LookupResult is what DNS says about an address or a name.
type LookupResult struct {
	Query  string        `json:"query"`
	Kind   string        `json:"kind"`
	Server string        `json:"server"`
	TookMs int64         `json:"took_ms"`
	Status string        `json:"status"`
	Names  []ForwardName `json:"names"`
	A      []string      `json:"a"`
	AAAA   []string      `json:"aaaa"`
	CNAME  string        `json:"cname"`
	MX     []MailServer  `json:"mx"`
	NS     []string      `json:"ns"`
	TXT    []string      `json:"txt"`
	// Error says why an answer couldn't be had, which isn't the same as there being no record.
	Error string `json:"error"`
}

// lookupFailure turns "no such record" into nothing, and anything else into a sentence.
func lookupFailure(err error) string {
	if err == nil {
		return ""
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		switch {
		case dnsErr.IsNotFound:
			return ""
		case dnsErr.IsTimeout:
			return "The DNS server didn't answer in time."
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "The DNS server didn't answer in time."
	}
	return "The DNS server couldn't answer."
}

func trimDot(name string) string { return strings.TrimSuffix(name, ".") }

// reverse finds an address's names, and checks each points back to it.
func reverse(ctx context.Context, r Resolver, addr netip.Addr) (names []ForwardName, status, failure string) {
	found, err := r.LookupAddr(ctx, addr.String())
	if failure = lookupFailure(err); failure != "" {
		return []ForwardName{}, "", failure
	}
	names = []ForwardName{}
	status = "none"
	for _, name := range found {
		name = trimDot(name)
		// This server's own resolver makes this name up for its gateway. It isn't in anyone's DNS.
		if strings.EqualFold(name, "_gateway") {
			continue
		}
		row := ForwardName{Name: name, Addresses: []string{}}
		ips, err := r.LookupIPAddr(ctx, name)
		if problem := lookupFailure(err); problem != "" {
			failure = problem
		}
		for _, ip := range ips {
			back, ok := netip.AddrFromSlice(ip.IP)
			if !ok {
				continue
			}
			back = back.Unmap()
			row.Addresses = append(row.Addresses, back.String())
			row.Matches = row.Matches || back == addr
		}
		slices.Sort(row.Addresses)
		names = append(names, row)
		switch {
		case row.Matches:
			status = "match"
		case len(row.Addresses) > 0 && status != "match":
			status = "mismatch"
		case status == "none":
			status = "no_forward"
		}
	}
	return names, status, failure
}

// Lookup asks DNS about an IP address or a name, as nslookup would.
func Lookup(ctx context.Context, r Resolver, query, server string) (LookupResult, error) {
	query = strings.TrimSpace(query)
	out := LookupResult{Query: query, Server: strings.TrimSpace(server), Names: []ForwardName{}, A: []string{}, AAAA: []string{}, MX: []MailServer{}, NS: []string{}, TXT: []string{}}
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	start := time.Now()
	if addr, err := netip.ParseAddr(query); err == nil {
		out.Kind = "address"
		out.Query = addr.Unmap().String()
		out.Names, out.Status, out.Error = reverse(ctx, r, addr.Unmap())
		out.TookMs = time.Since(start).Milliseconds()
		return out, nil
	}
	if len(query) == 0 || len(query) > maxHostnameLen || !hostnamePattern.MatchString(query) {
		return out, auth.FormError("Enter an IP address or a name, such as 192.0.2.1 or example.com.")
	}
	out.Kind = "name"
	var wg sync.WaitGroup
	var mu sync.Mutex
	note := func(err error) {
		if text := lookupFailure(err); text != "" {
			mu.Lock()
			out.Error = text
			mu.Unlock()
		}
	}
	run := func(step func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			step()
		}()
	}
	run(func() {
		ips, err := r.LookupIPAddr(ctx, query)
		note(err)
		for _, ip := range ips {
			back, ok := netip.AddrFromSlice(ip.IP)
			if !ok {
				continue
			}
			back = back.Unmap()
			mu.Lock()
			if back.Is4() {
				out.A = append(out.A, back.String())
			} else {
				out.AAAA = append(out.AAAA, back.String())
			}
			mu.Unlock()
		}
	})
	run(func() {
		name, err := r.LookupCNAME(ctx, query)
		note(err)
		if name = trimDot(name); name != "" && !strings.EqualFold(name, trimDot(query)) {
			mu.Lock()
			out.CNAME = name
			mu.Unlock()
		}
	})
	run(func() {
		list, err := r.LookupMX(ctx, query)
		note(err)
		mu.Lock()
		defer mu.Unlock()
		for _, m := range list {
			out.MX = append(out.MX, MailServer{Host: trimDot(m.Host), Preference: m.Pref})
		}
	})
	run(func() {
		list, err := r.LookupNS(ctx, query)
		note(err)
		mu.Lock()
		defer mu.Unlock()
		for _, n := range list {
			out.NS = append(out.NS, trimDot(n.Host))
		}
	})
	run(func() {
		list, err := r.LookupTXT(ctx, query)
		note(err)
		mu.Lock()
		out.TXT = append(out.TXT, list...)
		mu.Unlock()
	})
	wg.Wait()
	slices.Sort(out.A)
	slices.Sort(out.AAAA)
	slices.Sort(out.NS)
	slices.Sort(out.TXT)
	slices.SortFunc(out.MX, func(a, b MailServer) int { return int(a.Preference) - int(b.Preference) })
	out.TookMs = time.Since(start).Milliseconds()
	return out, nil
}

// CheckDNS looks up stored addresses and saves what it finds: one address, one subnet's, or, with
// neither, those not checked for a while. An answer that couldn't be had leaves what's saved alone.
func (s *Store) CheckDNS(ctx context.Context, tenantID, subnetID, addressID string, r Resolver, now time.Time) (int, error) {
	type row struct {
		id   string
		addr netip.Addr
	}
	var rows []row
	ctx = netguard.ForTenant(ctx, tenantID)
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		list, err := tx.Query(ctx, `SELECT id::text, host(address) FROM ipam_addresses
			WHERE ($1 = '' OR subnet_id = NULLIF($1, '')::uuid) AND ($2 = '' OR id = NULLIF($2, '')::uuid)
			  AND ($1 <> '' OR $2 <> '' OR dns_checked_at IS NULL OR dns_checked_at < $3)
			ORDER BY dns_checked_at NULLS FIRST LIMIT $4`, subnetID, addressID, now.Add(-dnsRecheck), maxAddresses)
		if err != nil {
			return err
		}
		rows, err = pgx.CollectRows(list, func(c pgx.CollectableRow) (row, error) {
			var x row
			var text string
			if err := c.Scan(&x.id, &text); err != nil {
				return x, err
			}
			x.addr, err = netip.ParseAddr(text)
			return x, err
		})
		return err
	})
	if err != nil {
		return 0, err
	}
	if addressID != "" && len(rows) == 0 {
		return 0, ErrNotFound
	}
	if subnetID == "" && addressID == "" && len(rows) > dnsBatch {
		rows = rows[:dnsBatch]
	}
	type answer struct {
		id, name, status string
	}
	jobs := make(chan row)
	var mu sync.Mutex
	answers := []answer{}
	var workers sync.WaitGroup
	for range dnsWorkers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for x := range jobs {
				one, cancel := context.WithTimeout(ctx, dnsTimeout)
				names, status, failure := reverse(one, r, x.addr)
				cancel()
				if failure != "" {
					continue
				}
				name := ""
				for _, n := range names {
					if name == "" || n.Matches {
						name = n.Name
					}
					if n.Matches {
						break
					}
				}
				mu.Lock()
				answers = append(answers, answer{x.id, name, status})
				mu.Unlock()
			}
		}()
	}
	for _, x := range rows {
		jobs <- x
	}
	close(jobs)
	workers.Wait()
	if len(answers) == 0 {
		return 0, nil
	}
	err = db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}
		for _, a := range answers {
			// A blank hostname takes the DNS name, but one someone typed stays.
			batch.Queue(`UPDATE ipam_addresses SET dns_name = $2, dns_status = $3, dns_checked_at = $4,
				hostname = CASE WHEN hostname = '' THEN $2 ELSE hostname END WHERE id = $1`, a.id, a.name, a.status, now)
		}
		return tx.SendBatch(ctx, batch).Close()
	})
	return len(answers), err
}
