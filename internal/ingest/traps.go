package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"strings"

	"github.com/gosnmp/gosnmp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

const snmpTrapOID = "1.3.6.1.6.3.1.1.4.1.0"

// Traps receives SNMP v1 and v2c traps. A trap is accepted only from a known device and only
// with that device's community, so that anyone reaching the port can't raise false alarms.
type Traps struct {
	pool     *pgxpool.Pool
	box      *secret.Box
	resolver *Resolver
}

// NewTraps creates a trap receiver.
func NewTraps(pool *pgxpool.Pool, box *secret.Box, resolver *Resolver) *Traps {
	return &Traps{pool: pool, box: box, resolver: resolver}
}

// Serve listens until ctx is cancelled.
func (t *Traps) Serve(ctx context.Context, addr string) error {
	listener := gosnmp.NewTrapListener()
	listener.Params = &gosnmp.GoSNMP{Version: gosnmp.Version2c}
	listener.OnNewTrap = func(packet *gosnmp.SnmpPacket, from *net.UDPAddr) {
		if err := t.Handle(ctx, packet, from.IP.String()); err != nil && ctx.Err() == nil {
			slog.Warn("store trap", "from", from.IP.String(), "error", err)
		}
	}
	go func() {
		<-ctx.Done()
		listener.Close()
	}()
	err := listener.Listen(addr)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// Handle checks and stores one trap.
func (t *Traps) Handle(ctx context.Context, packet *gosnmp.SnmpPacket, sourceIP string) error {
	ref, ok := t.resolver.lookup(ctx, sourceIP)
	if !ok {
		return nil
	}
	allowed, err := t.communityMatches(ctx, ref, packet.Community)
	if err != nil {
		return err
	}
	if !allowed {
		return nil
	}
	trapOID := ""
	vars := map[string]string{}
	if packet.Version == gosnmp.Version1 {
		trapOID = fmt.Sprintf("%s.0.%d", strings.TrimPrefix(packet.Enterprise, "."), packet.SpecificTrap)
	}
	for _, v := range packet.Variables {
		name := strings.TrimPrefix(v.Name, ".")
		if name == snmpTrapOID {
			if text, ok := v.Value.(string); ok {
				trapOID = strings.TrimPrefix(text, ".")
			}
			continue
		}
		vars[name] = strings.ReplaceAll(fmt.Sprint(displayValue(v)), "\x00", "")
	}
	data, err := json.Marshal(vars)
	if err != nil {
		return err
	}
	return db.InTenant(ctx, t.pool, ref.tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO snmp_traps (tenant_id, device_id, source, trap_oid, vars) VALUES ($1, $2, $3, $4, $5)`, ref.tenantID, ref.deviceID, sourceIP, trapOID, data)
		return err
	})
}

func displayValue(v gosnmp.SnmpPDU) any {
	if b, ok := v.Value.([]byte); ok {
		return strings.ToValidUTF8(string(b), "")
	}
	return v.Value
}

func (t *Traps) communityMatches(ctx context.Context, ref deviceRef, community string) (bool, error) {
	var sealed []byte
	err := db.InTenant(ctx, t.pool, ref.tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT snmp_secret FROM devices WHERE id = $1`, ref.deviceID).Scan(&sealed)
	})
	if err != nil {
		return false, err
	}
	plain, err := t.box.Open(sealed, ref.deviceID)
	if err != nil {
		return false, err
	}
	var creds snmp.Credentials
	if err := json.Unmarshal(plain, &creds); err != nil {
		return false, err
	}
	return creds.Community != "" && creds.Community == community, nil
}
