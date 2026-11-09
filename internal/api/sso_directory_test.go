package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlidp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

func selfSigned(t *testing.T) (*rsa.PrivateKey, *x509.Certificate, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return key, cert, der
}

type persistentNames struct{}

func (persistentNames) MakeAssertion(req *saml.IdpAuthnRequest, session *saml.Session) error {
	if err := (saml.DefaultAssertionMaker{}).MakeAssertion(req, session); err != nil {
		return err
	}
	req.Assertion.Subject.NameID.Format = string(saml.PersistentNameIDFormat)
	req.Assertion.Subject.NameID.Value = "stable-" + session.UserName
	return nil
}

type samlRig struct {
	srv    *httptest.Server
	idp    *httptest.Server
	server *samlidp.Server
	jar    *http.Client
	sso    *auth.SAML
}

// startSAML runs a real SAML identity provider in process, signing with its own key.
func startSAML(t *testing.T, tamperMetadata func(string) string) samlRig {
	t.Helper()
	var rig samlRig
	idpKey, idpCert, _ := selfSigned(t)
	mux := http.NewServeMux()
	rig.idp = httptest.NewServer(mux)
	t.Cleanup(rig.idp.Close)
	idpURL, err := url.Parse(rig.idp.URL)
	if err != nil {
		t.Fatal(err)
	}
	rig.server, err = samlidp.New(samlidp.Options{URL: *idpURL, Key: idpKey, Certificate: idpCert, Store: &samlidp.MemoryStore{}})
	if err != nil {
		t.Fatal(err)
	}
	rig.server.IDP.AssertionMaker = persistentNames{}
	mux.Handle("/", rig.server)

	dir := t.TempDir()
	key, _, der := selfSigned(t)
	certFile, keyFile := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for file, block := range map[string]*pem.Block{certFile: {Type: "CERTIFICATE", Bytes: der}, keyFile: {Type: "PRIVATE KEY", Bytes: keyDER}} {
		if err := os.WriteFile(file, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	metaFile := filepath.Join(dir, "idp.xml")
	res, err := http.Get(rig.idp.URL + "/metadata")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	meta, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	text := string(meta)
	if tamperMetadata != nil {
		text = tamperMetadata(text)
	}
	if err := os.WriteFile(metaFile, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	rig.srv = testServerWith(t, func(s *Server, pool *pgxpool.Pool) {
		box, err := secret.New(make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
		svc, err := auth.NewService(pool, box, time.Hour, 24*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		rig.sso, err = auth.NewSAML(context.Background(), svc, auth.SAMLConfig{RootURL: "https://nocone.test", IDPMetadataFile: metaFile, CertFile: certFile, KeyFile: keyFile, TenantName: "Acme"})
		if err != nil {
			t.Fatal(err)
		}
		s.UseSAML(rig.sso)
	})
	spMeta, err := rig.sso.Metadata()
	if err != nil {
		t.Fatal(err)
	}
	put := func(path, contentType, body string) {
		req, err := http.NewRequest(http.MethodPut, rig.idp.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", contentType)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode/100 != 2 {
			t.Fatalf("set up identity provider %s: %d", path, r.StatusCode)
		}
	}
	put("/services/nocone", "application/samlmetadata+xml", string(spMeta))
	for _, name := range []string{"carol", "admin"} {
		put("/users/"+name, "application/json", fmt.Sprintf(`{"name":%q,"password":"idp-secret","email":"%s@example.com","common_name":"Person %s"}`, name, name, name))
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	rig.jar = &http.Client{Jar: jar}
	return rig
}

var samlResponseField = regexp.MustCompile(`name="SAMLResponse" value="([^"]+)"`)

// signInAt takes the browser's path through the provider, and returns the signed answer and the cookie.
func (rig samlRig) signInAt(t *testing.T, username string) (string, *http.Cookie) {
	t.Helper()
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noFollow.Get(rig.srv.URL + "/api/v1/auth/saml/start")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("start: %d", res.StatusCode)
	}
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == samlCookie {
			cookie = c
		}
	}
	if cookie == nil || !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteNoneMode {
		t.Fatalf("request cookie %+v", cookie)
	}
	login, err := rig.jar.PostForm(rig.idp.URL+"/login", url.Values{"user": {username}, "password": {"idp-secret"}})
	if err != nil {
		t.Fatal(err)
	}
	login.Body.Close()
	sso, err := rig.jar.Get(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	defer sso.Body.Close()
	page, err := io.ReadAll(sso.Body)
	if err != nil {
		t.Fatal(err)
	}
	m := samlResponseField.FindSubmatch(page)
	if m == nil {
		t.Fatalf("no SAML response from the provider: %d %s", sso.StatusCode, page)
	}
	return html.UnescapeString(string(m[1])), cookie
}

// deliver posts the answer as a browser would, across sites. It reports the session and the redirect.
func (rig samlRig) deliver(t *testing.T, response string, cookie *http.Cookie) (*http.Cookie, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, rig.srv.URL+"/api/v1/auth/saml/acs", strings.NewReader(url.Values{"SAMLResponse": {response}}.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", rig.idp.URL)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noFollow.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var session *http.Cookie
	for _, c := range res.Cookies() {
		if strings.Contains(c.Name, "session") && c.MaxAge >= 0 && c.Value != "" {
			session = c
		}
	}
	return session, res.Header.Get("Location")
}

func TestSAMLSignIn(t *testing.T) {
	rig := startSAML(t, nil)
	response, cookie := rig.signInAt(t, "carol")
	session, location := rig.deliver(t, response, cookie)
	if session == nil {
		t.Fatalf("no session; sent to %s", location)
	}
	me := get(t, rig.srv.URL+"/api/v1/auth/me", session)
	if me.StatusCode != http.StatusOK {
		t.Fatalf("me: %d", me.StatusCode)
	}
	var user auth.User
	if err := json.NewDecoder(me.Body).Decode(&user); err != nil {
		t.Fatal(err)
	}
	if user.Role != "viewer" {
		t.Fatalf("user %+v", user)
	}
	// A captured answer can't be replayed: its request has been used, and without the cookie it's unsolicited.
	if s, _ := rig.deliver(t, response, nil); s != nil {
		t.Fatal("an answer was accepted without its request")
	}
	response2, cookie2 := rig.signInAt(t, "carol")
	if s, _ := rig.deliver(t, response, cookie2); s != nil {
		t.Fatal("an old answer was accepted for a new request")
	}
	s2, _ := rig.deliver(t, response2, cookie2)
	if s2 == nil {
		t.Fatal("second sign-in failed")
	}
	var again auth.User
	if err := json.NewDecoder(get(t, rig.srv.URL+"/api/v1/auth/me", s2).Body).Decode(&again); err != nil {
		t.Fatal(err)
	}
	if again.ID != user.ID {
		t.Fatalf("a second account was made: %s and %s", user.ID, again.ID)
	}
}

func TestSAMLUsesAccountMadeBySCIM(t *testing.T) {
	rig := startSAML(t, nil)
	session := signIn(t, rig.srv.URL, "admin", "correct horse battery")
	c := scimClient{t, rig.srv.URL, apiToken(t, rig.srv.URL, session, false)}
	status, made := c.do(http.MethodPost, "/Users", `{"userName":"carol","roles":[{"value":"operator"}]}`)
	if status != http.StatusCreated {
		t.Fatalf("create %d", status)
	}
	response, cookie := rig.signInAt(t, "carol")
	s, location := rig.deliver(t, response, cookie)
	if s == nil {
		t.Fatalf("no session; sent to %s", location)
	}
	var user auth.User
	if err := json.NewDecoder(get(t, rig.srv.URL+"/api/v1/auth/me", s).Body).Decode(&user); err != nil {
		t.Fatal(err)
	}
	if user.ID != made["id"] || user.Role != "operator" {
		t.Fatalf("user %+v, made %+v", user, made)
	}
}

func flipAfter(t *testing.T, response, marker string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(response)
	if err != nil {
		t.Fatal(err)
	}
	at := strings.Index(string(raw), marker)
	if at < 0 {
		t.Skipf("%s not in response", marker)
	}
	at += len(marker) + 8
	if raw[at] == 'A' {
		raw[at] = 'B'
	} else {
		raw[at] = 'A'
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func TestSAMLRefusesAlteredAnswers(t *testing.T) {
	rig := startSAML(t, nil)
	for _, marker := range []string{"SignatureValue>", "CipherValue>", "DigestValue>"} {
		response, cookie := rig.signInAt(t, "carol")
		if s, location := rig.deliver(t, flipAfter(t, response, marker), cookie); s != nil {
			t.Errorf("accepted an answer altered at %s, sent to %s", marker, location)
		}
	}
	if s, _ := rig.deliver(t, "not base64!", &http.Cookie{Name: samlCookie, Value: "x"}); s != nil {
		t.Error("accepted junk")
	}
}

func TestSAMLRefusesAnotherKey(t *testing.T) {
	_, _, otherDER := selfSigned(t)
	other := base64.StdEncoding.EncodeToString(otherDER)
	certificate := regexp.MustCompile(`(<(?:\w+:)?X509Certificate[^>]*>)[^<]+`)
	rig := startSAML(t, func(meta string) string {
		var check saml.EntityDescriptor
		if err := xml.Unmarshal([]byte(meta), &check); err != nil {
			t.Fatal(err)
		}
		if !certificate.MatchString(meta) {
			t.Fatal("no certificate in the metadata")
		}
		return certificate.ReplaceAllString(meta, "${1}"+other)
	})
	response, cookie := rig.signInAt(t, "carol")
	if s, location := rig.deliver(t, response, cookie); s != nil {
		t.Fatalf("accepted an answer signed with a key the metadata doesn't name; sent to %s", location)
	}
}

func TestSAMLCannotTakeOverLocalAccountOrUseTransientNames(t *testing.T) {
	rig := startSAML(t, nil)
	response, cookie := rig.signInAt(t, "admin")
	s, location := rig.deliver(t, response, cookie)
	if s != nil || !strings.Contains(location, "local") {
		t.Fatalf("session %v, sent to %s", s, location)
	}
	rig.server.IDP.AssertionMaker = saml.DefaultAssertionMaker{}
	response, cookie = rig.signInAt(t, "carol")
	if s, location := rig.deliver(t, response, cookie); s != nil {
		t.Fatalf("a transient name was accepted; sent to %s", location)
	}
}

// --- SCIM ---

type scimClient struct {
	t     *testing.T
	base  string
	token string
}

func (c scimClient) do(method, path, body string) (int, map[string]any) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.base+"/scim/v2"+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/scim+json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	if data, err := io.ReadAll(res.Body); err == nil && len(data) > 0 {
		if err := json.Unmarshal(data, &out); err != nil {
			c.t.Fatalf("%s %s: not JSON: %s", method, path, data)
		}
	}
	return res.StatusCode, out
}

func apiToken(t *testing.T, base string, session *http.Cookie, readOnly bool) string {
	t.Helper()
	res := post(t, base+"/api/v1/account/tokens", fmt.Sprintf(`{"name":"scim-%d","read_only":%v}`, time.Now().UnixNano(), readOnly), map[string]string{"Content-Type": "application/json"}, session)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create token: %d", res.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Token
}

func signIn(t *testing.T, base, username, password string) *http.Cookie {
	t.Helper()
	res := post(t, base+"/api/v1/auth/login", fmt.Sprintf(`{"username":%q,"password":%q}`, username, password), map[string]string{"Content-Type": "application/json"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("sign in %s: %d", username, res.StatusCode)
	}
	for _, c := range res.Cookies() {
		if c.Value != "" {
			return c
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func TestSCIMLifecycle(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	session := signIn(t, srv.URL, "admin", "correct horse battery")
	c := scimClient{t, srv.URL, apiToken(t, srv.URL, session, false)}

	status, created := c.do(http.MethodPost, "/Users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"Dana@Example.com","name":{"givenName":"Dana","familyName":"Doe"},"active":true,"externalId":"x1","emails":[{"value":"dana@example.com"}]}`)
	if status != http.StatusCreated || created["userName"] != "dana@example.com" || created["displayName"] != "Dana Doe" || created["active"] != true {
		t.Fatalf("create %d %+v", status, created)
	}
	id := created["id"].(string)
	if status, _ := c.do(http.MethodPost, "/Users", `{"userName":"dana@example.com"}`); status != http.StatusConflict {
		t.Fatalf("duplicate: %d", status)
	}
	// Providers look a person up before creating them.
	status, list := c.do(http.MethodGet, `/Users?filter=`+url.QueryEscape(`userName eq "dana@example.com"`), "")
	if status != http.StatusOK || list["totalResults"] != float64(1) {
		t.Fatalf("filter %d %+v", status, list)
	}
	if status, _ := c.do(http.MethodGet, `/Users?filter=`+url.QueryEscape(`displayName sw "x"`), ""); status != http.StatusBadRequest {
		t.Fatalf("unsupported filter: %d", status)
	}
	// Azure-style patch: string boolean, with the path set.
	status, patched := c.do(http.MethodPatch, "/Users/"+id, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Replace","path":"active","value":"False"}]}`)
	if status != http.StatusOK || patched["active"] != false {
		t.Fatalf("deactivate %d %+v", status, patched)
	}
	var disabled bool
	if err := pool.QueryRow(context.Background(), `SELECT disabled_at IS NOT NULL FROM users WHERE id = $1`, id).Scan(&disabled); err != nil || !disabled {
		t.Fatalf("not disabled: %v %v", disabled, err)
	}
	// Okta-style patch: no path, object value.
	status, patched = c.do(http.MethodPatch, "/Users/"+id, `{"Operations":[{"op":"replace","value":{"active":true,"displayName":"Dana D"}}]}`)
	if status != http.StatusOK || patched["active"] != true || patched["displayName"] != "Dana D" {
		t.Fatalf("reactivate %d %+v", status, patched)
	}
	status, replaced := c.do(http.MethodPut, "/Users/"+id, `{"userName":"dana@example.com","displayName":"Dana Doe","roles":[{"value":"operator"}]}`)
	if status != http.StatusOK || replaced["displayName"] != "Dana Doe" {
		t.Fatalf("replace %d %+v", status, replaced)
	}
	if status, _ := c.do(http.MethodGet, "/ServiceProviderConfig", ""); status != http.StatusOK {
		t.Fatalf("config %d", status)
	}
	if status, _ := c.do(http.MethodDelete, "/Users/"+id, ""); status != http.StatusNoContent {
		t.Fatalf("delete %d", status)
	}
	if status, _ := c.do(http.MethodGet, "/Users/"+id, ""); status != http.StatusNotFound {
		t.Fatalf("after delete %d", status)
	}
}

func TestSCIMBoundaries(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	session := signIn(t, srv.URL, "admin", "correct horse battery")
	admin := scimClient{t, srv.URL, apiToken(t, srv.URL, session, false)}
	var adminID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM users WHERE username = 'admin'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	// A provider can't see, change or remove a local account, or claim its name.
	if status, _ := admin.do(http.MethodPatch, "/Users/"+adminID, `{"Operations":[{"op":"replace","path":"active","value":false}]}`); status != http.StatusNotFound {
		t.Errorf("patched a local account: %d", status)
	}
	if status, _ := admin.do(http.MethodDelete, "/Users/"+adminID, ""); status != http.StatusNotFound {
		t.Errorf("deleted a local account: %d", status)
	}
	if status, _ := admin.do(http.MethodPost, "/Users", `{"userName":"admin"}`); status != http.StatusConflict {
		t.Errorf("claimed a local name: %d", status)
	}
	if status, list := admin.do(http.MethodGet, "/Users", ""); status != http.StatusOK || list["totalResults"] != float64(0) {
		t.Errorf("listed local accounts: %d %+v", status, list)
	}
	// Who can call it.
	if status, _ := (scimClient{t, srv.URL, ""}).do(http.MethodGet, "/Users", ""); status != http.StatusUnauthorized {
		t.Errorf("no token: %d", status)
	}
	if status, _ := (scimClient{t, srv.URL, apiToken(t, srv.URL, session, true)}).do(http.MethodPost, "/Users", `{"userName":"x"}`); status != http.StatusForbidden {
		t.Errorf("read-only token: %d", status)
	}
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/scim/v2/Users", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(session)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("browser session: %d", res.StatusCode)
	}
	// Another tenant's administrator sees nothing of this tenant's accounts.
	if err := auth.CreateUser(ctx, pool, "Other", "other-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	status, made := admin.do(http.MethodPost, "/Users", `{"userName":"erin"}`)
	if status != http.StatusCreated {
		t.Fatalf("create %d", status)
	}
	other := scimClient{t, srv.URL, apiToken(t, srv.URL, signIn(t, srv.URL, "other-admin", "correct horse battery"), false)}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		if status, _ := other.do(method, "/Users/"+made["id"].(string), ""); status != http.StatusNotFound {
			t.Errorf("%s across tenants: %d", method, status)
		}
	}
	// A SCIM account has no working password.
	if res := post(t, srv.URL+"/api/v1/auth/login", `{"username":"erin","password":"correct horse battery"}`, map[string]string{"Content-Type": "application/json"}); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("password sign-in on a provisioned account: %d", res.StatusCode)
	}
}

func TestSCIMGroupsGiveDeviceAccessAndFailClosed(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	session := signIn(t, srv.URL, "admin", "correct horse battery")
	c := scimClient{t, srv.URL, apiToken(t, srv.URL, session, false)}

	addDevice := func(host string) string {
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"2c","community":"c"}}`, session)
		if status != http.StatusCreated {
			t.Fatalf("device %d %s", status, body)
		}
		id := body[strings.Index(body, `"id":"`)+6:]
		return id[:strings.Index(id, `"`)]
	}
	inGroup, outside := addDevice("192.0.2.80"), addDevice("192.0.2.81")
	if status, body := call(t, http.MethodPost, base+"/groups", `{"name":"Branch"}`, session); status >= 300 {
		t.Fatalf("group %d %s", status, body)
	}
	status, body := call(t, http.MethodGet, base+"/groups", "", session)
	if status != http.StatusOK {
		t.Fatalf("groups %d %s", status, body)
	}
	var groups []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(body), &groups); err != nil || len(groups) != 1 {
		t.Fatalf("%s %v", body, err)
	}
	if status, body := call(t, http.MethodPut, base+"/groups/"+groups[0].ID, `{"name":"Branch","devices":["`+inGroup+`"]}`, session); status >= 300 {
		t.Fatalf("group members %d %s", status, body)
	}

	status, created := c.do(http.MethodPost, "/Users", `{"userName":"grace@example.com"}`)
	if status != http.StatusCreated {
		t.Fatalf("user %d %+v", status, created)
	}
	grace := created["id"].(string)
	// A provisioned account signs in through a provider, so a session is made for it here.
	if _, err := pool.Exec(ctx, `UPDATE users SET password_hash = (SELECT password_hash FROM users WHERE username = 'admin'), must_change_password = false WHERE id = $1`, grace); err != nil {
		t.Fatal(err)
	}
	visible := func() map[string]bool {
		t.Helper()
		user := signIn(t, srv.URL, "grace@example.com", "correct horse battery")
		status, body := call(t, http.MethodGet, base+"/devices", "", user)
		if status != http.StatusOK {
			t.Fatalf("devices %d %s", status, body)
		}
		return map[string]bool{"in": strings.Contains(body, inGroup), "out": strings.Contains(body, outside)}
	}
	if v := visible(); !v["in"] || !v["out"] {
		t.Fatalf("before any group: %v", v)
	}

	// A group matching no device group is kept, and changes nothing.
	status, other := c.do(http.MethodPost, "/Groups", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Unrelated","members":[{"value":"`+grace+`"}]}`)
	if status != http.StatusCreated {
		t.Fatalf("unrelated %d %+v", status, other)
	}
	if v := visible(); !v["in"] || !v["out"] {
		t.Fatalf("after an unrelated group: %v", v)
	}

	// The way Entra works: create empty, look it up, then add members by patch.
	status, group := c.do(http.MethodPost, "/Groups", `{"displayName":"Branch","externalId":"entra-1"}`)
	if status != http.StatusCreated || group["externalId"] != "entra-1" {
		t.Fatalf("create %d %+v", status, group)
	}
	id := group["id"].(string)
	if status, _ := c.do(http.MethodPost, "/Groups", `{"displayName":"Branch"}`); status != http.StatusConflict {
		t.Errorf("duplicate: %d", status)
	}
	status, list := c.do(http.MethodGet, "/Groups?excludedAttributes=members&filter="+url.QueryEscape(`displayName eq "Branch"`), "")
	if status != http.StatusOK || list["totalResults"] != float64(1) {
		t.Fatalf("filter %d %+v", status, list)
	}
	if strings.Contains(fmt.Sprint(list["Resources"]), "members") {
		t.Errorf("members weren't left out: %+v", list)
	}
	if status, _ := c.do(http.MethodPatch, "/Groups/"+id, `{"Operations":[{"op":"Add","path":"members","value":[{"value":"`+grace+`"}]}]}`); status != http.StatusOK {
		t.Fatalf("add %d", status)
	}
	if v := visible(); !v["in"] || v["out"] {
		t.Fatalf("as a member: %v", v)
	}

	// Access given by the group goes when the member leaves, even if the device group was renamed
	// since: the grant remembers the group that gave it, not the name.
	rename := func(name string) {
		t.Helper()
		if status, body := call(t, http.MethodPut, base+"/groups/"+groups[0].ID, `{"name":"`+name+`","devices":["`+inGroup+`"]}`, session); status >= 300 {
			t.Fatalf("rename %d %s", status, body)
		}
	}
	rename("Branch renamed")
	if status, _ := c.do(http.MethodPatch, "/Groups/"+id, `{"Operations":[{"op":"Remove","path":"members","value":[{"value":"`+grace+`"}]}]}`); status != http.StatusOK {
		t.Fatalf("remove after rename %d", status)
	}
	if v := visible(); v["in"] || v["out"] {
		t.Fatalf("access outlived leaving a renamed group: %v", v)
	}
	rename("Branch")
	if status, _ := c.do(http.MethodPatch, "/Groups/"+id, `{"Operations":[{"op":"Add","path":"members","value":[{"value":"`+grace+`"}]}]}`); status != http.StatusOK {
		t.Fatalf("add again %d", status)
	}
	if v := visible(); !v["in"] || v["out"] {
		t.Fatalf("as a member again: %v", v)
	}

	// Leaving by Entra's form, then rejoining, then leaving by Okta's: access goes, and the limit stays.
	if status, _ := c.do(http.MethodPatch, "/Groups/"+id, `{"Operations":[{"op":"Remove","path":"members","value":[{"value":"`+grace+`"}]}]}`); status != http.StatusOK {
		t.Fatalf("remove %d", status)
	}
	if v := visible(); v["in"] || v["out"] {
		t.Fatalf("losing a group widened or kept access: %v", v)
	}
	if status, _ := c.do(http.MethodPut, "/Groups/"+id, `{"displayName":"Branch","members":[{"value":"`+grace+`"}]}`); status != http.StatusOK {
		t.Fatalf("put %d", status)
	}
	if v := visible(); !v["in"] {
		t.Fatalf("after put: %v", v)
	}
	if status, _ := c.do(http.MethodPatch, "/Groups/"+id, `{"Operations":[{"op":"remove","path":"members[value eq \"`+grace+`\"]"}]}`); status != http.StatusOK {
		t.Fatalf("remove by filter %d", status)
	}
	if v := visible(); v["in"] || v["out"] {
		t.Fatalf("after remove by filter: %v", v)
	}

	// A rename stops matching the device group, and deleting takes access away.
	if status, _ := c.do(http.MethodPut, "/Groups/"+id, `{"displayName":"Branch","members":[{"value":"`+grace+`"}]}`); status != http.StatusOK {
		t.Fatalf("put %d", status)
	}
	if status, _ := c.do(http.MethodPatch, "/Groups/"+id, `{"Operations":[{"op":"replace","value":{"displayName":"Renamed"}}]}`); status != http.StatusOK {
		t.Fatalf("rename %d", status)
	}
	if v := visible(); v["in"] || v["out"] {
		t.Fatalf("after a rename: %v", v)
	}
	if status, _ := c.do(http.MethodPatch, "/Groups/"+id, `{"Operations":[{"op":"replace","value":{"displayName":"Branch"}}]}`); status != http.StatusOK {
		t.Fatalf("rename back %d", status)
	}
	if v := visible(); !v["in"] {
		t.Fatalf("after renaming back: %v", v)
	}
	if status, _ := c.do(http.MethodDelete, "/Groups/"+id, ""); status != http.StatusNoContent {
		t.Fatalf("delete %d", status)
	}
	if v := visible(); v["in"] || v["out"] {
		t.Fatalf("after deleting: %v", v)
	}

	// Local accounts, other tenants' users and nonsense can't be added.
	var adminID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM users WHERE username = 'admin'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	if err := auth.CreateUser(ctx, pool, "Elsewhere", "elsewhere", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	elsewhere := signIn(t, srv.URL, "elsewhere", "correct horse battery")
	foreign := scimClient{t, srv.URL, apiToken(t, srv.URL, elsewhere, false)}
	status, stranger := foreign.do(http.MethodPost, "/Users", `{"userName":"stranger@example.com"}`)
	if status != http.StatusCreated {
		t.Fatalf("stranger %d", status)
	}
	for name, member := range map[string]string{"a local account": adminID, "another tenant's user": stranger["id"].(string), "not an id": "nonsense"} {
		if status, _ := c.do(http.MethodPost, "/Groups", `{"displayName":"Bad `+name+`","members":[{"value":"`+member+`"}]}`); status != http.StatusBadRequest {
			t.Errorf("%s: %d", name, status)
		}
	}
	// Another tenant can't see, change or delete a group, or use one's name to reach a device group.
	otherID := other["id"].(string)
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		if status, _ := foreign.do(method, "/Groups/"+otherID, ""); status != http.StatusNotFound {
			t.Errorf("%s across tenants: %d", method, status)
		}
	}
	if status, _ := foreign.do(http.MethodPut, "/Groups/"+otherID, `{"displayName":"x"}`); status != http.StatusNotFound {
		t.Errorf("put across tenants: %d", status)
	}
	if status, list := foreign.do(http.MethodGet, "/Groups", ""); status != http.StatusOK || list["totalResults"] != float64(0) {
		t.Errorf("list across tenants: %d %+v", status, list)
	}
	status, same := foreign.do(http.MethodPost, "/Groups", `{"displayName":"Branch","members":[{"value":"`+stranger["id"].(string)+`"}]}`)
	if status != http.StatusCreated {
		t.Fatalf("same name in another tenant: %d %+v", status, same)
	}
	var crossed int
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM user_group_access WHERE user_id = $1`, stranger["id"]).Scan(&crossed)
	}); err != nil || crossed != 0 {
		t.Errorf("a same-named group reached another tenant's device group: %d %v", crossed, err)
	}
}
