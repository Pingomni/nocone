package auth

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/crewjam/saml"
)

const (
	samlRefreshEvery = 6 * time.Hour
	samlRefreshRetry = 10 * time.Minute
	samlRefreshWait  = 5 * time.Second
)

// SAMLAttempt is how one sign-in through the provider went.
type SAMLAttempt struct {
	At     time.Time `json:"at"`
	User   string    `json:"user,omitempty"`
	Reason string    `json:"reason,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// SAMLInfo is what a platform administrator sees about the provider.
type SAMLInfo struct {
	EntityID    string       `json:"entity_id"`
	SignInURL   string       `json:"sign_in_url"`
	CertExpires *time.Time   `json:"cert_expires,omitempty"`
	ReadAt      time.Time    `json:"read_at"`
	FromAddress bool         `json:"from_address"`
	RefreshFail string       `json:"refresh_error,omitempty"`
	LastSuccess *SAMLAttempt `json:"last_success,omitempty"`
	LastFailure *SAMLAttempt `json:"last_failure,omitempty"`
}

// parseSAMLMetadata reads the metadata, and refuses any that couldn't sign anyone in.
func parseSAMLMetadata(raw []byte) (*saml.EntityDescriptor, error) {
	var metadata saml.EntityDescriptor
	// Some providers' files start with a byte order mark.
	if err := xml.Unmarshal(bytes.TrimPrefix(bytes.TrimSpace(raw), []byte("\xef\xbb\xbf")), &metadata); err != nil {
		return nil, fmt.Errorf("read identity provider metadata: %w", err)
	}
	if len(metadata.IDPSSODescriptors) == 0 {
		return nil, errors.New("the metadata doesn't describe an identity provider")
	}
	if metadata.EntityID == "" {
		return nil, errors.New("the metadata gives no entity ID")
	}
	if target, err := url.Parse(samlSignInURL(&metadata)); err != nil || target.Host == "" {
		return nil, errors.New("the metadata gives no sign-in address for the HTTP-Redirect binding")
	}
	certs, err := samlSigningCerts(&metadata)
	if err != nil {
		return nil, err
	}
	if len(certs) == 0 {
		return nil, errors.New("the metadata has no signing certificate, so answers couldn't be checked")
	}
	return &metadata, nil
}

func samlSignInURL(m *saml.EntityDescriptor) string {
	for _, d := range m.IDPSSODescriptors {
		for _, s := range d.SingleSignOnServices {
			if s.Binding == saml.HTTPRedirectBinding {
				return s.Location
			}
		}
	}
	return ""
}

var blanks = regexp.MustCompile(`\s+`)

func samlSigningCerts(m *saml.EntityDescriptor) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	for _, d := range m.IDPSSODescriptors {
		for _, k := range d.KeyDescriptors {
			if k.Use != "" && k.Use != "signing" {
				continue
			}
			for _, c := range k.KeyInfo.X509Data.X509Certificates {
				der, err := base64.StdEncoding.DecodeString(blanks.ReplaceAllString(c.Data, ""))
				if err != nil {
					return nil, errors.New("the metadata's signing certificate can't be read")
				}
				cert, err := x509.ParseCertificate(der)
				if err != nil {
					return nil, errors.New("the metadata's signing certificate can't be read")
				}
				out = append(out, cert)
			}
		}
	}
	return out, nil
}

// Info describes the provider and how recent sign-ins went.
func (m *SAML) Info() SAMLInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	info := SAMLInfo{EntityID: m.sp.IDPMetadata.EntityID, SignInURL: samlSignInURL(m.sp.IDPMetadata), ReadAt: m.readAt, FromAddress: m.fromAddress(), RefreshFail: m.refreshErr, LastSuccess: m.success, LastFailure: m.failure}
	// Several certificates overlap while a provider changes over, and the one that lasts longest decides.
	if certs, err := samlSigningCerts(m.sp.IDPMetadata); err == nil {
		for _, c := range certs {
			if info.CertExpires == nil || c.NotAfter.After(*info.CertExpires) {
				until := c.NotAfter
				info.CertExpires = &until
			}
		}
	}
	return info
}

func (m *SAML) fromAddress() bool {
	return m.cfg.IDPMetadataXML == "" && m.cfg.IDPMetadataFile == "" && m.cfg.IDPMetadataURL != ""
}

// provider returns the settings to use now.
func (m *SAML) provider() saml.ServiceProvider {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sp
}

// refresh reads the provider's metadata again when it's old. Providers replace their signing
// certificates, and sign-in would stop working when they do.
func (m *SAML) refresh(ctx context.Context) {
	m.mu.Lock()
	if !m.fromAddress() || time.Now().Before(m.nextRead) {
		m.mu.Unlock()
		return
	}
	m.nextRead = time.Now().Add(samlRefreshRetry) // so that only one sign-in waits for it
	entity := m.sp.IDPMetadata.EntityID
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, samlRefreshWait)
	defer cancel()
	metadata, err := func() (*saml.EntityDescriptor, error) {
		raw, err := readSAMLMetadata(ctx, m.cfg)
		if err != nil {
			return nil, err
		}
		return parseSAMLMetadata(raw)
	}()
	// Accounts are linked under the entity ID, so another one is another provider.
	if err == nil && metadata.EntityID != entity {
		err = fmt.Errorf("the metadata is now of %q; save the settings again if that's right", truncate(metadata.EntityID, 200))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.refreshErr = err.Error()
		slog.Warn("refresh SAML metadata", "error", err)
		return
	}
	m.sp.IDPMetadata, m.readAt, m.refreshErr, m.nextRead = metadata, time.Now(), "", time.Now().Add(samlRefreshEvery)
}

// NoteFailure keeps why the latest failed sign-in failed, for the settings page.
func (m *SAML) NoteFailure(err error) {
	reason, detail := samlReason(err), err.Error()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failure = &SAMLAttempt{At: time.Now(), Reason: reason, Detail: truncate(detail, 300)}
}

func (m *SAML) noteSuccess(user string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.success = &SAMLAttempt{At: time.Now(), User: user}
}

// ErrSAMLNoRequest is an answer to a sign-in this browser didn't start here.
var ErrSAMLNoRequest = errors.New("the browser sent no sign-in request cookie")

// samlReason says what an administrator can do about a failed sign-in.
func samlReason(err error) string {
	text := err.Error()
	has := func(parts ...string) bool {
		for _, p := range parts {
			if strings.Contains(text, p) {
				return true
			}
		}
		return false
	}
	switch {
	case errors.Is(err, ErrSSOConflict):
		return "A local account already has this username. Rename or delete it, then the person can sign in."
	case errors.Is(err, ErrNoSignInAccess):
		return "No access rule matches the person, and people without one are refused. Add a rule for them or one of their groups."
	case errors.Is(err, errGroupsMissing):
		return "The provider left out the person's groups because there are too many. In Entra, send only the groups assigned to the application."
	case errors.Is(err, ErrInvalidCredentials):
		return "The person's account here is disabled."
	case errors.Is(err, ErrSAMLNoRequest):
		return "The sign-in wasn't started from this server, or took longer than 10 minutes. Set the Sign on URL at the provider, so that its own tiles and test button start here."
	case has("AudienceRestriction", "audience restriction"):
		return "The Identifier (Entity ID) at the provider isn't the one shown here."
	case has("`Destination`", "Recipient is not"):
		return "The Reply URL at the provider isn't the one shown here."
	case has("expired", "not yet valid"):
		return "The answer was too old or not valid yet. Check that this server's clock is right."
	case has("issuer is not", "Issuer does not match"):
		return "The answer came from another provider than the metadata describes."
	case has("signature"):
		return "The answer's signature doesn't match the provider's certificate. Read the metadata again, as the certificate may have been replaced."
	case has("InResponseTo", "possible request IDs"):
		return "The answer belongs to another sign-in. Start again from the sign-in page."
	case has("SAML:2.0:status:", "status code"):
		return "The provider refused the sign-in. Check that the person is assigned to the application."
	case has("transient name"):
		return "The provider sends a name ID that changes every time. Set it to a persistent one."
	case has("no usable username", "names nobody"):
		return "The provider sent no name for the person. Check its claims."
	}
	return "The answer couldn't be used."
}
