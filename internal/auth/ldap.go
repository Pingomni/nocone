package auth

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
)

const (
	ldapSubjectPrefix = "ldap|"
	ldapTimeout       = 10 * time.Second
	// DefaultLDAPFilter finds a person by the names used in Active Directory and in OpenLDAP.
	DefaultLDAPFilter = "(&(objectClass=person)(|(sAMAccountName={username})(userPrincipalName={username})(uid={username})))"
	// LDAPRoleNone refuses people who aren't in a mapped group.
	LDAPRoleNone = "none"
)

// ErrDirectoryUnavailable means the directory couldn't give an answer, which says nothing about the password.
var ErrDirectoryUnavailable = errors.New("directory unavailable")

// LDAPConfig describes a directory to sign in against.
type LDAPConfig struct {
	URL                       string // ldaps://, or ldap:// with StartTLS or on the loopback address
	StartTLS                  bool
	CAFile                    string // trusts this CA as well as the system's
	CAPEM                     string // the same, given directly
	BindDN, BindPassword      string // the account used for searching
	BaseDN, UserFilter        string // {username} in the filter is replaced, safely escaped
	AdminGroup, OperatorGroup string // group DNs that give these roles
	DefaultRole               string // for people in neither group: viewer unless set, or LDAPRoleNone
	TenantName                string
}

// LDAP signs people in against a directory, such as Active Directory.
type LDAP struct {
	svc *Service
	cfg LDAPConfig
	tls *tls.Config
}

// UseLDAP turns on directory sign-in, or off with nil. It takes effect at once.
func (s *Service) UseLDAP(l *LDAP) { s.ldap.Store(l) }

// NewLDAP checks a directory's settings. It doesn't connect, so that a directory outage can't stop the server starting.
func NewLDAP(svc *Service, cfg LDAPConfig) (*LDAP, error) {
	address, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("directory address: %w", err)
	}
	host := address.Hostname()
	ip := net.ParseIP(host)
	loopback := ip != nil && ip.IsLoopback()
	switch {
	case address.Scheme == "ldaps":
	case address.Scheme == "ldap" && (cfg.StartTLS || loopback):
	default:
		return nil, errors.New("the directory address must be ldaps://, or ldap:// with StartTLS, because passwords pass over this link")
	}
	if cfg.BaseDN == "" {
		return nil, errors.New("the directory needs a base DN")
	}
	if cfg.UserFilter == "" {
		cfg.UserFilter = DefaultLDAPFilter
	}
	if !strings.Contains(cfg.UserFilter, "{username}") {
		return nil, errors.New("the directory user filter must contain {username}")
	}
	if cfg.DefaultRole == "" {
		cfg.DefaultRole = "viewer"
	}
	if cfg.DefaultRole != LDAPRoleNone && !validRole(cfg.DefaultRole) {
		return nil, fmt.Errorf("unknown default role %q", cfg.DefaultRole)
	}
	settings := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if cfg.CAFile != "" || cfg.CAPEM != "" {
		pem := []byte(cfg.CAPEM)
		if cfg.CAFile != "" {
			var err error
			if pem, err = os.ReadFile(cfg.CAFile); err != nil {
				return nil, fmt.Errorf("read directory CA: %w", err)
			}
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("the directory CA file holds no certificates")
		}
		settings.RootCAs = pool
	}
	return &LDAP{svc: svc, cfg: cfg, tls: settings}, nil
}

// Check connects and signs in as the search account, to prove the settings work.
func (l *LDAP) Check() error {
	conn, err := l.connect()
	if err != nil {
		return err
	}
	defer conn.Close()
	return l.bindService(conn)
}

func (l *LDAP) connect() (*ldap.Conn, error) {
	conn, err := ldap.DialURL(l.cfg.URL, ldap.DialWithDialer(&net.Dialer{Timeout: ldapTimeout}), ldap.DialWithTLSConfig(l.tls))
	if err != nil {
		return nil, err
	}
	conn.SetTimeout(ldapTimeout)
	if l.cfg.StartTLS {
		if err := conn.StartTLS(l.tls); err != nil {
			conn.Close()
			return nil, err
		}
	}
	return conn, nil
}

// bindService signs in as the search account, or stays anonymous if none is set.
func (l *LDAP) bindService(conn *ldap.Conn) error {
	if l.cfg.BindDN == "" {
		return conn.UnauthenticatedBind("")
	}
	return conn.Bind(l.cfg.BindDN, l.cfg.BindPassword)
}

// authenticate checks a password against the directory and returns the matching account.
func (l *LDAP) authenticate(ctx context.Context, username, password string, client Client) (User, error) {
	// A directory treats an empty password as an anonymous bind, which succeeds without proving anything.
	if password == "" {
		return User{}, ErrInvalidCredentials
	}
	unavailable := func(step string, err error) (User, error) {
		slog.Error("directory sign-in", "step", step, "error", err)
		return User{}, ErrDirectoryUnavailable
	}
	conn, err := l.connect()
	if err != nil {
		return unavailable("connect", err)
	}
	defer conn.Close()
	if err := l.bindService(conn); err != nil {
		return unavailable("search account", err)
	}
	found, err := conn.Search(ldap.NewSearchRequest(l.cfg.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 2, int(ldapTimeout.Seconds()), false,
		strings.ReplaceAll(l.cfg.UserFilter, "{username}", ldap.EscapeFilter(username)),
		[]string{"displayName", "cn", "mail", "objectGUID", "entryUUID"}, nil))
	// Two matches are as bad as none: there's no telling who this is.
	if ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) || (err == nil && len(found.Entries) != 1) {
		return User{}, ErrInvalidCredentials
	}
	if err != nil {
		return unavailable("search", err)
	}
	entry := found.Entries[0]
	if err := conn.Bind(entry.DN, password); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return User{}, ErrInvalidCredentials
		}
		return unavailable("check password", err)
	}
	if err := l.bindService(conn); err != nil {
		return unavailable("search account", err)
	}
	role, err := l.roleOf(conn, entry.DN)
	if err != nil {
		return unavailable("read groups", err)
	}
	if role == LDAPRoleNone {
		return User{}, ErrInvalidCredentials
	}
	name := entry.GetAttributeValue("displayName")
	if name == "" {
		name = entry.GetAttributeValue("cn")
	}
	user, err := l.svc.provisionExternal(ctx, externalProfile{
		Tenant: l.cfg.TenantName, Subject: ldapSubjectPrefix + stableID(entry), Username: username,
		Email: entry.GetAttributeValue("mail"), Name: name, Role: role, Source: "ldap", SyncRole: true,
	}, client)
	if errors.Is(err, ErrSSOConflict) {
		slog.Warn("directory sign-in refused: a local account already has this username", "username", username)
		return User{}, ErrInvalidCredentials
	}
	return user, err
}

// stableID identifies an entry even after it's renamed or moved, where the directory offers that.
func stableID(entry *ldap.Entry) string {
	if raw := entry.GetRawAttributeValue("objectGUID"); len(raw) > 0 {
		return hex.EncodeToString(raw)
	}
	if id := entry.GetAttributeValue("entryUUID"); id != "" {
		return id
	}
	return strings.ToLower(entry.DN)
}

func (l *LDAP) roleOf(conn *ldap.Conn, dn string) (string, error) {
	for _, mapping := range []struct{ group, role string }{{l.cfg.AdminGroup, "admin"}, {l.cfg.OperatorGroup, "operator"}} {
		if mapping.group == "" {
			continue
		}
		member, err := l.inGroup(conn, mapping.group, dn)
		if err != nil {
			return "", err
		}
		if member {
			return mapping.role, nil
		}
	}
	return l.cfg.DefaultRole, nil
}

// inGroup also finds nested membership on Active Directory, through its chain matching rule.
// Other directories ignore that clause.
func (l *LDAP) inGroup(conn *ldap.Conn, group, dn string) (bool, error) {
	safe := ldap.EscapeFilter(dn)
	res, err := conn.Search(ldap.NewSearchRequest(group, ldap.ScopeBaseObject, ldap.NeverDerefAliases, 1, int(ldapTimeout.Seconds()), false,
		fmt.Sprintf("(|(member=%s)(uniqueMember=%s)(member:1.2.840.113556.1.4.1941:=%s))", safe, safe, safe), []string{"dn"}, nil))
	if ldap.IsErrorWithCode(err, ldap.LDAPResultNoSuchObject) {
		slog.Warn("directory group not found", "group", group)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(res.Entries) > 0, nil
}
