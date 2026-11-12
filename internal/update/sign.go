// Package update lets an installation bring itself up to date from the releases of a GitHub
// repository. A release is a .deb and a signature beside it. Only a package signed with the
// release key is ever installed, so the repository is where packages are fetched from, not what
// is trusted: someone who took over the repository still couldn't make an installation run their
// code.
package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// ReleaseKey is the public half of the key releases are signed with. The private half never
// leaves whoever publishes releases. Builds for another publisher replace it at build time.
var ReleaseKey = "maU69HRKeVAcp3JV9q1uZKVEl3i62FwgENi2Er3NDxw="

var (
	// ErrBadSignature means the package wasn't signed with the release key, or was changed since.
	ErrBadSignature = errors.New("the package isn't signed with this installation's release key")
	errBadKey       = errors.New("the release key isn't valid")
)

// message is what a signature covers: the version as well as the contents, so that a genuine
// older package can't be passed off as a newer one.
func message(version, digest string) []byte {
	return []byte("nocone-release-v1\n" + version + "\n" + digest + "\n")
}

func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// NewKey makes a release key pair, both halves in base64.
func NewKey() (private, public string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(priv.Seed()), base64.StdEncoding.EncodeToString(pub), nil
}

// PublicOf returns the public half of a private key.
func PublicOf(private string) (string, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(private))
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", errBadKey
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return base64.StdEncoding.EncodeToString(pub), nil
}

// Sign returns the signature of a package for a version, in base64.
func Sign(private, version, path string) (string, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(private))
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", errBadKey
	}
	if _, ok := ParseVersion(version); !ok {
		return "", fmt.Errorf("%q isn't a version such as 1.2.3", version)
	}
	digest, err := fileDigest(path)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), message(version, digest))
	return base64.StdEncoding.EncodeToString(sig), nil
}

// Verify checks that a package is the one the release key signed for this version.
func Verify(public, version, path, signature string) error {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(public))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return errBadKey
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrBadSignature
	}
	digest, err := fileDigest(path)
	if err != nil {
		return err
	}
	if !ed25519.Verify(ed25519.PublicKey(key), message(version, digest), sig) {
		return ErrBadSignature
	}
	return nil
}
