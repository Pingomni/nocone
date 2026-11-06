package alert

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTemplates(t *testing.T) {
	for _, good := range []string{"{{.Device}} {{.Fields.Owner}} {{.Fields.Missing}}", `{{upper .Severity}} since {{since .StartedAt}} at {{time .StartedAt "Europe/Tirane"}}`, "{{if eq .Event \"resolved\"}}OK{{else}}{{.Text}}{{end}}"} {
		if err := CheckTemplate(good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	for _, bad := range []string{"{{.Device", "{{.Nope}}", "{{nosuchfunc .Device}}", strings.Repeat("x", 2001)} {
		if err := CheckTemplate(bad); err == nil {
			t.Errorf("accepted %.40s", bad)
		}
	}
	got, err := RenderTemplate("[{{upper .Severity}}] {{.Device}} ({{.Host}}, {{.Location}}) owner {{.Fields.Owner}}", SampleMessage())
	if err != nil || got != "[CRITICAL] core-router-1 (10.0.0.1, Tirana DC, rack 4) owner Network team" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestTemplateUsesDeviceFields(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0 WHERE kind = 'device_down'`)
	f.exec(t, `DELETE FROM device_fields`)
	fieldID := "6f1c3c2e-0000-4000-8000-0000000000aa"
	f.exec(t, `INSERT INTO device_fields (id, tenant_id, name, kind) VALUES ($1, $2, 'Owner', 'text')`, fieldID, f.user.TenantID)
	f.exec(t, `UPDATE devices SET custom = jsonb_build_object($1::text, 'Finance')`, fieldID)
	sink := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(sink.handler))
	defer srv.Close()
	if err := f.store.CreateChannel(ctx, f.user, "", NewChannel{Name: "Phone", Kind: "ntfy", Template: "{{.Device}} down, call {{.Fields.Owner}}", Config: ChannelConfig{URL: srv.URL}}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.CreateChannel(ctx, f.user, "", NewChannel{Name: "Bad", Kind: "ntfy", Template: "{{.Nope}}", Config: ChannelConfig{URL: srv.URL}}); err == nil {
		t.Fatal("a template that can't be filled in was saved")
	}
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start.Add(time.Second))
	if err := NewNotifier(f.pool, f.box, NewSender()).Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.bodies) != 1 || !strings.HasSuffix(sink.bodies[0], "down, call Finance") {
		t.Fatalf("%q", sink.bodies)
	}
	// Changing only the template keeps the stored settings.
	channels, _ := f.store.Channels(ctx, f.user.TenantID)
	text := "{{upper .Device}}"
	if err := f.store.UpdateChannel(ctx, f.user, "", channels[0].ID, ChannelUpdate{Name: "Phone", MinSeverity: "warning", Enabled: true, Template: &text}); err != nil {
		t.Fatal(err)
	}
	channels, _ = f.store.Channels(ctx, f.user.TenantID)
	if channels[0].Template == nil || *channels[0].Template != text {
		t.Fatalf("%+v", channels[0])
	}
}
