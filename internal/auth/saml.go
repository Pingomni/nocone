package auth

import (
	"context"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/crewjam/saml"
)

// SAMLConfig describes a SAML identity provider.
type SAMLConfig struct {
	RootURL           string // this server's public https address
	IDPMetadataURL    string // or
	IDPMetadataFile   string
	IDPMetadataXML    string // or the metadata itself
	CertFile, KeyFile string // this server's signing identity, from `nocone cert generate`
	CertPEM, KeyPEM   string // or the identity itself
	TenantName        string
	DefaultRole       string
	Label             string
}

// SAML signs people in through a SAML identity provider.
type SAML struct {
	svc *Service
	cfg SAMLConfig

	mu               sync.Mutex
	sp               saml.ServiceProvider
	readAt, nextRead time.Time
	refreshErr       string
	success, failure *SAMLAttempt
}

// NewSAML loads the provider's metadata and this server's signing identity.
func NewSAML(ctx context.Context, svc *Service, cfg SAMLConfig) (*SAML, error) {
	root, err := url.Parse(strings.TrimRight(cfg.RootURL, "/"))
	if err != nil || root.Host == "" {
		return nil, errors.New("SAML needs this server's public address")
	}
	if cfg.DefaultRole == "" {
		cfg.DefaultRole = "viewer"
	}
	if cfg.DefaultRole != LDAPRoleNone && !validRole(cfg.DefaultRole) {
		return nil, fmt.Errorf("unknown default role %q", cfg.DefaultRole)
	}
	if cfg.Label == "" {
		cfg.Label = "Sign in with single sign-on"
	}
	var pair tls.Certificate
	if cfg.CertPEM != "" {
		pair, err = tls.X509KeyPair([]byte(cfg.CertPEM), []byte(cfg.KeyPEM))
	} else {
		pair, err = tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
	}
	if err != nil {
		return nil, fmt.Errorf("load SAML signing identity: %w", err)
	}
	key, ok := pair.PrivateKey.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("the SAML signing key must be RSA")
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	raw, err := readSAMLMetadata(ctx, cfg)
	if err != nil {
		return nil, err
	}
	metadata, err := parseSAMLMetadata(raw)
	if err != nil {
		return nil, err
	}
	acs, meta := *root, *root
	acs.Path, meta.Path = "/api/v1/auth/saml/acs", "/api/v1/auth/saml/metadata"
	return &SAML{svc: svc, cfg: cfg, readAt: time.Now(), nextRead: time.Now().Add(samlRefreshEvery), sp: saml.ServiceProvider{
		Key: key, Certificate: cert, AcsURL: acs, MetadataURL: meta, IDPMetadata: metadata,
		AuthnNameIDFormat: saml.PersistentNameIDFormat, SignatureMethod: "http://www.w3.org/2001/04/xmldsig-more#rsa-sha256",
	}}, nil
}

func readSAMLMetadata(ctx context.Context, cfg SAMLConfig) ([]byte, error) {
	if cfg.IDPMetadataXML != "" {
		return []byte(cfg.IDPMetadataXML), nil
	}
	if cfg.IDPMetadataFile != "" {
		return os.ReadFile(cfg.IDPMetadataFile)
	}
	if cfg.IDPMetadataURL == "" {
		return nil, errors.New("SAML needs the identity provider's metadata address or file")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.IDPMetadataURL, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach identity provider: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("identity provider metadata answered %d", res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, 4<<20))
}

// Label is the sign-in button's text.
func (m *SAML) Label() string { return m.cfg.Label }

// Metadata is what the identity provider needs to know about this server.
func (m *SAML) Metadata() ([]byte, error) {
	sp := m.provider()
	return xml.MarshalIndent(sp.Metadata(), "", "  ")
}

// Start returns where to send the browser, and the request ID to remember in a cookie.
func (m *SAML) Start(ctx context.Context) (redirect, requestID string, err error) {
	m.refresh(ctx)
	sp := m.provider()
	req, err := sp.MakeAuthenticationRequest(sp.GetSSOBindingLocation(saml.HTTPRedirectBinding), saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		return "", "", err
	}
	target, err := req.Redirect("", &sp)
	if err != nil {
		return "", "", err
	}
	return target.String(), req.ID, nil
}

// Finish checks the provider's signed answer, which must respond to requestID, and signs the person in.
// Tying it to this browser's request means a captured or unsolicited assertion can't be used.
func (m *SAML) Finish(ctx context.Context, r *http.Request, requestID string, client Client) (User, string, error) {
	if err := r.ParseForm(); err != nil {
		return User{}, "", fmt.Errorf("read SAML response: %w", err)
	}
	sp := m.provider()
	assertion, err := sp.ParseResponse(r, []string{requestID})
	if err != nil {
		var invalid *saml.InvalidResponseError
		if errors.As(err, &invalid) {
			return User{}, "", fmt.Errorf("invalid SAML response: %w", invalid.PrivateErr)
		}
		return User{}, "", err
	}
	if assertion.Subject == nil || assertion.Subject.NameID == nil || assertion.Subject.NameID.Value == "" {
		return User{}, "", errors.New("the SAML response names nobody")
	}
	// A transient name is different each time, so it can't identify a returning person.
	if assertion.Subject.NameID.Format == string(saml.TransientNameIDFormat) {
		return User{}, "", errors.New("the identity provider sent a transient name ID; configure a persistent one")
	}
	values := map[string]string{}
	all := map[string][]string{}
	for _, statement := range assertion.AttributeStatements {
		for _, attr := range statement.Attributes {
			for _, v := range attr.Values {
				all[strings.ToLower(attr.Name)] = append(all[strings.ToLower(attr.Name)], v.Value)
			}
			if len(attr.Values) > 0 {
				values[strings.ToLower(attr.Name)], values[strings.ToLower(attr.FriendlyName)] = attr.Values[0].Value, attr.Values[0].Value
			}
		}
	}
	first := func(names ...string) string {
		for _, name := range names {
			if v := values[name]; v != "" {
				return v
			}
		}
		return ""
	}
	nameID := assertion.Subject.NameID.Value
	email := first("email", "mail", "emailaddress", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress")
	username := first("username", "uid", "samaccountname", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name")
	if username == "" && email == "" {
		username = nameID
	}
	name := first("displayname", "cn", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/displayname", "http://schemas.microsoft.com/identity/claims/displayname")
	if name == "" {
		name = strings.TrimSpace(first("givenname", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/givenname") + " " + first("sn", "surname", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/surname"))
	}
	profile := externalProfile{
		Tenant: m.cfg.TenantName, Subject: "saml|" + sp.IDPMetadata.EntityID + "|" + nameID, Username: username, Email: email,
		Name: name, Role: m.cfg.DefaultRole, Source: "saml",
	}
	who := signInPerson{Username: first("username", "uid", "samaccountname", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name")}
	for _, claim := range samlGroupClaims {
		who.Groups = append(who.Groups, all[claim]...)
	}
	// With too many groups to list, Microsoft sends a link instead, and deciding without them would be wrong.
	_, who.GroupsMissing = all["http://schemas.microsoft.com/claims/groups.link"]
	access, err := m.svc.accessFor(ctx, who, profile)
	if err != nil {
		return User{}, "", err
	}
	scim, err := m.svc.provisioned(ctx, profile)
	if err != nil {
		return User{}, "", err
	}
	if len(access) == 0 && !scim {
		if err := m.svc.withdrawAccess(ctx, profile, client); err != nil {
			return User{}, "", err
		}
		return User{}, "", ErrNoSignInAccess
	}
	if scim {
		profile.Role = "viewer"
	} else {
		profile.Tenant, profile.Role = access[0].TenantName, access[0].Role
	}
	user, err := m.svc.provisionExternal(ctx, profile, client)
	if err != nil {
		return User{}, "", err
	}
	user, err = m.svc.syncAccess(ctx, user, access, client)
	if err != nil {
		return User{}, "", err
	}
	session, err := m.svc.startSession(ctx, user, client, "saml")
	if err != nil {
		return User{}, "", err
	}
	m.noteSuccess(user.Username)
	return user, session, nil
}
