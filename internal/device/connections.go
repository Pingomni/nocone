package device

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// Connection is a port whose description says what it's for, such as "Cust: Acme [100M] {C-42}".
type Connection struct {
	PortID     string   `json:"port_id"`
	DeviceID   string   `json:"device_id"`
	DeviceName string   `json:"device_name"`
	PortName   string   `json:"port_name"`
	Role       string   `json:"role"`
	Name       string   `json:"name"`
	Circuit    string   `json:"circuit"`
	Note       string   `json:"note"`
	Tags       []string `json:"tags"`
	// ContractBps is the agreed speed from the description, or zero if it doesn't give one.
	ContractBps int64   `json:"contract_bps"`
	SpeedBps    int64   `json:"speed_bps"`
	AdminUp     bool    `json:"admin_up"`
	OperUp      bool    `json:"oper_up"`
	InBps       float64 `json:"in_bps"`
	OutBps      float64 `json:"out_bps"`
}

// Description is what a port's description says about it.
type Description struct {
	Role, Name, Circuit, Note string
	Tags                      []string
	ContractBps               int64
}

var (
	descriptionRoles = map[string]string{
		"cust": "customer", "customer": "customer",
		"uplink": "uplink", "ex": "exchange",
		"transit": "transit", "upstream": "transit",
		"peer": "peering", "peering": "peering", "ix": "peering",
		"core": "core", "link": "core", "backbone": "core",
		"server": "server", "srv": "server",
	}
	descriptionPrefix = regexp.MustCompile(`(?i)^\s*([a-z]+)\s*:+[\s_]*(.*)$`)
	descriptionTag    = regexp.MustCompile(`\[([^\]]*)\]`)
	descriptionCircut = regexp.MustCompile(`\{([^}]*)\}`)
	descriptionNote   = regexp.MustCompile(`\(([^)]*)\)`)
	contractRate      = regexp.MustCompile(`(?i)^(\d+(?:\.\d+)?)\s*([kmgt])(?:b|bps|bit)?$`)
)

// ParseDescription reads a port description written as "Role: Name [100M] [tag] {circuit} (note)".
// Only the role and name are needed. ok is false for any other description, which is most of them.
func ParseDescription(text string) (Description, bool) {
	m := descriptionPrefix.FindStringSubmatch(text)
	if m == nil {
		return Description{}, false
	}
	role, known := descriptionRoles[strings.ToLower(m[1])]
	if !known {
		return Description{}, false
	}
	rest := m[2]
	out := Description{Role: role, Tags: []string{}}
	for _, tag := range descriptionTag.FindAllStringSubmatch(rest, -1) {
		value := strings.TrimSpace(tag[1])
		if value == "" {
			continue
		}
		if bps, ok := contractBps(value); ok && out.ContractBps == 0 {
			out.ContractBps = bps
			continue
		}
		out.Tags = append(out.Tags, value)
	}
	rest = descriptionTag.ReplaceAllString(rest, " ")
	if c := descriptionCircut.FindStringSubmatch(rest); c != nil {
		out.Circuit = strings.TrimSpace(c[1])
		rest = descriptionCircut.ReplaceAllString(rest, " ")
	}
	if n := descriptionNote.FindStringSubmatch(rest); n != nil {
		out.Note = strings.TrimSpace(n[1])
		rest = descriptionNote.ReplaceAllString(rest, " ")
	}
	out.Name = strings.Join(strings.Fields(strings.ReplaceAll(rest, "_", " ")), " ")
	if out.Name == "" {
		return Description{}, false
	}
	return out, true
}

func contractBps(text string) (int64, bool) {
	m := contractRate.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	unit := map[string]float64{"k": 1e3, "m": 1e6, "g": 1e9, "t": 1e12}[strings.ToLower(m[2])]
	return int64(value * unit), true
}

// Connections lists every port with a description that says what it's for.
func (s *Store) Connections(ctx context.Context, tenantID string) ([]Connection, error) {
	out := []Connection{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT p.id::text, p.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), p.name, p.alias,
				p.speed_bps, p.admin_up, p.oper_up, p.in_bps, p.out_bps
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE p.alias LIKE '%:%' ORDER BY p.alias`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Connection
			var alias string
			if err := rows.Scan(&c.PortID, &c.DeviceID, &c.DeviceName, &c.PortName, &alias, &c.SpeedBps, &c.AdminUp, &c.OperUp, &c.InBps, &c.OutBps); err != nil {
				return err
			}
			d, ok := ParseDescription(alias)
			if !ok {
				continue
			}
			c.Role, c.Name, c.Circuit, c.Note, c.Tags, c.ContractBps = d.Role, d.Name, d.Circuit, d.Note, d.Tags, d.ContractBps
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

const maxNotesLength = 20000

// Notes reads what people have written about a device.
func (s *Store) Notes(ctx context.Context, tenantID, id string) (string, error) {
	var notes string
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT notes FROM devices WHERE id = $1`, id).Scan(&notes)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return notes, err
}

// SaveNotes replaces them.
func (s *Store) SaveNotes(ctx context.Context, user auth.User, ip, id, notes string) error {
	if len(notes) > maxNotesLength {
		return errors.New("notes can be up to 20,000 characters")
	}
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var host string
		err := tx.QueryRow(ctx, `UPDATE devices SET notes = $2 WHERE id = $1 RETURNING host`, id, notes).Scan(&host)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "device.notes", host, ip, nil)
	})
}

// DeletedPort is a port that has gone from its device. Its graphs stay until they age out.
type DeletedPort struct {
	ID        string    `json:"id"`
	DeviceID  string    `json:"device_id"`
	IfIndex   int       `json:"if_index"`
	Name      string    `json:"name"`
	Alias     string    `json:"alias"`
	IfType    int       `json:"if_type"`
	SpeedBps  int64     `json:"speed_bps"`
	MAC       string    `json:"mac"`
	MTU       int       `json:"mtu"`
	DeletedAt time.Time `json:"deleted_at"`
}

// DeletedPorts lists what has gone from a device, most recent first.
func (s *Store) DeletedPorts(ctx context.Context, tenantID, deviceID string) ([]DeletedPort, error) {
	out := []DeletedPort{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id::text, device_id::text, if_index, name, alias, if_type, speed_bps, mac, mtu, deleted_at
			FROM deleted_ports WHERE device_id = $1 ORDER BY deleted_at DESC, name LIMIT 2000`, deviceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p DeletedPort
			if err := rows.Scan(&p.ID, &p.DeviceID, &p.IfIndex, &p.Name, &p.Alias, &p.IfType, &p.SpeedBps, &p.MAC, &p.MTU, &p.DeletedAt); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

// ForgetDeletedPort removes a gone port from the list, so that if it returns it starts afresh.
func (s *Store) ForgetDeletedPort(ctx context.Context, user auth.User, ip, deviceID, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM deleted_ports WHERE id = $1 AND device_id = $2 RETURNING name`, id, deviceID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "port.forget", name, ip, map[string]any{"device": deviceID})
	})
}

// EventSearch narrows a page of the event log.
type EventSearch struct {
	DeviceID string
	Query    string
	Severity string
	Category string
	From, To *time.Time
	Limit    int
	Offset   int
}

// LoggedEvent is an event with what kind of thing it was.
type LoggedEvent struct {
	Event
	Category string `json:"category"`
}

// SearchEvents returns a page of events, newest first, and how many match.
func (s *Store) SearchEvents(ctx context.Context, tenantID string, f EventSearch) ([]LoggedEvent, int, error) {
	out := []LoggedEvent{}
	total := 0
	const match = `($1 = '' OR e.device_id = NULLIF($1, '')::uuid) AND ($2 = '' OR e.message ILIKE $2)
		AND ($3 = '' OR e.severity = $3) AND ($4 = '' OR e.category = $4)
		AND ($5::timestamptz IS NULL OR e.at >= $5) AND ($6::timestamptz IS NULL OR e.at <= $6)`
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		args := []any{f.DeviceID, likePattern(f.Query), f.Severity, f.Category, f.From, f.To}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM device_events e WHERE `+match, args...).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT e.id, e.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), e.severity, e.message, e.at, e.category
			FROM device_events e JOIN devices d ON d.id = e.device_id
			WHERE `+match+` ORDER BY e.at DESC, e.id DESC LIMIT $7 OFFSET $8`, append(args, f.Limit, f.Offset)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e LoggedEvent
			if err := rows.Scan(&e.ID, &e.DeviceID, &e.DeviceName, &e.Severity, &e.Message, &e.At, &e.Category); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, total, err
}

// SetPortIgnored turns off alerts for one port, or back on.
func (s *Store) SetPortIgnored(ctx context.Context, user auth.User, ip, deviceID, portID string, ignored bool) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `UPDATE ports SET ignored = $3, ignored_by_rule = NULL WHERE id = $1 AND device_id = $2 RETURNING name`, portID, deviceID, ignored).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "port.ignore", name, ip, map[string]any{"ignored": ignored})
	})
}

// SetDisabledKinds chooses what isn't collected from a device, and removes what's already held of those.
func (s *Store) SetDisabledKinds(ctx context.Context, user auth.User, ip, deviceID string, kinds []string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE devices SET disabled_kinds = $2 WHERE id = $1`, deviceID, kinds)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM entities WHERE device_id = $1 AND kind = ANY($2)`, deviceID, kinds); err != nil {
			return err
		}
		// A single table's rows are kept under its name, alone or followed by the row's index.
		for _, kind := range kinds {
			table, ok := strings.CutPrefix(kind, "table:")
			if !ok {
				continue
			}
			if _, err := tx.Exec(ctx, `DELETE FROM entities WHERE device_id = $1 AND (key = $2 OR left(key, length($2) + 1) = $2 || ':')`, deviceID, table); err != nil {
				return err
			}
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "device.collection", deviceID, ip, map[string]any{"disabled_kinds": kinds})
	})
}

// Table is one table read from a device, and what it last gave.
type Table struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Rows    int    `json:"rows"`
	Failure string `json:"failure,omitempty"`
	Off     bool   `json:"off"`
}

// Tables lists the tables that have been read from a device, and those switched off on it.
func (s *Store) Tables(ctx context.Context, tenantID, deviceID string) ([]Table, error) {
	var raw []byte
	var disabled []string
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT poll_parts, disabled_kinds FROM devices WHERE id = $1`, deviceID).Scan(&raw, &disabled)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	parts := map[string]struct {
		K string `json:"k"`
		N int    `json:"n"`
		E string `json:"e"`
	}{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &parts); err != nil {
			return nil, err
		}
	}
	out := []Table{}
	seen := map[string]bool{}
	for id, p := range parts {
		off := slices.Contains(disabled, "table:"+id)
		// A table that gave nothing is only worth listing if it failed, which costs time at every poll.
		if p.N == 0 && p.E == "" && !off || slices.Contains(disabled, p.K) {
			continue
		}
		seen[id] = true
		out = append(out, Table{ID: id, Kind: p.K, Rows: p.N, Failure: p.E, Off: off})
	}
	for _, kind := range disabled {
		if id, ok := strings.CutPrefix(kind, "table:"); ok && !seen[id] {
			out = append(out, Table{ID: id, Off: true})
		}
	}
	slices.SortFunc(out, func(a, b Table) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// EntityLimits are the limits someone chooses for one reading.
type EntityLimits struct {
	Low      *float64 `json:"limit_low"`
	WarnLow  *float64 `json:"limit_warn_low"`
	WarnHigh *float64 `json:"limit_warn_high"`
	High     *float64 `json:"limit_high"`
	// Auto lets calculated limits fill any left empty. A missing value keeps it on.
	Auto    *bool `json:"limits_auto"`
	Ignored bool  `json:"ignored"`
}

// SetEntityLimits sets the limits for one reading, and whether it can raise alerts.
func (s *Store) SetEntityLimits(ctx context.Context, user auth.User, ip, deviceID, entityID string, l EntityLimits) error {
	auto := l.Auto == nil || *l.Auto
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `UPDATE entities SET limit_low = $3, limit_high = $4, limit_warn_low = $5, limit_warn_high = $6, limits_auto = $7, ignored = $8
			WHERE id = $1 AND device_id = $2 RETURNING name`, entityID, deviceID, l.Low, l.High, l.WarnLow, l.WarnHigh, auto, l.Ignored).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "entity.limits", name, ip, map[string]any{"low": l.Low, "warn_low": l.WarnLow, "warn_high": l.WarnHigh, "high": l.High, "auto": auto, "ignored": l.Ignored})
	})
}
