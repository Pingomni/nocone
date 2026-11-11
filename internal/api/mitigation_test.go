package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

func TestBlackholingAPI(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenantName string
	if err := pool.QueryRow(ctx, `SELECT t.name FROM users u JOIN tenants t ON t.id = u.tenant_id WHERE u.username = 'admin'`).Scan(&tenantName); err != nil {
		t.Fatal(err)
	}
	clean := func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM ddos_mitigations; DELETE FROM bgp_peers; DELETE FROM ddos_mitigation_settings; DELETE FROM ddos_settings`)
			return err
		})
	}
	clean()
	t.Cleanup(clean)
	addUser(t, tenantName, "bh-operator", "operator")
	addUser(t, tenantName, "bh-viewer", "viewer")
	operator, viewer := loginAs(t, srv.URL, "bh-operator"), loginAs(t, srv.URL, "bh-viewer")

	status, body := call(t, http.MethodGet, base+"/ddos/mitigation", "", viewer)
	if status != http.StatusOK || !strings.Contains(body, `"mode":"off"`) || !strings.Contains(body, `"peers":[]`) {
		t.Fatalf("default %d %s", status, body)
	}
	on := `{"mode":"manual","minutes":30,"max_active":3,"communities":"65535:666","next_hop":"192.0.2.1","next_hop6":"100::1","protected":""}`
	peer := `{"name":"edge","address":"192.0.2.254","local_as":65010,"peer_as":65001,"router_id":"192.0.2.9","enabled":false}`
	// Settings and routers are an administrator's, or a role's; blackholing itself is an operator's.
	for _, who := range []*http.Cookie{operator, viewer} {
		if status, _ := call(t, http.MethodPut, base+"/ddos/mitigation/settings", on, who); status != http.StatusForbidden {
			t.Errorf("settings changed without the permission: %d", status)
		}
		if status, _ := call(t, http.MethodPost, base+"/ddos/mitigation/peers", peer, who); status != http.StatusForbidden {
			t.Errorf("router added without the permission: %d", status)
		}
	}
	if status, _ := call(t, http.MethodPost, base+"/ddos/mitigations", `{"target":"203.0.113.10"}`, viewer); status != http.StatusForbidden {
		t.Errorf("a viewer blackholed: %d", status)
	}
	if status, body := call(t, http.MethodPost, base+"/ddos/mitigations", `{"target":"203.0.113.10"}`, operator); status != http.StatusBadRequest || !strings.Contains(body, "turned off") {
		t.Fatalf("while off: %d %s", status, body)
	}
	if status, body := call(t, http.MethodPut, base+"/ddos/mitigation/settings", on, admin); status != http.StatusOK {
		t.Fatalf("settings %d %s", status, body)
	}
	if status, body := call(t, http.MethodPost, base+"/ddos/mitigation/peers", peer, admin); status != http.StatusOK {
		t.Fatalf("peer %d %s", status, body)
	}
	// The router is saved but off, so there is still nowhere to announce.
	if status, body := call(t, http.MethodPost, base+"/ddos/mitigations", `{"target":"203.0.113.10"}`, operator); status != http.StatusBadRequest || !strings.Contains(body, "No router") {
		t.Fatalf("without a router: %d %s", status, body)
	}
	// Routers are shown to those who manage them, not to everyone.
	_, body = call(t, http.MethodGet, base+"/ddos/mitigation", "", admin)
	if !strings.Contains(body, `"address":"192.0.2.254"`) {
		t.Fatalf("administrator's view %s", body)
	}
	if _, body = call(t, http.MethodGet, base+"/ddos/mitigation", "", viewer); strings.Contains(body, "192.0.2.254") {
		t.Fatalf("a viewer saw the routers: %s", body)
	}
}
