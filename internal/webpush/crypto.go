// Package webpush sends notifications to browsers and installed apps over the Web Push protocol:
// the message is encrypted for one browser (RFC 8291) and signed with this server's own key
// (VAPID, RFC 8292), then handed to the browser maker's push service, which can deliver it but
// not read it.
package webpush

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/url"
	"time"
)

var b64 = base64.RawURLEncoding

// decode accepts base64 with or without padding, in either alphabet: browsers differ.
func decode(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
		if out, err := enc.DecodeString(s); err == nil {
			return out, nil
		}
	}
	return nil, errors.New("not base64")
}

const recordSize = 4096

// maxPayload is what fits one record with its padding byte and authentication tag.
const maxPayload = recordSize - 86 - 1 - 16

// encrypt seals a payload for the browser that holds the private half of p256dh, as the
// "aes128gcm" content coding. Only that browser can open it.
func encrypt(payload, p256dh, auth []byte) ([]byte, error) {
	if len(payload) > maxPayload {
		return nil, errors.New("the notification is too long")
	}
	if len(auth) != 16 {
		return nil, errors.New("the subscription's secret is the wrong length")
	}
	curve := ecdh.P256()
	theirs, err := curve.NewPublicKey(p256dh)
	if err != nil {
		return nil, errors.New("the subscription's key isn't valid")
	}
	ours, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := ours.ECDH(theirs)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return seal(payload, p256dh, auth, ours.PublicKey().Bytes(), shared, salt)
}

func seal(payload, theirPublic, auth, ourPublic, shared, salt []byte) ([]byte, error) {
	info := append(append([]byte("WebPush: info\x00"), theirPublic...), ourPublic...)
	prk, err := hkdf.Extract(sha256.New, shared, auth)
	if err != nil {
		return nil, err
	}
	ikm, err := hkdf.Expand(sha256.New, prk, string(info), 32)
	if err != nil {
		return nil, err
	}
	key, nonce, err := contentKeys(ikm, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// Header: salt, record size, then our public key, which the browser needs to derive the secret.
	out := make([]byte, 0, 86+len(payload)+17)
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(ourPublic)))
	out = append(out, ourPublic...)
	// 0x02 marks the last record.
	return gcm.Seal(out, nonce, append(append([]byte{}, payload...), 2), nil), nil
}

func contentKeys(ikm, salt []byte) (key, nonce []byte, err error) {
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, nil, err
	}
	if key, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16); err != nil {
		return nil, nil, err
	}
	nonce, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	return key, nonce, err
}

// newKey makes this server's signing key. It returns the private key for storage and the public
// key in the form browsers take when they subscribe.
func newKey() (private []byte, public string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	private, err = x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, "", err
	}
	point, err := key.PublicKey.ECDH()
	if err != nil {
		return nil, "", err
	}
	return private, b64.EncodeToString(point.Bytes()), nil
}

// authorization builds the VAPID header that proves to the push service which server is sending.
func authorization(private []byte, public, endpoint, subject string, now time.Time) (string, error) {
	key, err := x509.ParseECPrivateKey(private)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	header := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, err := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": now.Add(12 * time.Hour).Unix(), "sub": subject})
	if err != nil {
		return "", err
	}
	signed := header + "." + b64.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	// The signature is the two numbers side by side, 32 bytes each, not the ASN.1 form.
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + signed + "." + b64.EncodeToString(sig) + ", k=" + public, nil
}
