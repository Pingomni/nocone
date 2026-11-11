package configbackup

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

type rulesFixture struct {
	pool    *pgxpool.Pool
	box     *secret.Box
	user    auth.User
	devices map[string]string
}

func rulesSetup(t *testing.T) rulesFixture {
	t.Helper()
	url := os.Getenv("NOCONE_TEST_DATABASE_URL")
	if url == "" {
		t.Fatal("NOCONE_TEST_DATABASE_URL is not set; run `make dev-up` and `source .dev/env`")
	}
	ctx := context.Background()
	if err := db.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM config_rules; DELETE FROM alerts; DELETE FROM device_groups`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := auth.NewService(pool, box, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.CreateUser(ctx, pool, "Acme", "admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	user, _, err := svc.Login(ctx, "admin", "correct horse battery", auth.Client{IP: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	f := rulesFixture{pool, box, user, map[string]string{}}
	for i, name := range []string{"core", "edge", "bare"} {
		d, err := device.NewStore(pool, box).Add(ctx, user, "", device.NewDevice{Host: "192.0.2." + string(rune('1'+i)) + "0", DisplayName: name, Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "c"}})
		if err != nil {
			t.Fatal(err)
		}
		f.devices[name] = d.ID
	}
	return f
}

func TestConfigurationRules(t *testing.T) {
	f := rulesSetup(t)
	ctx := context.Background()
	backups := NewStore(f.pool, f.box, "http://127.0.0.1:1")
	rules := NewRules(f.pool, f.box)
	store := func(name, config string) {
		t.Helper()
		if _, err := backups.Record(ctx, f.user.TenantID, f.devices[name], []byte(config)); err != nil {
			t.Fatal(err)
		}
	}
	store("core", "hostname core\nservice password-encryption\nsnmp-server community public RO\nline vty 0 4\n transport input ssh\n")
	store("edge", "hostname edge\nservice password-encryption\nline vty 0 4\n transport input telnet ssh\n")
	// "bare" has no backup, so no rule can say anything about it.

	var form auth.FormError
	for name, bad := range map[string]Rule{
		"no pattern":      {Name: "x", Kind: "forbid", Match: "text"},
		"a broken regex":  {Name: "x", Kind: "forbid", Match: "regex", Pattern: "transport input (telnet"},
		"an odd kind":     {Name: "x", Kind: "prefer", Match: "text", Pattern: "x"},
		"another's group": {Name: "x", Kind: "forbid", Match: "text", Pattern: "x", GroupID: "11111111-1111-4111-8111-111111111111"},
	} {
		if _, err := rules.Save(ctx, f.user, "", "", bad); !errors.As(err, &form) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// A preview says what a rule would find, without saving it.
	preview, err := rules.Preview(ctx, f.user.TenantID, Rule{Kind: "forbid", Match: "regex", Pattern: `^\s*transport input .*telnet`})
	if err != nil || preview.Checked != 2 || preview.Failing != 1 || !slices.Equal(preview.Devices, []string{"edge"}) {
		t.Fatalf("preview %+v %v", preview, err)
	}

	telnet, err := rules.Save(ctx, f.user, "", "", Rule{Name: "No telnet", Kind: "forbid", Match: "regex", Pattern: `^\s*transport input .*telnet`, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rules.Save(ctx, f.user, "", "", Rule{Name: "No public community", Kind: "forbid", Match: "text", Pattern: "COMMUNITY PUBLIC", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := rules.Save(ctx, f.user, "", "", Rule{Name: "Passwords encrypted", Kind: "require", Match: "text", Pattern: "service password-encryption", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := rules.Save(ctx, f.user, "", "", Rule{Name: "Has a banner", Kind: "require", Match: "text", Pattern: "banner motd", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	found := func() string {
		t.Helper()
		list, err := rules.Findings(ctx, f.user.TenantID, "")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, x := range list {
			out = append(out, x.DeviceName+"/"+x.Rule)
		}
		slices.Sort(out)
		return strings.Join(out, ", ")
	}
	// Saving checks at once. A rule that is off finds nothing; plain text matches whatever its case.
	if got := found(); got != "core/No public community, edge/No telnet" {
		t.Fatalf("findings %q", got)
	}
	list, _ := rules.Findings(ctx, f.user.TenantID, f.devices["edge"])
	if len(list) != 1 || list[0].Line != 4 {
		t.Fatalf("the forbidden line's number: %+v", list)
	}
	listed, err := rules.List(ctx, f.user.TenantID)
	if err != nil || len(listed) != 4 {
		t.Fatalf("rules %+v %v", listed, err)
	}
	for _, r := range listed {
		if want := map[string]int{"No telnet": 1, "No public community": 1}[r.Name]; r.Failing != want {
			t.Errorf("%s fails on %d devices", r.Name, r.Failing)
		}
	}

	// The findings raise alerts that name the rule and the device, and no line of the configuration.
	engine := alert.NewEngine(f.pool)
	if err := engine.Evaluate(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	firing, err := alert.NewStore(f.pool, f.box, alert.NewSender()).Firing(ctx, f.user.TenantID, "")
	if err != nil {
		t.Fatal(err)
	}
	var messages []string
	for _, a := range firing {
		messages = append(messages, a.Message)
	}
	slices.Sort(messages)
	want := []string{`core: the configuration breaks the rule "No public community" (line 3 must not be there)`, `edge: the configuration breaks the rule "No telnet" (line 4 must not be there)`}
	if !slices.Equal(messages, want) {
		t.Fatalf("alerts %q", messages)
	}
	for _, m := range messages {
		if strings.Contains(m, "public RO") || strings.Contains(m, "transport input") {
			t.Fatalf("an alert quotes the configuration: %q", m)
		}
	}

	// The configuration is put right: the next check clears the finding. Another one goes wrong.
	since := list[0].Since
	store("edge", "hostname edge\nline vty 0 4\n transport input ssh\n")
	if err := rules.CheckAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := found(); got != "core/No public community, edge/Passwords encrypted" {
		t.Fatalf("after the change: %q", got)
	}
	// A finding that still holds keeps when it was first seen.
	list, _ = rules.Findings(ctx, f.user.TenantID, f.devices["core"])
	if len(list) != 1 || list[0].Since.After(since.Add(time.Second)) {
		t.Fatalf("since moved: %+v, first %v", list, since)
	}

	// A rule for one device group only looks at that group's devices.
	var groupID string
	if err := db.InTenant(ctx, f.pool, f.user.TenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO device_groups (tenant_id, name) VALUES ($1, 'Edge routers') RETURNING id::text`, f.user.TenantID).Scan(&groupID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO device_group_members (group_id, device_id, tenant_id) VALUES ($1, $2, $3)`, groupID, f.devices["edge"], f.user.TenantID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rules.Save(ctx, f.user, "", "", Rule{Name: "Edge has a banner", Kind: "require", Match: "text", Pattern: "banner motd", GroupID: groupID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if got := found(); got != "core/No public community, edge/Edge has a banner, edge/Passwords encrypted" {
		t.Fatalf("with a group rule: %q", got)
	}
	// Deleting a rule takes its findings with it.
	if err := rules.Delete(ctx, f.user, "", telnet); err != nil {
		t.Fatal(err)
	}
	if err := rules.Delete(ctx, f.user, "", telnet); !errors.Is(err, ErrRuleNotFound) {
		t.Fatalf("deleted twice: %v", err)
	}
}
