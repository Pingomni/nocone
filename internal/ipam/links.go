package ipam

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// Client is a customer, or whoever an address is for.
type Client struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Contact   string            `json:"contact"`
	Email     string            `json:"email"`
	Phone     string            `json:"phone"`
	Notes     string            `json:"notes"`
	Source    string            `json:"source"`
	Custom    map[string]string `json:"custom"`
	Subnets   int               `json:"subnets"`
	Addresses int               `json:"addresses"`
	VLANs     int               `json:"vlans"`
}

// Service is something delivered over the network, such as Internet or MPLS.
type Service struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Custom      map[string]string `json:"custom"`
	Subnets     int               `json:"subnets"`
	Addresses   int               `json:"addresses"`
	VLANs       int               `json:"vlans"`
}

// Field is a field an operator added to their records.
type Field struct {
	ID        string   `json:"id"`
	AppliesTo string   `json:"applies_to"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Choices   []string `json:"choices"`
	Required  bool     `json:"required"`
	Position  int      `json:"position"`
}

// LinkedPort is a monitored port whose description mentions a client.
type LinkedPort struct {
	ID         string  `json:"id"`
	DeviceID   string  `json:"device_id"`
	DeviceName string  `json:"device_name"`
	Name       string  `json:"name"`
	Alias      string  `json:"alias"`
	AdminUp    bool    `json:"admin_up"`
	OperUp     bool    `json:"oper_up"`
	InBps      float64 `json:"in_bps"`
	OutBps     float64 `json:"out_bps"`
}

// Linked is everything attached to one client, service, VLAN or VRF.
type Linked struct {
	Subnets   []Subnet     `json:"subnets"`
	Addresses []Address    `json:"addresses"`
	VLANs     []VLAN       `json:"vlans"`
	Ports     []LinkedPort `json:"ports"`
}

// Space says what's left in a subnet at every size.
type Space struct {
	Levels []SpaceLevel `json:"levels"`
	Blocks []string     `json:"blocks"`
	Level  int          `json:"level"`
	List   []string     `json:"list"`
}

var datePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func loadFields(ctx context.Context, tx pgx.Tx, appliesTo string) ([]Field, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, applies_to, name, kind, choices, required, position FROM ipam_fields WHERE ($1 = '' OR applies_to = $1) ORDER BY applies_to, position, name`, appliesTo)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Field, error) {
		var f Field
		err := r.Scan(&f.ID, &f.AppliesTo, &f.Name, &f.Kind, &f.Choices, &f.Required, &f.Position)
		return f, err
	})
}

// customJSON checks values against the fields defined for this kind of record, and keeps only those.
func customJSON(ctx context.Context, tx pgx.Tx, appliesTo string, values map[string]string) (map[string]string, error) {
	fields, err := loadFields(ctx, tx, appliesTo)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range fields {
		value := strings.TrimSpace(values[f.ID])
		if value == "" {
			if f.Required {
				return nil, auth.FormError("Fill in " + f.Name + ".")
			}
			continue
		}
		if len(value) > maxText {
			return nil, auth.FormError(f.Name + " is too long.")
		}
		switch f.Kind {
		case "number":
			if _, err := strconv.ParseFloat(value, 64); err != nil {
				return nil, auth.FormError(f.Name + " must be a number.")
			}
		case "date":
			if _, err := time.Parse(time.DateOnly, value); err != nil || !datePattern.MatchString(value) {
				return nil, auth.FormError(f.Name + " must be a date.")
			}
		case "choice":
			if !slices.Contains(f.Choices, value) {
				return nil, auth.FormError("Choose " + f.Name + " from the list.")
			}
		case "link":
			// Shown as a link, so only ordinary web addresses: not javascript: or the like.
			parsed, err := url.Parse(value)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				return nil, auth.FormError(f.Name + " must be a web address starting with http:// or https://.")
			}
		}
		out[f.ID] = value
	}
	return out, nil
}

// customFromColumns matches an import's columns to fields by name.
func customFromColumns(ctx context.Context, tx pgx.Tx, appliesTo string, get func(string) string) (map[string]string, error) {
	fields, err := loadFields(ctx, tx, appliesTo)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range fields {
		if value := get(strings.ToLower(f.Name)); value != "" {
			out[f.ID] = value
		}
	}
	return out, nil
}

// namedLink finds a client or service by name for an import, adding it if it's new.
func namedLink(ctx context.Context, tx pgx.Tx, tenantID, table, name string) (*string, error) {
	if name == "" {
		return nil, nil
	}
	if table != "ipam_clients" && table != "ipam_services" {
		return nil, fmt.Errorf("unknown table %s", table)
	}
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO `+table+` (tenant_id, name) VALUES ($1, $2) ON CONFLICT (tenant_id, name) DO UPDATE SET name = EXCLUDED.name RETURNING id::text`, tenantID, name).Scan(&id)
	return &id, err
}

// Fields lists the custom fields, of one kind of record or all.
func (s *Store) Fields(ctx context.Context, tenantID string) ([]Field, error) {
	var out []Field
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = loadFields(ctx, tx, "")
		return err
	})
	return out, err
}

// SaveField adds a custom field, or changes it when id is given.
func (s *Store) SaveField(ctx context.Context, a Actor, id string, in Field) (string, error) {
	name, err := clean(in.Name, "The name")
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", auth.FormError("Enter a name.")
	}
	if !slices.Contains([]string{"subnet", "address", "vlan", "vrf", "client", "service"}, in.AppliesTo) {
		return "", auth.FormError("Choose what this field is for.")
	}
	if !slices.Contains([]string{"text", "number", "date", "choice", "link"}, in.Kind) {
		return "", auth.FormError("Choose a kind of field.")
	}
	choices := []string{}
	for _, c := range in.Choices {
		if c = strings.TrimSpace(c); c != "" && !slices.Contains(choices, c) {
			choices = append(choices, c)
		}
	}
	if in.Kind == "choice" && len(choices) == 0 {
		return "", auth.FormError("Enter the choices.")
	}
	err = db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		if id == "" {
			if err := tx.QueryRow(ctx, `INSERT INTO ipam_fields (tenant_id, applies_to, name, kind, choices, required, position) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id::text`,
				a.User.TenantID, in.AppliesTo, name, in.Kind, choices, in.Required, in.Position).Scan(&id); err != nil {
				return err
			}
		} else if err := oneRow(tx.Exec(ctx, `UPDATE ipam_fields SET applies_to = $2, name = $3, kind = $4, choices = $5, required = $6, position = $7 WHERE id = $1`, id, in.AppliesTo, name, in.Kind, choices, in.Required, in.Position)); err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.field_save", name, "")
	})
	return id, duplicate(err, "There's already a field with that name here.")
}

// DeleteField removes a custom field. Values already saved in it stop being shown.
func (s *Store) DeleteField(ctx context.Context, a Actor, id string) error {
	return db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM ipam_fields WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.field_delete", name, "")
	})
}

// Clients lists clients with how much is linked to each.
func (s *Store) Clients(ctx context.Context, tenantID string) ([]Client, error) {
	var out []Client
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.id::text, c.name, c.contact, c.email, c.phone, c.notes, c.source, c.custom,
			(SELECT count(*) FROM ipam_subnets n WHERE n.client_id = c.id),
			(SELECT count(*) FROM ipam_addresses a JOIN ipam_subnets n ON n.id = a.subnet_id WHERE COALESCE(a.client_id, n.client_id) = c.id),
			(SELECT count(*) FROM ipam_vlans v WHERE v.client_id = c.id)
			FROM ipam_clients c ORDER BY lower(c.name)`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Client, error) {
			var c Client
			err := r.Scan(&c.ID, &c.Name, &c.Contact, &c.Email, &c.Phone, &c.Notes, &c.Source, &c.Custom, &c.Subnets, &c.Addresses, &c.VLANs)
			return c, err
		})
		return err
	})
	return out, err
}

// SaveClient adds a client, or changes it when id is given.
func (s *Store) SaveClient(ctx context.Context, a Actor, id string, in Client) (string, error) {
	values := []*string{&in.Name, &in.Contact, &in.Email, &in.Phone, &in.Notes}
	for _, v := range values {
		cleaned, err := clean(*v, "That")
		if err != nil {
			return "", err
		}
		*v = cleaned
	}
	if in.Name == "" {
		return "", auth.FormError("Enter a name.")
	}
	err := db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		custom, err := customJSON(ctx, tx, "client", in.Custom)
		if err != nil {
			return err
		}
		if id == "" {
			if err := tx.QueryRow(ctx, `INSERT INTO ipam_clients (tenant_id, name, contact, email, phone, notes, custom) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id::text`,
				a.User.TenantID, in.Name, in.Contact, in.Email, in.Phone, in.Notes, custom).Scan(&id); err != nil {
				return err
			}
		} else if err := oneRow(tx.Exec(ctx, `UPDATE ipam_clients SET name = $2, contact = $3, email = $4, phone = $5, notes = $6, custom = $7, source = 'manual' WHERE id = $1`, id, in.Name, in.Contact, in.Email, in.Phone, in.Notes, custom)); err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.client_save", in.Name, "")
	})
	return id, duplicate(err, "There's already a client with that name.")
}

// DeleteClient removes a client. What was linked to it stays, unlinked.
func (s *Store) DeleteClient(ctx context.Context, a Actor, id string) error {
	return db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM ipam_clients WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.client_delete", name, "")
	})
}

// Services lists services with how much is linked to each.
func (s *Store) Services(ctx context.Context, tenantID string) ([]Service, error) {
	var out []Service
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.id::text, c.name, c.description, c.custom,
			(SELECT count(*) FROM ipam_subnets n WHERE n.service_id = c.id),
			(SELECT count(*) FROM ipam_addresses a JOIN ipam_subnets n ON n.id = a.subnet_id WHERE COALESCE(a.service_id, n.service_id) = c.id),
			(SELECT count(*) FROM ipam_vlans v WHERE v.service_id = c.id)
			FROM ipam_services c ORDER BY lower(c.name)`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Service, error) {
			var c Service
			err := r.Scan(&c.ID, &c.Name, &c.Description, &c.Custom, &c.Subnets, &c.Addresses, &c.VLANs)
			return c, err
		})
		return err
	})
	return out, err
}

// SaveService adds a service, or changes it when id is given.
func (s *Store) SaveService(ctx context.Context, a Actor, id string, in Service) (string, error) {
	name, err := clean(in.Name, "The name")
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", auth.FormError("Enter a name.")
	}
	description, err := clean(in.Description, "The description")
	if err != nil {
		return "", err
	}
	err = db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		custom, err := customJSON(ctx, tx, "service", in.Custom)
		if err != nil {
			return err
		}
		if id == "" {
			if err := tx.QueryRow(ctx, `INSERT INTO ipam_services (tenant_id, name, description, custom) VALUES ($1, $2, $3, $4) RETURNING id::text`, a.User.TenantID, name, description, custom).Scan(&id); err != nil {
				return err
			}
		} else if err := oneRow(tx.Exec(ctx, `UPDATE ipam_services SET name = $2, description = $3, custom = $4 WHERE id = $1`, id, name, description, custom)); err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.service_save", name, "")
	})
	return id, duplicate(err, "There's already a service with that name.")
}

// DeleteService removes a service. What was linked to it stays, unlinked.
func (s *Store) DeleteService(ctx context.Context, a Actor, id string) error {
	return db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM ipam_services WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.service_delete", name, "")
	})
}

// LinkedTo returns what's attached to one thing. kind is client, service, vlan or vrf.
func (s *Store) LinkedTo(ctx context.Context, tenantID, kind, id string) (Linked, error) {
	out := Linked{Subnets: []Subnet{}, Addresses: []Address{}, VLANs: []VLAN{}, Ports: []LinkedPort{}}
	// Fixed text chosen here, never taken from the request.
	columns := map[string][2]string{"client": {"client_id", "client"}, "service": {"service_id", "service"}, "vlan": {"vlan_id", "vlan"}, "vrf": {"vrf_id", "vrf"}}
	column, known := columns[kind]
	if !known {
		return out, ErrNotFound
	}
	all, err := s.Subnets(ctx, tenantID)
	if err != nil {
		return out, err
	}
	for _, n := range all {
		var match *string
		switch kind {
		case "client":
			match = n.ClientID
		case "service":
			match = n.ServiceID
		case "vlan":
			match = n.VLANID
		case "vrf":
			match = n.VRFID
		}
		if match != nil && *match == id {
			out.Subnets = append(out.Subnets, n)
		}
	}
	if kind == "client" || kind == "service" {
		vlans, err := s.VLANs(ctx, tenantID)
		if err != nil {
			return out, err
		}
		for _, v := range vlans {
			match := v.ClientID
			if kind == "service" {
				match = v.ServiceID
			}
			if match != nil && *match == id {
				out.VLANs = append(out.VLANs, v)
			}
		}
	}
	err = db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+addressColumns+addressFrom+`WHERE COALESCE(a.`+column[0]+`, n.`+column[0]+`) = $1 ORDER BY a.address LIMIT $2`, id, maxAddresses)
		if err != nil {
			return err
		}
		if out.Addresses, err = pgx.CollectRows(rows, scanAddress); err != nil {
			return err
		}
		if kind != "client" {
			return nil
		}
		var name string
		if err := tx.QueryRow(ctx, `SELECT name FROM ipam_clients WHERE id = $1`, id).Scan(&name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if len(name) < 3 {
			return nil
		}
		rows, err = tx.Query(ctx, `SELECT p.id::text, d.id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), p.name, p.alias, p.admin_up, p.oper_up, p.in_bps, p.out_bps
			FROM ports p JOIN devices d ON d.id = p.device_id WHERE p.alias ILIKE '%' || replace(replace(replace($1, '\', '\\'), '%', '\%'), '_', '\_') || '%' ORDER BY d.host, p.name LIMIT 100`, name)
		if err != nil {
			return err
		}
		out.Ports, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (LinkedPort, error) {
			var p LinkedPort
			err := r.Scan(&p.ID, &p.DeviceID, &p.DeviceName, &p.Name, &p.Alias, &p.AdminUp, &p.OperUp, &p.InBps, &p.OutBps)
			return p, err
		})
		return err
	})
	return out, err
}

// GetSpace works out what can still be made from a subnet, at every size. level lists that size's blocks.
func (s *Store) GetSpace(ctx context.Context, tenantID, id string, level int) (Space, error) {
	out := Space{Levels: []SpaceLevel{}, Blocks: []string{}, List: []string{}, Level: level}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var cidr string
		var vrf *string
		err := tx.QueryRow(ctx, `SELECT cidr::text, vrf_id::text FROM ipam_subnets WHERE id = $1`, id).Scan(&cidr, &vrf)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil {
			return err
		}
		used, children, err := occupied(ctx, tx, cidr, id, vrf)
		if err != nil {
			return err
		}
		blocks := FreeBlocks(prefix, used, children)
		for _, b := range blocks {
			if len(out.Blocks) >= 512 {
				break
			}
			out.Blocks = append(out.Blocks, b.String())
		}
		out.Levels = Levels(prefix, blocks)
		if level > prefix.Bits() && level <= prefix.Addr().BitLen() {
			out.List = BlocksAt(prefix, blocks, level, 256)
		}
		return nil
	})
	return out, err
}

// BulkChange applies one change to many addresses. Keys in Set are state, client_id, service_id,
// vlan_id and vrf_id, and an empty value clears a link.
type BulkChange struct {
	IDs    []string          `json:"ids"`
	Delete bool              `json:"delete"`
	Set    map[string]string `json:"set"`
}

// Bulk changes or deletes many addresses at once, and returns how many.
func (s *Store) Bulk(ctx context.Context, a Actor, in BulkChange) (int, error) {
	if len(in.IDs) == 0 {
		return 0, auth.FormError("Choose at least one address.")
	}
	if len(in.IDs) > maxAddresses {
		return 0, auth.FormError(fmt.Sprintf("Change up to %d addresses at a time.", maxAddresses))
	}
	sets := []string{}
	args := []any{in.IDs}
	for _, key := range []string{"state", "client_id", "service_id", "vlan_id", "vrf_id"} {
		value, present := in.Set[key]
		if !present {
			continue
		}
		args = append(args, noEmpty(&value))
		if key == "state" {
			if !slices.Contains([]string{"active", "reserved", "offline", "dhcp"}, value) {
				return 0, auth.FormError("Choose a state from the list.")
			}
			sets = append(sets, fmt.Sprintf("state = $%d", len(args)))
			continue
		}
		sets = append(sets, fmt.Sprintf("%s = $%d::uuid", key, len(args)))
	}
	if !in.Delete && len(sets) == 0 {
		return 0, auth.FormError("Choose what to change.")
	}
	changed := 0
	err := db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		query := `UPDATE ipam_addresses SET ` + strings.Join(sets, ", ") + `, source = 'manual' WHERE id = ANY($1::uuid[]) RETURNING subnet_id::text`
		action := "ipam.address_bulk_change"
		if in.Delete {
			query, args, action = `DELETE FROM ipam_addresses WHERE id = ANY($1::uuid[]) RETURNING subnet_id::text`, args[:1], "ipam.address_bulk_delete"
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		subnets, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		changed = len(subnets)
		slices.Sort(subnets)
		for _, subnet := range slices.Compact(subnets) {
			if err := record(ctx, tx, a, action, fmt.Sprintf("%d addresses", changed), subnet); err != nil {
				return err
			}
		}
		return nil
	})
	return changed, friendlyLink(err)
}
