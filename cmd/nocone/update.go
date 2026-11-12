package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Pingomni/nocone/internal/buildinfo"
	"github.com/Pingomni/nocone/internal/update"
)

// runUpdate is for the machine itself: "check" for anyone, "apply" for the root helper.
func runUpdate(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nocone update check | apply")
	}
	switch args[0] {
	case "check":
		release, err := update.SourceFromEnv(&http.Client{Timeout: 30 * time.Second}).Latest(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("installed %s, latest %s", buildinfo.Version, release.Version)
		if !release.Installable {
			fmt.Print(" (no signed package for this system)")
		}
		fmt.Println()
		return nil
	case "apply":
		return update.Apply(ctx, buildinfo.Version)
	}
	return errors.New("usage: nocone update check | apply")
}

// runRelease is for whoever publishes releases: it makes the key and signs packages with it.
func runRelease(args []string) error {
	usage := errors.New("usage: nocone release keygen | public | sign --version X.Y.Z --package FILE [--out FILE]    reads the key from NOCONE_RELEASE_KEY or NOCONE_RELEASE_KEY_FILE")
	if len(args) == 0 {
		return usage
	}
	key := func() (string, error) {
		if k := os.Getenv("NOCONE_RELEASE_KEY"); k != "" {
			return k, nil
		}
		path := os.Getenv("NOCONE_RELEASE_KEY_FILE")
		if path == "" {
			return "", errors.New("set NOCONE_RELEASE_KEY_FILE to the file holding the release key")
		}
		data, err := os.ReadFile(path)
		return strings.TrimSpace(string(data)), err
	}
	switch args[0] {
	case "keygen":
		flags := flag.NewFlagSet("release keygen", flag.ContinueOnError)
		out := flags.String("out", "", "file to write the private key to")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *out == "" {
			return errors.New("usage: nocone release keygen --out FILE")
		}
		private, public, err := update.NewKey()
		if err != nil {
			return err
		}
		// Never over an existing key: releases signed with it would stop being installable.
		f, err := os.OpenFile(*out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err := f.WriteString(private + "\n"); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		fmt.Println(public)
		return nil
	case "public":
		private, err := key()
		if err != nil {
			return err
		}
		public, err := update.PublicOf(private)
		if err != nil {
			return err
		}
		fmt.Println(public)
		return nil
	case "sign":
		flags := flag.NewFlagSet("release sign", flag.ContinueOnError)
		version := flags.String("version", "", "the version the package is, as 1.2.3")
		pkg := flags.String("package", "", "the .deb to sign")
		out := flags.String("out", "", "where to write the signature; the package's name with .sig by default")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *version == "" || *pkg == "" {
			return usage
		}
		private, err := key()
		if err != nil {
			return err
		}
		signature, err := update.Sign(private, *version, *pkg)
		if err != nil {
			return err
		}
		// Refuse to publish what installations would refuse to install.
		public, _ := update.PublicOf(private)
		if public != update.ReleaseKey {
			return errors.New("this key isn't the one this build trusts, so installations would refuse the package")
		}
		if *out == "" {
			*out = *pkg + ".sig"
		}
		return os.WriteFile(*out, []byte(signature+"\n"), 0o644)
	}
	return usage
}
