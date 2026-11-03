package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"math/big"
	"net"
	"os"
	"strings"
	"time"
)

// runCert makes a self-signed certificate, so HTTPS works before a real certificate is available.
func runCert(args []string) error {
	if len(args) == 0 || args[0] != "generate" {
		return errors.New("usage: nocone cert generate --host NAME[,NAME] --cert FILE --key FILE")
	}
	flags := flag.NewFlagSet("cert generate", flag.ContinueOnError)
	hosts := flags.String("host", "localhost", "names and addresses, separated by commas")
	certPath := flags.String("cert", "", "certificate file to write")
	keyPath := flags.String("key", "", "private key file to write")
	days := flags.Int("days", 825, "days the certificate is valid")
	useRSA := flags.Bool("rsa", false, "make an RSA key, which SAML signing needs")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *certPath == "" || *keyPath == "" {
		return errors.New("--cert and --key are required")
	}
	var key crypto.Signer
	var err error
	if *useRSA {
		key, err = rsa.GenerateKey(rand.Reader, 3072)
	} else {
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	names := strings.Split(*hosts, ",")
	template := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0], Organization: []string{"NOCOne self-signed"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(0, 0, *days),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, name := range names {
		if ip := net.ParseIP(strings.TrimSpace(name)); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else {
			template.DNSNames = append(template.DNSNames, strings.TrimSpace(name))
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, key.Public(), key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(*certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return err
	}
	fmt.Printf("Wrote %s and %s. Browsers will warn about a self-signed certificate; replace it with a real one for production.\n", *certPath, *keyPath)
	return nil
}
