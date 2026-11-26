package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/capture"
	"github.com/Pingomni/nocone/internal/collector"
	"github.com/Pingomni/nocone/internal/config"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/netbox"
	"github.com/Pingomni/nocone/internal/profile"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
	"github.com/Pingomni/nocone/internal/support"
)

func runProfile(args []string) error {
	if len(args) == 0 || args[0] != "lint" {
		return errors.New("usage: nocone profile lint [DIRECTORY]")
	}
	var lib *profile.Library
	var err error
	if len(args) > 1 {
		lib, err = profile.LoadFS(os.DirFS(args[1]))
	} else {
		lib, err = profile.Load()
	}
	if err != nil {
		return err
	}
	problems := lib.Lint()
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d problem(s) found", len(problems))
	}
	fmt.Printf("%d profiles are valid.\n", len(lib.All()))
	return nil
}

// readSecret takes a community or password from standard input, so it never appears in the process list.
func readSecret(prompt string) (string, error) {
	fmt.Fprintln(os.Stderr, prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("read secret: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func runCapture(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("capture", flag.ContinueOnError)
	host := flags.String("host", "", "device address")
	port := flags.Int("port", 161, "SNMP port")
	version := flags.String("version", "2c", "SNMP version, 1 or 2c")
	outPath := flags.String("out", "", "file to write")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *host == "" || *outPath == "" {
		return errors.New("--host and --out are required")
	}
	community, err := readSecret("SNMP community:")
	if err != nil {
		return err
	}
	client, err := snmp.Dial(ctx, *host, *port, snmp.Credentials{Version: *version, Community: community}, snmp.Options{Timeout: 5 * time.Second, Retries: 2})
	if err != nil {
		return err
	}
	defer client.Close()
	out, err := os.Create(*outPath)
	if err != nil {
		return err
	}
	defer out.Close()
	n, err := capture.Record(client, capture.Roots, out)
	if err != nil {
		return err
	}
	fmt.Printf("Wrote %d values to %s. Identifying details were replaced, but review the file before sharing it.\n", n, *outPath)
	return nil
}

// runSupport writes the support file from the command line, for when the web app itself is the
// problem. It reads the database only.
func runSupport(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("support", flag.ContinueOnError)
	outPath := flags.String("out", "", "file to write, such as nocone-support.zip")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *outPath == "" {
		return errors.New("--out is required")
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
	out, err := os.OpenFile(*outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := support.Bundle(ctx, pool, out, support.Options{Settings: settingsFrom(cfg)}); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	fmt.Printf("Wrote %s. It holds the version, recorded errors, device models and how well each is read, and no passwords, device names or addresses. It is a zip of text files: read it before you send it.\n", *outPath)
	return nil
}

// runCollector needs no database, only an address for the server, and so suits a remote site.
func runCollector(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("collector", flag.ContinueOnError)
	server := flags.String("server", "", "NOCOne address, such as https://nocone.example.com")
	spool := flags.String("spool", "/var/lib/nocone/spool", "directory for results waiting to be sent")
	if err := flags.Parse(args); err != nil {
		return err
	}
	token := os.Getenv("NOCONE_COLLECTOR_TOKEN")
	if *server == "" || token == "" {
		return errors.New("--server and the NOCONE_COLLECTOR_TOKEN environment variable are required")
	}
	address, err := url.Parse(*server)
	if err != nil {
		return fmt.Errorf("--server: %w", err)
	}
	if address.Scheme != "https" && !(address.Scheme == "http" && address.Hostname() == "127.0.0.1") {
		return errors.New("--server must use https, because device credentials pass over this link")
	}
	library, err := profile.Load()
	if err != nil {
		return err
	}
	agent, err := collector.NewAgent(strings.TrimRight(*server, "/"), token, *spool, library, nil)
	if err != nil {
		return err
	}
	fmt.Println("Collector started.")
	agent.Run(ctx)
	return nil
}

// runNetBox adds what NetBox lists and NOCOne doesn't have. It's meant for a timer, so it reads its
// secrets from the environment and a file rather than asking.
func runNetBox(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "sync" {
		return errors.New("usage: nocone netbox sync --url URL --username ADMIN [--dry-run]")
	}
	flags := flag.NewFlagSet("netbox sync", flag.ContinueOnError)
	address := flags.String("url", "", "NetBox address")
	username := flags.String("username", "", "administrator recorded in the audit log")
	interval := flags.Int("interval", 60, "poll interval in seconds for new devices")
	dryRun := flags.Bool("dry-run", false, "only report what would be added")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	client, err := netbox.New(*address, os.Getenv("NOCONE_NETBOX_TOKEN"), nil)
	if err != nil {
		return err
	}
	listed, err := client.Devices(ctx)
	if err != nil {
		return err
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
	box, err := secret.New(cfg.SecretKey)
	if err != nil {
		return err
	}
	var user auth.User
	err = pool.QueryRow(ctx, `SELECT id::text, tenant_id::text, username FROM users WHERE username = $1 AND role = 'admin' AND disabled_at IS NULL`,
		auth.NormalizeUsername(*username)).Scan(&user.ID, &user.TenantID, &user.Username)
	if err != nil {
		return fmt.Errorf("find an administrator named %q: %w", *username, err)
	}
	store := device.NewStore(pool, box)
	var community string
	if !*dryRun {
		data, err := os.ReadFile(os.Getenv("NOCONE_NETBOX_COMMUNITY_FILE"))
		if err != nil {
			return fmt.Errorf("read the SNMP community from NOCONE_NETBOX_COMMUNITY_FILE: %w", err)
		}
		community = strings.TrimSpace(string(data))
	}
	existing, err := store.List(ctx, user.TenantID)
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(existing))
	for _, d := range existing {
		known[d.Host] = true
	}
	added, skipped := 0, 0
	for _, d := range listed {
		if known[d.Address] {
			skipped++
			continue
		}
		if *dryRun {
			fmt.Printf("Would add %s (%s)\n", d.Name, d.Address)
			added++
			continue
		}
		n := device.NewDevice{Host: d.Address, DisplayName: d.Name, PollInterval: *interval, SNMP: snmp.Credentials{Version: "2c", Community: community}}
		if err := n.Normalize(); err != nil {
			fmt.Printf("Skipped %s: %v\n", d.Name, err)
			continue
		}
		if _, err := store.Add(ctx, user, "", n); err != nil && !errors.Is(err, device.ErrDuplicate) {
			return fmt.Errorf("add %s: %w", d.Name, err)
		}
		added++
	}
	verb := "Added"
	if *dryRun {
		verb = "Would add"
	}
	fmt.Printf("%s %d, already here %d, of %d in NetBox.\n", verb, added, skipped, len(listed))
	return nil
}

func runDevice(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "add" {
		return errors.New("usage: nocone device add --username ADMIN --host ADDRESS")
	}
	flags := flag.NewFlagSet("device add", flag.ContinueOnError)
	username := flags.String("username", "", "administrator recorded in the audit log")
	host := flags.String("host", "", "device address")
	port := flags.Int("port", 161, "SNMP port")
	name := flags.String("name", "", "display name")
	version := flags.String("version", "2c", "SNMP version, 1 or 2c")
	interval := flags.Int("interval", 60, "poll interval in seconds")
	if err := flags.Parse(args[1:]); err != nil {
		return err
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
	box, err := secret.New(cfg.SecretKey)
	if err != nil {
		return err
	}
	var user auth.User
	err = pool.QueryRow(ctx, `SELECT id::text, tenant_id::text, username FROM users WHERE username = $1 AND role IN ('admin', 'operator') AND disabled_at IS NULL`,
		auth.NormalizeUsername(*username)).Scan(&user.ID, &user.TenantID, &user.Username)
	if err != nil {
		return fmt.Errorf("find an admin or operator named %q: %w", *username, err)
	}
	community, err := readSecret("SNMP community:")
	if err != nil {
		return err
	}
	n := device.NewDevice{Host: *host, Port: *port, DisplayName: *name, PollInterval: *interval, SNMP: snmp.Credentials{Version: *version, Community: community}}
	if err := n.Normalize(); err != nil {
		return err
	}
	d, err := device.NewStore(pool, box).Add(ctx, user, "cli", n)
	if err != nil {
		return err
	}
	fmt.Printf("Added %s with ID %s. Its credentials are stored encrypted.\n", d.Host, d.ID)
	return nil
}
