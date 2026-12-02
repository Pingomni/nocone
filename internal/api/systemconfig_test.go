package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/ingest"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/sysconfig"
)

const testIDPMetadataForm = `<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://idp.example"><IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol"><KeyDescriptor use="signing"><KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#"><X509Data><X509Certificate>%s</X509Certificate></X509Data></KeyInfo></KeyDescriptor><SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="https://idp.example/sso"/></IDPSSODescriptor></EntityDescriptor>`

func TestSystemConfiguration(t *testing.T) {
	var pool *pgxpool.Pool
	var server *Server
	var reloader *sysconfig.Reloader
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		server = s
		box, err := secret.New(make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
		reloader = sysconfig.New(p, box, sysconfig.Hooks{Auth: s.auth, SetSAML: s.UseSAML, SetOIDC: s.UseOIDC, SetOxidized: s.UseConfigBackup, Fixed: map[string]bool{}})
		s.UseSystemConfig(reloader)
	})
	ctx := context.Background()
	wipe := func() {
		_, _ = pool.Exec(ctx, `DELETE FROM installation_services`)
		_, _ = pool.Exec(ctx, `UPDATE installation_settings SET syslog_udp_enabled = false, syslog_tcp_enabled = false, syslog_tls_enabled = false, trap_enabled = false, flow_enabled = false, listen_address = ''`)
	}
	wipe()
	t.Cleanup(wipe)
	base := srv.URL + "/api/v1"
	if _, err := pool.Exec(ctx, `UPDATE users SET platform_admin = true WHERE username = 'admin'`); err != nil {
		t.Fatal(err)
	}
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	send := func(method, path, body string, want int) string {
		t.Helper()
		status, reply := call(t, method, base+path, body, admin)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, reply)
		}
		return reply
	}

	// A tenant's administrator can't touch what affects every tenant, or see it.
	if err := auth.CreateUser(ctx, pool, "Other", "other-boss", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	tenantAdmin := signIn(t, srv.URL, "other-boss", "correct horse battery")
	for _, c := range [][2]string{{http.MethodGet, "/platform/config"}, {http.MethodPut, "/platform/config/ldap"}, {http.MethodPut, "/platform/config/listeners"}, {http.MethodPost, "/platform/config/oidc/test"}} {
		if status, _ := call(t, c[0], base+c[1], `{}`, tenantAdmin); status != http.StatusForbidden {
			t.Fatalf("tenant admin %s %s: %d", c[0], c[1], status)
		}
	}

	// A form that can't work is refused, with the reason.
	send(http.MethodPut, "/platform/config/nonsense", `{}`, 404)
	send(http.MethodPut, "/platform/config/ldap", `{"enabled":true,"url":"ldap://dir.example","base_dn":"dc=x"}`, 400) // Passwords in the clear.
	send(http.MethodPut, "/platform/config/ldap", `{"enabled":true,"url":"ldaps://dir.example"}`, 400)
	send(http.MethodPut, "/platform/config/ldap", `{"enabled":true,"url":"ldaps://dir.example","base_dn":"dc=x","tenant":"Nobody"}`, 400)
	send(http.MethodPut, "/platform/config/oidc", `{"enabled":true,"issuer":"http://idp.example","client_id":"c","redirect_url":"https://n.example/cb"}`, 400)
	send(http.MethodPut, "/platform/config/oidc", `{"enabled":true,"issuer":"https://idp.example","client_id":"c","redirect_url":"https://n.example/cb","role":"admin"}`, 400) // Nobody is an admin just by arriving.
	send(http.MethodPut, "/platform/config/saml", `{"enabled":true,"root_url":"https://n.example"}`, 400)
	send(http.MethodPut, "/platform/config/syslog_tls", `{"cert_pem":"nonsense","secret":"nonsense"}`, 400)

	// Saved settings keep the secret to themselves, encrypted.
	const password = "very-secret-bind-password"
	send(http.MethodPut, "/platform/config/ldap", fmt.Sprintf(`{"enabled":true,"url":"ldaps://dir.example","base_dn":"dc=x","bind_dn":"cn=svc","tenant":"Acme","secret":%q}`, password), 204)
	view := send(http.MethodGet, "/platform/config", "", 200)
	if strings.Contains(view, password) || !strings.Contains(view, `"has_secret":true`) || !strings.Contains(view, "cn=svc") {
		t.Fatalf("view: %s", view)
	}
	var stored []byte
	if err := pool.QueryRow(ctx, `SELECT secret FROM installation_services WHERE kind = 'ldap'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), password) {
		t.Fatal("the secret is stored in the clear")
	}
	var audit string
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT detail::text FROM audit_log WHERE action = 'settings.ldap' ORDER BY at DESC LIMIT 1`).Scan(&audit)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(audit, password) || !strings.Contains(audit, `"secret_changed": true`) {
		t.Fatalf("audit: %s", audit)
	}
	// Saving again without typing it keeps it, and clearing it clears it.
	send(http.MethodPut, "/platform/config/ldap", `{"enabled":true,"url":"ldaps://dir.example","base_dn":"dc=y","tenant":"Acme"}`, 204)
	if view = send(http.MethodGet, "/platform/config", "", 200); !strings.Contains(view, `"has_secret":true`) || !strings.Contains(view, "dc=y") {
		t.Fatalf("kept: %s", view)
	}

	// It takes effect without a restart, and a local account still signs in with its own password.
	reloader.Apply(ctx)
	if !strings.Contains(send(http.MethodGet, "/platform/config", "", 200), `"state":"on"`) {
		t.Fatal("LDAP isn't on")
	}
	signIn(t, srv.URL, "admin", "correct horse battery")
	send(http.MethodPut, "/platform/config/ldap", `{"enabled":false,"url":"ldaps://dir.example","base_dn":"dc=y","tenant":"Acme","clear_secret":true}`, 204)
	if view = send(http.MethodGet, "/platform/config", "", 200); strings.Contains(view, `"has_secret":true`) {
		t.Fatalf("cleared: %s", view)
	}
	reloader.Apply(ctx)

	// SAML makes its own signing identity, and the sign-in page offers it straight away.
	_, _, idpDER := selfSigned(t)
	metadata, _ := json.Marshal("\ufeff" + fmt.Sprintf(testIDPMetadataForm, base64.StdEncoding.EncodeToString(idpDER)))
	// Metadata that couldn't check an answer is refused before anyone depends on it.
	bare, _ := json.Marshal(strings.ReplaceAll(fmt.Sprintf(testIDPMetadataForm, ""), "<X509Certificate></X509Certificate>", ""))
	if text := send(http.MethodPost, "/platform/config/saml/test", fmt.Sprintf(`{"enabled":true,"root_url":"https://n.example","metadata_xml":%s,"tenant":"Acme"}`, bare), 400); !strings.Contains(text, "signing certificate") {
		t.Fatalf("no certificate: %s", text)
	}
	if text := send(http.MethodPost, "/platform/config/saml/test", fmt.Sprintf(`{"enabled":true,"root_url":"https://n.example","metadata_xml":%s,"tenant":"Acme"}`, metadata), 200); !strings.Contains(text, "https://idp.example") || !strings.Contains(text, "valid until") {
		t.Fatalf("test: %s", text)
	}
	send(http.MethodPut, "/platform/config/saml", fmt.Sprintf(`{"enabled":true,"root_url":"https://n.example","metadata_xml":%s,"tenant":"Acme","label":"Company sign-in"}`, metadata), 204)
	reloader.Apply(ctx)
	status, options := call(t, http.MethodGet, base+"/auth/options", "", nil)
	if status != 200 || !strings.Contains(options, "Company sign-in") {
		t.Fatalf("options: %d %s", status, options)
	}
	signIn(t, srv.URL, "admin", "correct horse battery")
	if view = send(http.MethodGet, "/platform/config", "", 200); !strings.Contains(view, `"entity_id":"https://idp.example"`) {
		t.Fatalf("provider info: %s", view)
	}
	if view = send(http.MethodGet, "/platform/config", "", 200); strings.Contains(view, "PRIVATE KEY") || !strings.Contains(view, "BEGIN CERTIFICATE") {
		t.Fatalf("saml view: %s", view)
	}
	// Broken settings say so, and turn only that service off.
	send(http.MethodPut, "/platform/config/saml", `{"enabled":true,"root_url":"https://n.example","metadata_xml":"not xml","tenant":"Acme"}`, 204)
	reloader.Apply(ctx)
	if view = send(http.MethodGet, "/platform/config", "", 200); !strings.Contains(view, `"state":"error"`) {
		t.Fatalf("broken: %s", view)
	}
	if _, options = call(t, http.MethodGet, base+"/auth/options", "", nil); strings.Contains(options, `"sso":true`) {
		t.Fatalf("still offered: %s", options)
	}
	signIn(t, srv.URL, "admin", "correct horse battery")
	send(http.MethodPut, "/platform/config/saml", `{"enabled":false,"tenant":"Acme"}`, 204)

	// OpenID Connect against something that answers like a provider.
	var provider *httptest.Server
	provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":"%s/a","token_endpoint":"%s/t","jwks_uri":"%s/k","id_token_signing_alg_values_supported":["RS256"]}`, provider.URL, provider.URL, provider.URL, provider.URL)
	}))
	defer provider.Close()
	oidcBody := fmt.Sprintf(`{"enabled":true,"issuer":%q,"client_id":"c","redirect_url":"http://127.0.0.1/cb","tenant":"Acme","secret":"client-secret"}`, provider.URL)
	if reply := send(http.MethodPost, "/platform/config/oidc/test", oidcBody, 200); !strings.Contains(reply, "Found the identity provider") {
		t.Fatalf("oidc test: %s", reply)
	}
	send(http.MethodPost, "/platform/config/oidc/test", `{"issuer":"http://127.0.0.1:1","client_id":"c","redirect_url":"http://127.0.0.1/cb","tenant":"Acme"}`, 400)
	// A test changes nothing.
	if view = send(http.MethodGet, "/platform/config", "", 200); strings.Contains(view, provider.URL) {
		t.Fatalf("a test saved: %s", view)
	}
	send(http.MethodPut, "/platform/config/oidc", oidcBody, 204)
	reloader.Apply(ctx)
	if server.oidc.Load() == nil {
		t.Fatal("OIDC isn't on")
	}
	send(http.MethodPut, "/platform/config/oidc", `{"enabled":false,"tenant":"Acme"}`, 204)
	reloader.Apply(ctx)
	if server.oidc.Load() != nil {
		t.Fatal("OIDC stayed on")
	}

	// Oxidized: tested against what it really serves, and the feature appears.
	oxidized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `[{"name":"r1"},{"name":"r2"}]`) }))
	defer oxidized.Close()
	if reply := send(http.MethodPost, "/platform/config/oxidized/test", fmt.Sprintf(`{"url":%q}`, oxidized.URL), 200); !strings.Contains(reply, "knows 2 devices") {
		t.Fatalf("oxidized test: %s", reply)
	}
	send(http.MethodPost, "/platform/config/oxidized/test", `{"url":"http://127.0.0.1:1"}`, 400)
	send(http.MethodPost, "/platform/config/oxidized/test", `{"url":"ftp://x"}`, 400)
	send(http.MethodPut, "/platform/config/oxidized", fmt.Sprintf(`{"enabled":true,"url":%q}`, oxidized.URL), 204)
	reloader.Apply(ctx)
	if server.configs.Load() == nil {
		t.Fatal("Oxidized isn't on")
	}
	send(http.MethodPut, "/platform/config/oxidized", `{"enabled":false}`, 204)
	reloader.Apply(ctx)
	if server.configs.Load() != nil {
		t.Fatal("Oxidized stayed on")
	}

	// Listeners: bad choices are refused.
	bad := []string{
		`{"udp_port":0,"tcp_port":514,"tls_port":6514,"trap_port":162,"flow_port":2055}`,
		`{"udp_enabled":true,"udp_port":514,"tcp_port":514,"tls_port":6514,"trap_enabled":true,"trap_port":514,"flow_port":2055}`,
		`{"udp_port":514,"tcp_enabled":true,"tcp_port":514,"tls_enabled":true,"tls_port":514,"trap_port":162,"flow_port":2055}`,
		`{"udp_port":514,"tcp_port":514,"tls_port":6514,"trap_port":162,"flow_port":2055,"listen_address":"nonsense"}`,
	}
	for _, body := range bad {
		send(http.MethodPut, "/platform/config/listeners", body, 400)
	}
	send(http.MethodPut, "/platform/config/listeners", `{"udp_enabled":true,"udp_port":15140,"tcp_port":15141,"tls_port":6514,"trap_port":162,"flow_port":2055,"listen_address":"127.0.0.1"}`, 204)
	got, err := ingest.GetListenerSettings(ctx, pool)
	if err != nil || !got.UDPEnabled || got.UDPPort != 15140 || got.ListenAddress != "127.0.0.1" {
		t.Fatalf("listeners: %+v %v", got, err)
	}
	// The older syslog form doesn't disturb the rest.
	if err := ingest.SaveListenerSettings(ctx, pool, ingest.ListenerSettings{UDPPort: 15140, TCPPort: 15141}); err != nil {
		t.Fatal(err)
	}
	if got, _ = ingest.GetListenerSettings(ctx, pool); got.ListenAddress != "127.0.0.1" || got.TLSPort != 6514 {
		t.Fatalf("after the older form: %+v", got)
	}
}

// Every listener really opens and closes when told, on the address it was told.
func TestListenersFollowTheirSettings(t *testing.T) {
	var pool *pgxpool.Pool
	testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `UPDATE installation_settings SET syslog_udp_enabled = false, syslog_tcp_enabled = false, trap_enabled = false, flow_enabled = false, syslog_tls_enabled = false, listen_address = ''`)
	})
	resolver := ingest.NewResolver(pool)
	syslog := ingest.NewSyslog(pool, resolver)
	manager := ingest.NewManager(pool, syslog, "", "")
	stub := func() func(context.Context, string) error {
		return func(c context.Context, addr string) error {
			listener, err := net.Listen("tcp", addr)
			if err != nil {
				return err
			}
			defer listener.Close()
			<-c.Done()
			return nil
		}
	}
	manager.UseExtras(ingest.Extras{TLS: stub(), Traps: stub(), Flows: stub()})
	go manager.Run(ctx)
	settings := ingest.ListenerSettings{UDPPort: 15150, TCPPort: 15151, TLSEnabled: true, TLSPort: 15152, TrapEnabled: true, TrapPort: 15153, FlowEnabled: true, FlowPort: 15154, ListenAddress: "127.0.0.1"}
	if err := ingest.SaveAllListeners(ctx, pool, settings); err != nil {
		t.Fatal(err)
	}
	wait := func(what string, done func(ingest.ListenerStatus) bool) {
		t.Helper()
		deadline := time.Now().Add(25 * time.Second)
		for !done(manager.Status()) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %+v", what, manager.Status())
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	wait("opening", func(s ingest.ListenerStatus) bool { return s.TLS.Listening && s.Traps.Listening && s.Flows.Listening })
	conn, err := net.DialTimeout("tcp", "127.0.0.1:15153", 3*time.Second)
	if err != nil {
		t.Fatalf("the traps listener isn't there: %v", err)
	}
	conn.Close()
	settings.TrapEnabled, settings.FlowEnabled = false, false
	if err := ingest.SaveAllListeners(ctx, pool, settings); err != nil {
		t.Fatal(err)
	}
	wait("closing", func(s ingest.ListenerStatus) bool { return !s.Traps.Listening && !s.Flows.Listening && s.TLS.Listening })
	if status := manager.Status(); status.Traps.Port != 0 {
		t.Fatalf("still reports a port: %+v", status.Traps)
	}
}
