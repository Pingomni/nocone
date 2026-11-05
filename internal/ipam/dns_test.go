package ipam

import (
	"context"
	"errors"
	"net"
	"testing"
)

type fakeDNS struct {
	ptr  map[string][]string
	ips  map[string][]string
	fail error
}

func (f fakeDNS) LookupAddr(_ context.Context, addr string) ([]string, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	if names, ok := f.ptr[addr]; ok {
		return names, nil
	}
	return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
}

func (f fakeDNS) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	list, ok := f.ips[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
	}
	out := []net.IPAddr{}
	for _, ip := range list {
		out = append(out, net.IPAddr{IP: net.ParseIP(ip)})
	}
	return out, nil
}

func (f fakeDNS) LookupCNAME(_ context.Context, host string) (string, error) {
	if host == "www.example.com" {
		return "example.com.", nil
	}
	return host + ".", nil
}

func (f fakeDNS) LookupMX(context.Context, string) ([]*net.MX, error) {
	return []*net.MX{{Host: "b.mail.", Pref: 20}, {Host: "a.mail.", Pref: 10}}, nil
}

func (f fakeDNS) LookupNS(context.Context, string) ([]*net.NS, error) {
	return []*net.NS{{Host: "ns1.example.com."}}, nil
}

func (f fakeDNS) LookupTXT(context.Context, string) ([]string, error) {
	return []string{"v=spf1 -all"}, nil
}

func TestLookupAnAddress(t *testing.T) {
	dns := fakeDNS{
		ptr: map[string][]string{"192.0.2.1": {"good.example."}, "192.0.2.2": {"wrong.example."}, "192.0.2.3": {"gone.example."}},
		ips: map[string][]string{"good.example": {"192.0.2.1", "2001:db8::1"}, "wrong.example": {"192.0.2.99"}},
	}
	for ip, want := range map[string]string{"192.0.2.1": "match", "192.0.2.2": "mismatch", "192.0.2.3": "no_forward", "192.0.2.4": "none"} {
		got, err := Lookup(context.Background(), dns, ip, "")
		if err != nil || got.Kind != "address" || got.Status != want || got.Error != "" {
			t.Errorf("%s: %+v %v, want %s", ip, got, err, want)
		}
	}
	got, _ := Lookup(context.Background(), dns, " 192.0.2.1 ", "")
	if len(got.Names) != 1 || got.Names[0].Name != "good.example" || !got.Names[0].Matches || len(got.Names[0].Addresses) != 2 {
		t.Errorf("names: %+v", got.Names)
	}
	// No answer isn't the same as no record.
	got, _ = Lookup(context.Background(), fakeDNS{fail: &net.DNSError{Err: "timeout", IsTimeout: true}}, "192.0.2.1", "")
	if got.Error != "The DNS server didn't answer in time." || got.Status != "" {
		t.Errorf("timeout: %+v", got)
	}
	got, _ = Lookup(context.Background(), fakeDNS{fail: errors.New("boom")}, "192.0.2.1", "")
	if got.Error == "" {
		t.Errorf("failure: %+v", got)
	}
}

func TestLookupAName(t *testing.T) {
	dns := fakeDNS{ips: map[string][]string{"www.example.com": {"192.0.2.9", "2001:db8::9"}}}
	got, err := Lookup(context.Background(), dns, "www.example.com", "")
	if err != nil || got.Kind != "name" || got.Error != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if len(got.A) != 1 || got.A[0] != "192.0.2.9" || len(got.AAAA) != 1 || got.CNAME != "example.com" || got.MX[0].Host != "a.mail" || got.NS[0] != "ns1.example.com" || got.TXT[0] != "v=spf1 -all" {
		t.Errorf("records: %+v", got)
	}
	for _, bad := range []string{"", "not a name", "-bad-.example", "a;b.example", "$(id).example"} {
		if _, err := Lookup(context.Background(), dns, bad, ""); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestChoosingADNSServer(t *testing.T) {
	for _, good := range []string{"", "8.8.8.8", "2001:4860:4860::8888", "ns1.example.com", "10.10.10.53"} {
		if _, err := ResolverFor(good); err != nil {
			t.Errorf("refused %q: %v", good, err)
		}
	}
	for _, bad := range []string{"169.254.169.254", "0.0.0.0", "224.0.0.1", "a b", "http://x", "1.1.1.1:53"} {
		if _, err := ResolverFor(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
