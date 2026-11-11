package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Pingomni/nocone/internal/branding"
)

const (
	totpPeriod  = 30
	totpDigits  = 6
	totpSkew    = 1 // accept one step either side, for clock drift
	recoveryLen = 10
)

var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func newTOTPSecret() ([]byte, error) {
	secret := make([]byte, 20)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("read secret: %w", err)
	}
	return secret, nil
}

// totpCode computes the RFC 6238 code for a time step.
func totpCode(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, value%1_000_000)
}

// matchTOTP returns the time step a code belongs to, if it is valid and newer than lastStep.
// Refusing older steps means a code can't be replayed after it has been used.
func matchTOTP(secret []byte, code string, lastStep int64, now time.Time) (int64, bool) {
	if len(code) != totpDigits {
		return 0, false
	}
	current := now.Unix() / totpPeriod
	for step := current - totpSkew; step <= current+totpSkew; step++ {
		if step > lastStep && subtle.ConstantTimeCompare([]byte(totpCode(secret, step)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

func totpURI(username string, secret []byte) string {
	label := url.PathEscape(branding.Name() + ":" + username)
	values := url.Values{"secret": {totpEncoding.EncodeToString(secret)}, "issuer": {branding.Name()}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/" + label + "?" + values.Encode()
}

// newRecoveryCode returns a readable one-time code such as "K7QM2-XW9TD".
func newRecoveryCode() (string, error) {
	const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	raw := make([]byte, recoveryLen)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("read recovery code: %w", err)
	}
	var b strings.Builder
	for i, v := range raw {
		if i == recoveryLen/2 {
			b.WriteByte('-')
		}
		b.WriteByte(alphabet[int(v)%len(alphabet)])
	}
	return b.String(), nil
}

func normalizeCode(code string) string {
	return strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(code))
}
