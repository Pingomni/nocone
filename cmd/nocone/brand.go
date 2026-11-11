package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/config"
	"github.com/Pingomni/nocone/internal/db"
)

// runBrand sets how the installation presents itself, so an installer can brand it for a client
// before anyone signs in. Flags left out keep what is stored.
func runBrand(ctx context.Context, args []string) error {
	const usage = "usage: nocone brand show | nocone brand set [--name NAME] [--accent #RRGGBB] [--logo FILE] [--no-logo] [--login-note TEXT] [--support-url URL] | nocone brand reset"
	if len(args) == 0 {
		return errors.New(usage)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := branding.Load(ctx, pool); err != nil {
		return err
	}
	now := branding.Current()
	in := branding.Input{Accent: now.Accent, LoginNote: now.LoginNote, SupportURL: now.SupportURL}
	if now.Custom {
		in.Name = now.Name
	}
	switch args[0] {
	case "show":
	case "reset":
		in = branding.Input{RemoveLogo: true}
		if err := branding.Save(ctx, pool, in); err != nil {
			return err
		}
	case "set":
		flags := flag.NewFlagSet("brand set", flag.ContinueOnError)
		name := flags.String("name", in.Name, "product name shown in pages, messages and reports; empty for NOCOne")
		accent := flags.String("accent", in.Accent, "accent colour as #RRGGBB; empty for the default")
		logo := flags.String("logo", "", "PNG, JPEG or WebP file under 512 KB")
		noLogo := flags.Bool("no-logo", false, "remove the logo")
		note := flags.String("login-note", in.LoginNote, "a note shown on the sign-in page")
		support := flags.String("support-url", in.SupportURL, "where people get help: https://... or mailto:...")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		in = branding.Input{Name: *name, Accent: *accent, LoginNote: *note, SupportURL: *support, RemoveLogo: *noLogo}
		if *logo != "" {
			info, err := os.Stat(*logo)
			if err != nil {
				return err
			}
			if info.Size() > branding.MaxLogoBytes {
				return errors.New("the logo must be under 512 KB")
			}
			if in.Logo, err = os.ReadFile(*logo); err != nil {
				return err
			}
		}
		if err := branding.Save(ctx, pool, in); err != nil {
			return err
		}
	default:
		return errors.New(usage)
	}
	now = branding.Current()
	logo := "none"
	if now.HasLogo {
		logo = "set"
	}
	fmt.Printf("Name: %s\nAccent: %s\nLogo: %s\nSign-in note: %s\nHelp link: %s\n", now.Name, orDefault(now.Accent), logo, orNone(now.LoginNote), orNone(now.SupportURL))
	if args[0] != "show" {
		fmt.Println("A running server shows the change within a minute.")
	}
	return nil
}

func orDefault(s string) string {
	if s == "" {
		return "default"
	}
	return s
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
