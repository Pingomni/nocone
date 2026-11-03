package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	ber "github.com/go-asn1-ber/asn1-ber"
	"github.com/go-ldap/ldap/v3"
)

type directoryUser struct {
	dn, password, display string
}

// fakeDirectory is just enough of an LDAP server over TLS to exercise the client's real wire traffic.
type fakeDirectory struct {
	listener net.Listener
	caFile   string
	users    map[string][]directoryUser
	groups   map[string][]string // group DN to member DNs

	mu      sync.Mutex
	filters []string
	binds   []string
}

func startDirectory(t *testing.T) *fakeDirectory {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDirectory{listener: listener, caFile: caFile, users: map[string][]directoryUser{}, groups: map[string][]string{}}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go d.serve(conn)
		}
	}()
	t.Cleanup(func() { listener.Close() })
	return d
}

func ldapResult(id int64, tag ber.Tag, code int64) *ber.Packet {
	res := ber.Encode(ber.ClassApplication, ber.TypeConstructed, tag, nil, "")
	res.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagEnumerated, code, ""))
	res.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "", ""))
	res.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "", ""))
	return ldapMessage(id, res)
}

func ldapMessage(id int64, op *ber.Packet) *ber.Packet {
	msg := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "")
	msg.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagInteger, id, ""))
	msg.AppendChild(op)
	return msg
}

func ldapEntry(id int64, dn string, attrs map[string]string) *ber.Packet {
	entry := ber.Encode(ber.ClassApplication, ber.TypeConstructed, ber.Tag(ldap.ApplicationSearchResultEntry), nil, "")
	entry.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, dn, ""))
	list := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "")
	for name, value := range attrs {
		attr := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "")
		attr.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, name, ""))
		set := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSet, nil, "")
		set.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, value, ""))
		attr.AppendChild(set)
		list.AppendChild(attr)
	}
	entry.AppendChild(list)
	return ldapMessage(id, entry)
}

func (d *fakeDirectory) serve(conn net.Conn) {
	defer conn.Close()
	for {
		packet, err := ber.ReadPacket(conn)
		if err != nil {
			return
		}
		id := packet.Children[0].Value.(int64)
		op := packet.Children[1]
		var replies []*ber.Packet
		switch op.Tag {
		case ber.Tag(ldap.ApplicationBindRequest):
			replies = []*ber.Packet{ldapResult(id, ber.Tag(ldap.ApplicationBindResponse), d.bind(op.Children[1].Value.(string), op.Children[2].Data.String()))}
		case ber.Tag(ldap.ApplicationSearchRequest):
			replies = d.search(id, op)
		case ber.Tag(ldap.ApplicationUnbindRequest):
			return
		}
		for _, reply := range replies {
			if _, err := conn.Write(reply.Bytes()); err != nil {
				return
			}
		}
	}
}

func (d *fakeDirectory) bind(dn, password string) int64 {
	d.mu.Lock()
	d.binds = append(d.binds, dn)
	d.mu.Unlock()
	if dn == "cn=search" && password == "search-secret" {
		return ldap.LDAPResultSuccess
	}
	for _, list := range d.users {
		for _, u := range list {
			if u.dn == dn && u.password == password {
				return ldap.LDAPResultSuccess
			}
		}
	}
	return ldap.LDAPResultInvalidCredentials
}

func (d *fakeDirectory) search(id int64, op *ber.Packet) []*ber.Packet {
	base := op.Children[0].Value.(string)
	filter, err := ldap.DecompileFilter(op.Children[6])
	if err != nil {
		return []*ber.Packet{ldapResult(id, ber.Tag(ldap.ApplicationSearchResultDone), ldap.LDAPResultProtocolError)}
	}
	d.mu.Lock()
	d.filters = append(d.filters, filter)
	d.mu.Unlock()
	var replies []*ber.Packet
	if members, ok := d.groups[base]; ok {
		for _, member := range members {
			if strings.Contains(filter, "(member="+member+")") {
				replies = append(replies, ldapEntry(id, base, nil))
			}
		}
	} else {
		for name, list := range d.users {
			if strings.Contains(filter, "(uid="+name+")") {
				for _, u := range list {
					replies = append(replies, ldapEntry(id, u.dn, map[string]string{"displayName": u.display, "entryUUID": "uuid-" + u.dn}))
				}
			}
		}
	}
	return append(replies, ldapResult(id, ber.Tag(ldap.ApplicationSearchResultDone), ldap.LDAPResultSuccess))
}

func directorySetup(t *testing.T) (*Service, *fakeDirectory) {
	t.Helper()
	svc, _ := testService(t)
	dir := startDirectory(t)
	dir.users["alice"] = []directoryUser{{dn: "uid=alice,ou=people", password: "alice-secret", display: "Alice A"}}
	dir.users["bob"] = []directoryUser{{dn: "uid=bob,ou=people", password: "bob-secret", display: "Bob B"}}
	dir.users["admin"] = []directoryUser{{dn: "uid=admin,ou=people", password: "directory-admin", display: "Impostor"}}
	dir.users["dup"] = []directoryUser{{dn: "uid=dup1,ou=people", password: "x"}, {dn: "uid=dup2,ou=people", password: "x"}}
	dir.groups["cn=admins"] = []string{"uid=alice,ou=people"}
	dir.groups["cn=ops"] = []string{}
	directory, err := NewLDAP(svc, LDAPConfig{
		URL: "ldaps://" + dir.listener.Addr().String(), CAFile: dir.caFile, BindDN: "cn=search", BindPassword: "search-secret", BaseDN: "ou=people",
		AdminGroup: "cn=admins", OperatorGroup: "cn=ops", TenantName: "Acme",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.UseLDAP(directory)
	return svc, dir
}

func TestDirectorySignIn(t *testing.T) {
	svc, dir := directorySetup(t)
	ctx := context.Background()
	alice, token, err := svc.Login(ctx, "alice", "alice-secret", client)
	if err != nil {
		t.Fatal(err)
	}
	if alice.Role != "admin" || alice.DisplayName != "Alice A" || token == "" {
		t.Fatalf("alice %+v", alice)
	}
	bob, _, err := svc.Login(ctx, "BOB", "bob-secret", client)
	if err != nil || bob.Role != "viewer" {
		t.Fatalf("bob %+v %v", bob, err)
	}
	// Removed from the group: the role follows at the next sign-in, on the same account.
	dir.groups["cn=admins"] = nil
	again, _, err := svc.Login(ctx, "alice", "alice-secret", client)
	if err != nil || again.ID != alice.ID || again.Role != "viewer" {
		t.Fatalf("role not synced: %+v %v", again, err)
	}
}

func TestDirectoryRefusals(t *testing.T) {
	svc, dir := directorySetup(t)
	ctx := context.Background()
	cases := []struct{ name, user, password string }{
		{"wrong password", "alice", "nope"},
		{"empty password would be an anonymous bind", "alice", ""},
		{"unknown person", "nobody", "whatever"},
		{"two matches can't identify anyone", "dup", "x"},
		{"filter injection", "*)(uid=*", "alice-secret"},
	}
	for _, c := range cases {
		if _, _, err := svc.Login(ctx, c.user, c.password, Client{IP: "192.0.2.77"}); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("%s: got %v", c.name, err)
		}
	}
	dir.mu.Lock()
	defer dir.mu.Unlock()
	for _, f := range dir.filters {
		if strings.Contains(f, "(uid=*") {
			t.Errorf("a wildcard reached the directory: %s", f)
		}
	}
	for _, dn := range dir.binds {
		if dn == "" {
			t.Error("the client made an anonymous bind")
		}
	}
}

func TestDirectoryCannotTakeOverLocalAccount(t *testing.T) {
	svc, _ := directorySetup(t)
	ctx := context.Background()
	if _, _, err := svc.Login(ctx, "admin", "directory-admin", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the directory's admin signed in as the local one: %v", err)
	}
	local, _, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil || local.DisplayName != "The Admin" {
		t.Fatalf("local admin %+v %v", local, err)
	}
}

func TestDisabledDirectoryAccountStaysOut(t *testing.T) {
	svc, _ := directorySetup(t)
	ctx := context.Background()
	alice, _, err := svc.Login(ctx, "alice", "alice-secret", client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.pool.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Login(ctx, "alice", "alice-secret", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("disabled account: %v", err)
	}
}

func TestLocalAdminWorksWhenDirectoryIsDown(t *testing.T) {
	svc, dir := directorySetup(t)
	ctx := context.Background()
	dir.listener.Close()
	if _, _, err := svc.Login(ctx, "admin", goodPassword, client); err != nil {
		t.Fatalf("local admin locked out by a directory outage: %v", err)
	}
	if _, _, err := svc.Login(ctx, "alice", "alice-secret", client); !errors.Is(err, ErrDirectoryUnavailable) {
		t.Fatalf("outage reported as %v", err)
	}
}

func TestDirectoryRequiresEncryption(t *testing.T) {
	svc, _ := testService(t)
	for address, ok := range map[string]bool{
		"ldap://directory.example.com":  false,
		"ldap://127.0.0.1.example.com":  false,
		"ldap://127.0.0.1:389":          true,
		"ldaps://directory.example.com": true,
	} {
		_, err := NewLDAP(svc, LDAPConfig{URL: address, BaseDN: "dc=x"})
		if (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
	if _, err := NewLDAP(svc, LDAPConfig{URL: "ldap://directory.example.com", StartTLS: true, BaseDN: "dc=x"}); err != nil {
		t.Errorf("StartTLS: %v", err)
	}
	if _, err := NewLDAP(svc, LDAPConfig{URL: "ldaps://d.example.com", BaseDN: "dc=x", UserFilter: "(uid=fixed)"}); err == nil {
		t.Error("a filter without {username} was accepted")
	}
}

func TestProvisionedAccountLinksOnlyWithinItsTenant(t *testing.T) {
	svc, _ := directorySetup(t)
	ctx := context.Background()
	admin, _, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	made, err := svc.CreateProvisioned(ctx, admin, "", "alice", "Alice", "viewer", true)
	if err != nil {
		t.Fatal(err)
	}
	alice, _, err := svc.Login(ctx, "alice", "alice-secret", client)
	if err != nil || alice.ID != made.ID {
		t.Fatalf("provisioned account wasn't linked: %+v %v", alice, err)
	}
	if err := CreateUser(ctx, svc.pool, "Other", "other-admin", "", "admin", goodPassword); err != nil {
		t.Fatal(err)
	}
	other, _, err := svc.Login(ctx, "other-admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateProvisioned(ctx, other, "", "bob", "Bob", "admin", true); err != nil {
		t.Fatal(err)
	}
	// The directory signs people in to Acme, so it must not reach Other's account of the same name.
	if _, _, err := svc.Login(ctx, "bob", "bob-secret", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("linked an account in another tenant: %v", err)
	}
}

// Runs against a real OpenLDAP server, unlike the fake directory above. See docs/testing-real-agents.md.
func TestRealDirectory(t *testing.T) {
	address := os.Getenv("NOCONE_TEST_LDAPS")
	if address == "" {
		t.Skip("NOCONE_TEST_LDAPS isn't set")
	}
	svc, _ := testService(t)
	ctx := context.Background()
	directory, err := NewLDAP(svc, LDAPConfig{
		URL: address, CAFile: os.Getenv("NOCONE_TEST_LDAP_CA"), BindDN: "cn=search,dc=lab,dc=test", BindPassword: "lab-search-secret", BaseDN: "dc=lab,dc=test",
		AdminGroup: "cn=noc-admins,ou=groups,dc=lab,dc=test", OperatorGroup: "cn=noc-ops,ou=groups,dc=lab,dc=test", TenantName: "Acme",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.UseLDAP(directory)
	for username, want := range map[string]struct{ password, role, name string }{
		"alice": {"alice-lab-secret", "admin", "Alice Admin"},
		"olga":  {"olga-lab-secret", "operator", "Olga Operator"},
		"bob":   {"bob-lab-secret", "viewer", "Bob Viewer"},
	} {
		user, _, err := svc.Login(ctx, username, want.password, Client{IP: "192.0.2.90"})
		if err != nil {
			t.Fatalf("%s: %v", username, err)
		}
		if user.Role != want.role || user.DisplayName != want.name {
			t.Errorf("%s: %+v", username, user)
		}
		var subject string
		if err := svc.pool.QueryRow(ctx, `SELECT oidc_subject FROM users WHERE id = $1`, user.ID).Scan(&subject); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(subject, "uid=") {
			t.Errorf("%s is linked by name, not the directory's stable ID: %s", username, subject)
		}
	}
	for _, bad := range []struct{ user, password string }{{"alice", "wrong"}, {"alice", ""}, {"nobody", "x"}, {"*", "alice-lab-secret"}, {"alice)(uid=*", "alice-lab-secret"}} {
		if _, _, err := svc.Login(ctx, bad.user, bad.password, Client{IP: "192.0.2.91"}); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("%q with %q: %v", bad.user, bad.password, err)
		}
	}
	// The certificate has to be trusted.
	untrusted, err := NewLDAP(svc, LDAPConfig{URL: address, BindDN: "cn=search,dc=lab,dc=test", BindPassword: "lab-search-secret", BaseDN: "dc=lab,dc=test", TenantName: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	svc.UseLDAP(untrusted)
	if _, _, err := svc.Login(ctx, "bob", "bob-lab-secret", Client{IP: "192.0.2.92"}); !errors.Is(err, ErrDirectoryUnavailable) {
		t.Errorf("an untrusted certificate was accepted: %v", err)
	}
}
