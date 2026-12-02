package ingest

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"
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
	replay   replayGuard

	refusedMu sync.Mutex
	refused   map[string]*RefusedTrap
}

// NewTraps creates a trap receiver.
func NewTraps(pool *pgxpool.Pool, box *secret.Box, resolver *Resolver) *Traps {
	return &Traps{pool: pool, box: box, resolver: resolver}
}

// Serve listens until ctx is cancelled.
//
// Each datagram is matched to a device by its source address before anything else, and an SNMPv3
// trap is then checked against that one device's credentials only. Checking it against every
// tenant's credentials would let one tenant, by adding many devices with the same SNMPv3 user,
// make every trap slow for everyone.
func (t *Traps) Serve(ctx context.Context, addr string) error {
	conn, err := net.ListenPacket("udp", strings.TrimPrefix(addr, "udp://"))
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	params := newTrapParams(t)
	buf := make([]byte, 64*1024)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		udp, ok := from.(*net.UDPAddr)
		if !ok {
			continue
		}
		source := udp.IP.String()
		ref, known := t.resolver.lookup(ctx, source)
		if !known {
			t.refuse(source, RefusedUnknown)
			continue // nothing is decoded, let alone checked, for an unknown sender
		}
		packet, err := params.forDevice(ctx, ref).UnmarshalTrap(buf[:n], false)
		if err != nil {
			t.refuse(source, RefusedUnreadable)
			continue
		}
		stored, err := t.handle(ctx, packet, source)
		if err != nil && ctx.Err() == nil {
			slog.Warn("store trap", "from", source, "error", err)
		}
		// An inform asks for an acknowledgement. Only an accepted one gets it, so a forged source
		// can't make this server answer someone else.
		if stored && packet.PDUType == gosnmp.InformRequest {
			packet.PDUType, packet.Error, packet.ErrorIndex = gosnmp.GetResponse, gosnmp.NoError, 0
			if out, err := packet.MarshalMsg(); err == nil {
				_, _ = conn.WriteTo(out, from)
			}
		}
	}
}

// trapParams keeps, for each device, a decoder that knows only that device's SNMPv3 credentials.
// They're reread from the database at most once a minute.
type trapParams struct {
	t      *Traps
	mu     sync.Mutex
	byDev  map[string]*gosnmp.GoSNMP
	loaded time.Time
}

func newTrapParams(t *Traps) *trapParams {
	return &trapParams{t: t, byDev: map[string]*gosnmp.GoSNMP{}}
}

func (p *trapParams) forDevice(ctx context.Context, ref deviceRef) *gosnmp.GoSNMP {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.loaded) > time.Minute {
		p.byDev, p.loaded = map[string]*gosnmp.GoSNMP{}, time.Now()
	}
	if g, ok := p.byDev[ref.deviceID]; ok {
		return g
	}
	// Each packet is decoded by its own version; Version3 here is what allows v3 checks at all.
	g := &gosnmp.GoSNMP{Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel}
	table := gosnmp.NewSnmpV3SecurityParametersTable(gosnmp.NewLogger(log.New(io.Discard, "", 0)))
	if creds, err := p.t.deviceCreds(ctx, ref); err == nil && creds.TrapUser() {
		usm, _ := creds.USM()
		_ = table.Add(creds.Username, usm)
	}
	g.SetTrapSecurityParametersTable(table)
	p.byDev[ref.deviceID] = g
	return g
}

// deviceCreds reads and decrypts one device's SNMP credentials.
func (t *Traps) deviceCreds(ctx context.Context, ref deviceRef) (snmp.Credentials, error) {
	var sealed []byte
	err := db.InTenant(ctx, t.pool, ref.tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT snmp_secret FROM devices WHERE id = $1`, ref.deviceID).Scan(&sealed)
	})
	if err != nil {
		return snmp.Credentials{}, err
	}
	plain, err := t.box.Open(sealed, ref.deviceID)
	if err != nil {
		return snmp.Credentials{}, err
	}
	var creds snmp.Credentials
	err = json.Unmarshal(plain, &creds)
	return creds, err
}

// Handle checks and stores one trap.
func (t *Traps) Handle(ctx context.Context, packet *gosnmp.SnmpPacket, sourceIP string) error {
	_, err := t.handle(ctx, packet, sourceIP)
	return err
}

// handle checks and stores one trap, and reports whether it was accepted.
func (t *Traps) handle(ctx context.Context, packet *gosnmp.SnmpPacket, sourceIP string) (bool, error) {
	ref, ok := t.resolver.lookup(ctx, sourceIP)
	if !ok {
		t.refuse(sourceIP, RefusedUnknown)
		return false, nil
	}
	allowed, err := t.senderAllowed(ctx, ref, packet)
	if err != nil {
		return false, err
	}
	if !allowed {
		if packet.Version == gosnmp.Version3 {
			t.refuse(sourceIP, RefusedUser)
		} else {
			t.refuse(sourceIP, RefusedCommunity)
		}
		return false, nil
	}
	if packet.Version == gosnmp.Version3 {
		fresh, err := t.replay.fresh(ctx, t.pool, ref, packet)
		if err != nil {
			return false, err
		}
		if !fresh {
			t.refuse(sourceIP, RefusedReplay)
			return false, nil
		}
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
		return false, err
	}
	err = db.InTenant(ctx, t.pool, ref.tenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO snmp_traps (tenant_id, device_id, source, trap_oid, vars) VALUES ($1, $2, $3, $4, $5)`, ref.tenantID, ref.deviceID, sourceIP, trapOID, data); err != nil {
			return err
		}
		return noteTrapEvent(ctx, tx, ref, trapOID, vars)
	})
	return err == nil, err
}

func displayValue(v gosnmp.SnmpPDU) any {
	if b, ok := v.Value.([]byte); ok {
		return strings.ToValidUTF8(string(b), "")
	}
	return v.Value
}

// senderAllowed checks that a trap carries the source device's own credentials. An SNMPv3 trap
// has already passed its signature check by now, but with any device's credentials, so they're
// compared here. Replays are caught afterwards, by replayGuard.
func (t *Traps) senderAllowed(ctx context.Context, ref deviceRef, packet *gosnmp.SnmpPacket) (bool, error) {
	creds, err := t.deviceCreds(ctx, ref)
	if err != nil {
		return false, err
	}
	if packet.Version == gosnmp.Version3 {
		usm, ok := packet.SecurityParameters.(*gosnmp.UsmSecurityParameters)
		return ok && packet.MsgFlags&gosnmp.AuthNoPriv != 0 && creds.TrapUser() &&
			usm.UserName == creds.Username && same(usm.AuthenticationPassphrase, creds.AuthPass), nil
	}
	return creds.Community != "" && same(creds.Community, packet.Community), nil
}

// same compares secrets in constant time.
func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// replayWindow is how far behind the newest signed time a trap may be, from RFC 3414 section 3.2.
const replayWindow = 150

// maxEngineValue is the highest engine boots or time allowed by RFC 3414. A sender at it is stuck.
const maxEngineValue = 2147483647

// replayWarningEvery limits device events, because an attacker could otherwise fill the event log.
const replayWarningEvery = time.Hour

// replayGuard refuses SNMPv3 traps that were already seen or are too old. A sender is authoritative
// for its own clock, so its newest signed boots and time are kept for each device and engine. The
// exact-copy check is held per process, so with several trap listeners, a copy sent to another
// listener within the window isn't caught.
type replayGuard struct {
	mu       sync.Mutex
	seen     map[string]time.Time
	warnings map[string]time.Time
}

func (g *replayGuard) fresh(ctx context.Context, pool *pgxpool.Pool, ref deviceRef, packet *gosnmp.SnmpPacket) (bool, error) {
	usm, ok := packet.SecurityParameters.(*gosnmp.UsmSecurityParameters)
	if !ok {
		return false, nil
	}
	engine := []byte(usm.AuthoritativeEngineID)
	boots, engineTime := int64(usm.AuthoritativeEngineBoots), int64(usm.AuthoritativeEngineTime)
	if len(engine) == 0 || boots >= maxEngineValue || engineTime >= maxEngineValue {
		return false, nil
	}
	fresh := false
	err := db.InTenant(ctx, pool, ref.tenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO trap_engines (device_id, tenant_id, engine_id, boots, engine_time) VALUES ($1, $2, $3, -1, -1)
			ON CONFLICT DO NOTHING`, ref.deviceID, ref.tenantID, engine); err != nil {
			return err
		}
		var lastBoots, lastTime int64
		if err := tx.QueryRow(ctx, `SELECT boots, engine_time FROM trap_engines WHERE device_id = $1 AND engine_id = $2 FOR UPDATE`, ref.deviceID, engine).
			Scan(&lastBoots, &lastTime); err != nil {
			return err
		}
		fresh = boots > lastBoots || (boots == lastBoots && engineTime >= lastTime-replayWindow)
		if !fresh {
			return nil
		}
		if boots > lastBoots || engineTime > lastTime {
			_, err := tx.Exec(ctx, `UPDATE trap_engines SET boots = $3, engine_time = $4, updated_at = now() WHERE device_id = $1 AND engine_id = $2`, ref.deviceID, engine, boots, engineTime)
			return err
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if fresh && g.alreadySeen(ref.deviceID, engine, usm.AuthenticationParameters) {
		fresh = false
	}
	if !fresh {
		slog.Warn("refused a replayed or out-of-date SNMPv3 trap", "device", ref.deviceID)
		g.warn(ctx, pool, ref)
	}
	return fresh, nil
}

// alreadySeen remembers each signature for as long as a copy could pass the time check. A signature
// covers the whole message, so a repeat is the same message, sent again.
func (g *replayGuard) alreadySeen(deviceID string, engine []byte, signature string) bool {
	key := deviceID + "\x00" + string(engine) + "\x00" + signature
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.seen = map[string]time.Time{}
	}
	if at, ok := g.seen[key]; ok && now.Sub(at) < 2*replayWindow*time.Second {
		return true
	}
	if len(g.seen) > 100_000 {
		for k, at := range g.seen {
			if now.Sub(at) >= 2*replayWindow*time.Second {
				delete(g.seen, k)
			}
		}
	}
	g.seen[key] = now
	return false
}

func (g *replayGuard) warn(ctx context.Context, pool *pgxpool.Pool, ref deviceRef) {
	now := time.Now()
	g.mu.Lock()
	if g.warnings == nil {
		g.warnings = map[string]time.Time{}
	}
	last, warned := g.warnings[ref.deviceID]
	if warned && now.Sub(last) < replayWarningEvery {
		g.mu.Unlock()
		return
	}
	g.warnings[ref.deviceID] = now
	g.mu.Unlock()
	err := db.InTenant(ctx, pool, ref.tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message) VALUES ($1, $2, 'warning', $3)`, ref.tenantID, ref.deviceID,
			"Refused an SNMPv3 trap as a replay or out of date. If this device was reset, save its credentials again to clear this")
		return err
	})
	if err != nil {
		slog.Warn("record refused trap", "device", ref.deviceID, "error", err)
	}
}

// Why a trap was refused, in words for whoever is setting a device up.
const (
	RefusedUnknown    = "Not a device here. Add it with the address its traps come from."
	RefusedUnreadable = "Couldn't be read. An SNMPv3 trap whose user or passwords differ from the device's settings here."
	RefusedCommunity  = "The community differs from the device's settings here."
	RefusedUser       = "SNMPv3 user or passwords differ from the device's settings here, or it has none set."
	RefusedReplay     = "An SNMPv3 trap seen before, or with an old time."
)

// RefusedTrap is an address whose traps were turned away, and the last reason.
type RefusedTrap struct {
	Address  string    `json:"address"`
	Reason   string    `json:"reason"`
	Traps    int64     `json:"traps"`
	LastSeen time.Time `json:"last_seen"`
}

const maxRefusedTraps = 20

// refuse remembers why traps from an address were turned away, so that someone setting a device up
// can see it. The list has a limit, because anyone can send from any address.
func (t *Traps) refuse(address, reason string) {
	t.refusedMu.Lock()
	defer t.refusedMu.Unlock()
	if t.refused == nil {
		t.refused = map[string]*RefusedTrap{}
	}
	entry := t.refused[address]
	if entry == nil {
		if len(t.refused) >= maxRefusedTraps {
			var oldest string
			for key, e := range t.refused {
				if oldest == "" || e.LastSeen.Before(t.refused[oldest].LastSeen) {
					oldest = key
				}
			}
			delete(t.refused, oldest)
		}
		entry = &RefusedTrap{Address: address}
		t.refused[address] = entry
	}
	entry.Reason = reason
	entry.Traps++
	entry.LastSeen = time.Now()
}

// Refused lists the addresses whose traps were turned away since this server started, newest first.
func (t *Traps) Refused() []RefusedTrap {
	t.refusedMu.Lock()
	defer t.refusedMu.Unlock()
	out := make([]RefusedTrap, 0, len(t.refused))
	for _, e := range t.refused {
		out = append(out, *e)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].LastSeen.After(out[b].LastSeen) })
	return out
}
