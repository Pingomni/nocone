package auth

import (
	"testing"
	"time"
)

// The SHA-1 vectors from RFC 6238, appendix B, truncated to 6 digits.
func TestTOTPMatchesRFC6238(t *testing.T) {
	secret := []byte("12345678901234567890")
	cases := []struct {
		at   int64
		want string
	}{{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"}, {1234567890, "005924"}, {2000000000, "279037"}, {20000000000, "353130"}}
	for _, c := range cases {
		if got := totpCode(secret, c.at/totpPeriod); got != c.want {
			t.Fatalf("at %d: got %s want %s", c.at, got, c.want)
		}
	}
}

func TestMatchTOTPWindowAndReplay(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1_700_000_000, 0)
	step := now.Unix() / totpPeriod
	if got, ok := matchTOTP(secret, totpCode(secret, step), 0, now); !ok || got != step {
		t.Fatalf("current code rejected: %d %v", got, ok)
	}
	if _, ok := matchTOTP(secret, totpCode(secret, step-1), 0, now); !ok {
		t.Fatal("previous step should be allowed for clock drift")
	}
	if _, ok := matchTOTP(secret, totpCode(secret, step-2), 0, now); ok {
		t.Fatal("code too old was accepted")
	}
	if _, ok := matchTOTP(secret, totpCode(secret, step), step, now); ok {
		t.Fatal("a used code was accepted again")
	}
	if _, ok := matchTOTP(secret, "12345", 0, now); ok {
		t.Fatal("short code accepted")
	}
}
