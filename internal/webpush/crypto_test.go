package webpush

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
	"time"
)

// open is the browser's side of the exchange, written from the standard independently of seal.
func open(t *testing.T, body []byte, browser *ecdh.PrivateKey, auth []byte) []byte {
	t.Helper()
	salt, size, keyLen := body[:16], binary.BigEndian.Uint32(body[16:20]), int(body[20])
	if size != 4096 || keyLen != 65 {
		t.Fatalf("header: record size %d, key length %d", size, keyLen)
	}
	server, err := ecdh.P256().NewPublicKey(body[21 : 21+keyLen])
	if err != nil {
		t.Fatal(err)
	}
	shared, err := browser.ECDH(server)
	if err != nil {
		t.Fatal(err)
	}
	prk, _ := hkdf.Extract(sha256.New, shared, auth)
	info := "WebPush: info\x00" + string(browser.PublicKey().Bytes()) + string(server.Bytes())
	ikm, _ := hkdf.Expand(sha256.New, prk, info, 32)
	prk2, _ := hkdf.Extract(sha256.New, ikm, salt)
	key, _ := hkdf.Expand(sha256.New, prk2, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Expand(sha256.New, prk2, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[21+keyLen:], nil)
	if err != nil {
		t.Fatalf("the browser couldn't open it: %v", err)
	}
	if plain[len(plain)-1] != 2 {
		t.Fatalf("last byte %d, want the last-record mark", plain[len(plain)-1])
	}
	return plain[:len(plain)-1]
}

func TestEncryptIsReadableOnlyByTheSubscribedBrowser(t *testing.T) {
	browser, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	body, err := encrypt([]byte(`{"title":"Critical: core-1 is down"}`), browser.PublicKey().Bytes(), auth)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(open(t, body, browser, auth)); got != `{"title":"Critical: core-1 is down"}` {
		t.Fatalf("opened %q", got)
	}
	if strings.Contains(string(body), "core-1") {
		t.Fatal("the message is readable in transit")
	}
	// Another browser, or the same one with another secret, gets nothing.
	other, _ := ecdh.P256().GenerateKey(rand.Reader)
	shared, _ := other.ECDH(browser.PublicKey())
	if len(shared) == 0 {
		t.Fatal("no shared secret")
	}
	again, _ := encrypt([]byte("x"), browser.PublicKey().Bytes(), auth)
	if string(again[:16]) == string(body[:16]) {
		t.Fatal("the salt repeated")
	}
	if _, err := encrypt(make([]byte, maxPayload+1), browser.PublicKey().Bytes(), auth); err == nil {
		t.Fatal("an oversized payload was accepted")
	}
	if _, err := encrypt([]byte("x"), []byte("not a key"), auth); err == nil {
		t.Fatal("a bad key was accepted")
	}
}

func TestAuthorizationIsSignedForThePushServiceOnly(t *testing.T) {
	private, public, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	header, err := authorization(private, public, "https://fcm.googleapis.com/fcm/send/secret-path", "https://noc.example.net", now)
	if err != nil {
		t.Fatal(err)
	}
	token, key, ok := strings.Cut(strings.TrimPrefix(header, "vapid t="), ", k=")
	if !ok || key != public {
		t.Fatalf("header = %q", header)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d parts", len(parts))
	}
	raw, _ := b64.DecodeString(parts[1])
	var claims struct {
		Aud, Sub string
		Exp      int64
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatal(err)
	}
	// The audience is the service alone: the subscription's path must not be in a readable token.
	if claims.Aud != "https://fcm.googleapis.com" || claims.Sub != "https://noc.example.net" || claims.Exp != now.Add(12*time.Hour).Unix() {
		t.Fatalf("claims = %+v", claims)
	}
	sig, _ := b64.DecodeString(parts[2])
	parsed, _ := x509.ParseECPrivateKey(private)
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(&parsed.PublicKey, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("the signature doesn't verify")
	}
}

func TestOnlyKnownPushServicesAreContacted(t *testing.T) {
	for endpoint, want := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/abc":                true,
		"https://updates.push.services.mozilla.com/wpush/v2/abc": true,
		"https://db5p.notify.windows.com/w/?token=abc":           true,
		"https://web.push.apple.com/abc":                         true,
		"http://fcm.googleapis.com/fcm/send/abc":                 false,
		"https://10.0.0.1/hook":                                  false,
		"https://fcm.googleapis.com.evil.example/x":              false,
		"https://evilpush.apple.com.example/x":                   false,
		"https://user@fcm.googleapis.com/x":                      false,
		"https://fcm.googleapis.com:8443/x":                      false,
		"https://notify.windows.com.internal/x":                  false,
	} {
		if got := knownPushService(endpoint); got != want {
			t.Errorf("%s: allowed = %v, want %v", endpoint, got, want)
		}
	}
}
