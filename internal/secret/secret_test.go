package secret

import (
	"bytes"
	"testing"
)

func TestSealOpen(t *testing.T) {
	box, err := New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal([]byte("community"), "device-1")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("community")) {
		t.Fatal("plaintext visible in sealed value")
	}
	plain, err := box.Open(sealed, "device-1")
	if err != nil || string(plain) != "community" {
		t.Fatalf("open: %q %v", plain, err)
	}
	if _, err := box.Open(sealed, "device-2"); err == nil {
		t.Fatal("opened with the wrong context")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := box.Open(sealed, "device-1"); err == nil {
		t.Fatal("opened a tampered value")
	}
	if _, err := New([]byte("short")); err == nil {
		t.Fatal("accepted a short key")
	}
}
