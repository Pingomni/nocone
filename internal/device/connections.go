package device

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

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
		"transit": "transit", "upstream": "transit",
		"peer": "peering", "peering": "peering", "ix": "peering",
		"core": "core", "link": "core", "backbone": "core",
		"server": "server", "srv": "server",
	}
	descriptionPrefix = regexp.MustCompile(`(?i)^\s*([a-z]+)\s*:[\s_]*(.*)$`)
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
