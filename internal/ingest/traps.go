package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"strings"
	"time"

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
	// Each packet is decoded by its own version. This setting is what allows v3 checks at all.
	listener.Params = &gosnmp.GoSNMP{Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel}
	t.refreshV3Users(ctx, listener.Params)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				t.refreshV3Users(ctx, listener.Params)
			}
		}
	}()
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
	allowed, err := t.senderAllowed(ctx, ref, packet)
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

// refreshV3Users gives the listener every device's SNMPv3 credentials, so that it can check traps
// signed with them. It tries each set under a username until one authenticates.
func (t *Traps) refreshV3Users(ctx context.Context, params *gosnmp.GoSNMP) {
	table := gosnmp.NewSnmpV3SecurityParametersTable(gosnmp.NewLogger(log.New(io.Discard, "", 0)))
	err := db.AsSystem(ctx, t.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, snmp_secret FROM devices WHERE snmp_version = '3' AND `+db.TenantActive)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var sealed []byte
			if err := rows.Scan(&id, &sealed); err != nil {
				return err
			}
			plain, err := t.box.Open(sealed, id)
			if err != nil {
				slog.Warn("read device credentials for traps", "device", id, "error", err)
				continue
			}
			var creds snmp.Credentials
			if err := json.Unmarshal(plain, &creds); err != nil {
				continue
			}
			usm, _ := creds.USM()
			if err := table.Add(creds.Username, usm); err != nil {
				slog.Warn("use device credentials for traps", "device", id, "error", err)
			}
		}
		return rows.Err()
	})
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("load SNMPv3 users for traps", "error", err)
		}
		return
	}
	params.SetTrapSecurityParametersTable(table)
}

// senderAllowed checks that a trap carries the source device's own credentials. An SNMPv3 trap
// has already passed its signature check by now, but with any device's credentials, so they're
// compared here. SNMPv3 replay isn't detected, because the library doesn't check engine time for traps.
func (t *Traps) senderAllowed(ctx context.Context, ref deviceRef, packet *gosnmp.SnmpPacket) (bool, error) {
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
	if packet.Version == gosnmp.Version3 {
		usm, ok := packet.SecurityParameters.(*gosnmp.UsmSecurityParameters)
		return ok && packet.MsgFlags&gosnmp.AuthNoPriv != 0 && creds.Version == "3" && creds.Username != "" &&
			usm.UserName == creds.Username && usm.AuthenticationPassphrase == creds.AuthPass, nil
	}
	return creds.Community != "" && creds.Community == packet.Community, nil
}
