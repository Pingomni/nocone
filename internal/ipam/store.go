package ipam

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// ErrNotFound means the thing doesn't exist, or belongs to someone else.
var ErrNotFound = errors.New("not found")

const (
	maxText       = 500
	maxAddresses  = 5000
	maxImportRows = 20000
	// DefaultSection holds subnets found on devices until someone files them elsewhere.
	DefaultSection = "Discovered"
)

// Actor is who is making a change, for the change log.
type Actor struct {
	User auth.User
	IP   string
}

// Section groups subnets, for example by customer or purpose.
type Section struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Subnets     int    `json:"subnets"`
}

// VRF is a separate routing table, in which the same addresses can be used again.
type VRF struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	RD          string            `json:"rd"`
	Description string            `json:"description"`
	Source      string            `json:"source"`
	Subnets     int               `json:"subnets"`
	ClientID    *string           `json:"client_id"`
	ClientName  string            `json:"client_name"`
	Custom      map[string]string `json:"custom"`
}

// VLAN is a VLAN number and its meaning.
type VLAN struct {
	ID          string            `json:"id"`
	Number      int               `json:"number"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Source      string            `json:"source"`
	Subnets     int               `json:"subnets"`
	Devices     int               `json:"devices"`
	ClientID    *string           `json:"client_id"`
	ClientName  string            `json:"client_name"`
	ServiceID   *string           `json:"service_id"`
	ServiceName string            `json:"service_name"`
	Custom      map[string]string `json:"custom"`
}

// Subnet is a block of addresses and how much of it is used.
type Subnet struct {
	ID          string            `json:"id"`
	SectionID   string            `json:"section_id"`
	SectionName string            `json:"section_name"`
	VRFID       *string           `json:"vrf_id"`
	VRFName     string            `json:"vrf_name"`
	VLANID      *string           `json:"vlan_id"`
	VLANNumber  *int              `json:"vlan_number"`
	VLANName    string            `json:"vlan_name"`
	CIDR        string            `json:"cidr"`
	Description string            `json:"description"`
	Location    string            `json:"location"`
	Threshold   int               `json:"threshold"`
	Scan        bool              `json:"scan"`
	Source      string            `json:"source"`
	ParentID    *string           `json:"parent_id"`
	ClientID    *string           `json:"client_id"`
	ClientName  string            `json:"client_name"`
	ServiceID   *string           `json:"service_id"`
	ServiceName string            `json:"service_name"`
	Custom      map[string]string `json:"custom"`
	// Used is what's in use now, Reserved is held for later, and Taken adds smaller subnets carved out of it.
	Used          int    `json:"used"`
	Reserved      int    `json:"reserved"`
	Taken         string `json:"taken"`
	FreeCount     string `json:"free_count"`
	direct        int
	Capacity      string     `json:"capacity"`
	Percent       float64    `json:"percent"`
	Scanning      bool       `json:"scanning"`
	LastScanAt    *time.Time `json:"last_scan_at"`
	LastScanAlive *int       `json:"last_scan_alive"`
}

// Address is one address someone recorded, or NOCOne saw.
type Address struct {
	ID          string     `json:"id"`
	SubnetID    string     `json:"subnet_id"`
	Address     string     `json:"address"`
	State       string     `json:"state"`
	Hostname    string     `json:"hostname"`
	Description string     `json:"description"`
	Owner       string     `json:"owner"`
	MAC         string     `json:"mac"`
	DeviceID    *string    `json:"device_id"`
	DeviceName  string     `json:"device_name"`
	Port        string     `json:"port"`
	SeenOn      string     `json:"seen_on"`
	Source      string     `json:"source"`
	LastSeen    *time.Time `json:"last_seen"`
	// The address's own links. An empty VLAN or VRF means it follows its subnet, and the names say what applies.
	ClientID    *string           `json:"client_id"`
	ClientName  string            `json:"client_name"`
	ServiceID   *string           `json:"service_id"`
	ServiceName string            `json:"service_name"`
	VLANID      *string           `json:"vlan_id"`
	VLANNumber  *int              `json:"vlan_number"`
	VLANName    string            `json:"vlan_name"`
	VRFID       *string           `json:"vrf_id"`
	VRFName     string            `json:"vrf_name"`
	SubnetCIDR  string            `json:"subnet_cidr"`
	DNSName     string            `json:"dns_name"`
	DNSStatus   string            `json:"dns_status"`
	DNSChecked  *time.Time        `json:"dns_checked_at"`
	Custom      map[string]string `json:"custom"`
}

// SubnetDetail is a subnet with everything inside it.
type SubnetDetail struct {
	Subnet
	Addresses []Address   `json:"addresses"`
	Children  []Subnet    `json:"children"`
	Free      []FreeRange `json:"free"`
	NextFree  string      `json:"next_free"`
	Truncated bool        `json:"truncated"`
}

// Change is one line of a subnet's history.
type Change struct {
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Target string    `json:"target"`
}

// Store reads and changes the address plan.
type Store struct{ pool *pgxpool.Pool }

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

func clean(text string, label string) (string, error) {
	text = strings.TrimSpace(text)
	if len(text) > maxText {
		return "", auth.FormError(label + " is too long.")
	}
	return text, nil
}

func duplicate(err error, message string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return auth.FormError(message)
	}
	return err
}

func record(ctx context.Context, tx pgx.Tx, a Actor, action, target, subnet string) error {
	return auth.Audit(ctx, tx, a.User.TenantID, a.User.ID, a.User.Username, action, target, a.IP, map[string]any{"subnet": subnet})
}

func oneRow(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Sections lists sections.
func (s *Store) Sections(ctx context.Context, tenantID string) ([]Section, error) {
	var out []Section
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.id::text, c.name, c.description, (SELECT count(*) FROM ipam_subnets n WHERE n.section_id = c.id) FROM ipam_sections c ORDER BY c.name`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Section, error) {
			var c Section
			err := r.Scan(&c.ID, &c.Name, &c.Description, &c.Subnets)
			return c, err
		})
		return err
	})
	return out, err
}

// SaveSection adds a section, or changes it when id is given.
func (s *Store) SaveSection(ctx context.Context, a Actor, id string, in Section) (string, error) {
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
		if id == "" {
			err := tx.QueryRow(ctx, `INSERT INTO ipam_sections (tenant_id, name, description) VALUES ($1, $2, $3) RETURNING id::text`, a.User.TenantID, name, description).Scan(&id)
			if err != nil {
				return err
			}
		} else if err := oneRow(tx.Exec(ctx, `UPDATE ipam_sections SET name = $2, description = $3 WHERE id = $1`, id, name, description)); err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.section_save", name, "")
	})
	return id, duplicate(err, "There's already a section with that name.")
}

// DeleteSection removes an empty section.
func (s *Store) DeleteSection(ctx context.Context, a Actor, id string) error {
	return db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var held int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM ipam_subnets WHERE section_id = $1`, id).Scan(&held); err != nil {
			return err
		}
		if held > 0 {
			return auth.FormError("Move or delete this section's subnets first.")
		}
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM ipam_sections WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.section_delete", name, "")
	})
}

// VRFs lists VRFs.
func (s *Store) VRFs(ctx context.Context, tenantID string) ([]VRF, error) {
	var out []VRF
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT v.id::text, v.name, v.rd, v.description, v.source, (SELECT count(*) FROM ipam_subnets n WHERE n.vrf_id = v.id), v.client_id::text, COALESCE(c.name, ''), v.custom
			FROM ipam_vrfs v LEFT JOIN ipam_clients c ON c.id = v.client_id ORDER BY v.name`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (VRF, error) {
			var v VRF
			err := r.Scan(&v.ID, &v.Name, &v.RD, &v.Description, &v.Source, &v.Subnets, &v.ClientID, &v.ClientName, &v.Custom)
			return v, err
		})
		return err
	})
	return out, err
}

// SaveVRF adds a VRF, or changes it when id is given.
func (s *Store) SaveVRF(ctx context.Context, a Actor, id string, in VRF) (string, error) {
	name, err := clean(in.Name, "The name")
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", auth.FormError("Enter a name.")
	}
	rd, err := clean(in.RD, "The route distinguisher")
	if err != nil {
		return "", err
	}
	description, err := clean(in.Description, "The description")
	if err != nil {
		return "", err
	}
	err = db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		custom, err := customJSON(ctx, tx, "vrf", in.Custom)
		if err != nil {
			return err
		}
		client := noEmpty(in.ClientID)
		if id == "" {
			if err := tx.QueryRow(ctx, `INSERT INTO ipam_vrfs (tenant_id, name, rd, description, client_id, custom) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text`, a.User.TenantID, name, rd, description, client, custom).Scan(&id); err != nil {
				return err
			}
		} else if err := oneRow(tx.Exec(ctx, `UPDATE ipam_vrfs SET name = $2, rd = $3, description = $4, client_id = $5, custom = $6, source = 'manual' WHERE id = $1`, id, name, rd, description, client, custom)); err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.vrf_save", name, "")
	})
	return id, friendlyLink(duplicate(err, "There's already a VRF with that name."))
}

// DeleteVRF removes a VRF. Its subnets stay, in the main routing table.
func (s *Store) DeleteVRF(ctx context.Context, a Actor, id string) error {
	return db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM ipam_vrfs WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return duplicate(err, "A subnet with the same address already exists outside this VRF, so it can't be removed.")
		}
		return record(ctx, tx, a, "ipam.vrf_delete", name, "")
	})
}

// VLANs lists VLANs, with how many devices report each.
func (s *Store) VLANs(ctx context.Context, tenantID string) ([]VLAN, error) {
	var out []VLAN
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT v.id::text, v.number, v.name, v.description, v.source, (SELECT count(*) FROM ipam_subnets n WHERE n.vlan_id = v.id),
			(SELECT count(DISTINCT e.device_id) FROM entities e WHERE e.kind = 'vlan' AND e.attrs->>'vlan' = v.number::text),
			v.client_id::text, COALESCE(c.name, ''), v.service_id::text, COALESCE(x.name, ''), v.custom
			FROM ipam_vlans v LEFT JOIN ipam_clients c ON c.id = v.client_id LEFT JOIN ipam_services x ON x.id = v.service_id ORDER BY v.number`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (VLAN, error) {
			var v VLAN
			err := r.Scan(&v.ID, &v.Number, &v.Name, &v.Description, &v.Source, &v.Subnets, &v.Devices, &v.ClientID, &v.ClientName, &v.ServiceID, &v.ServiceName, &v.Custom)
			return v, err
		})
		return err
	})
	return out, err
}

// SaveVLAN adds a VLAN, or changes it when id is given.
func (s *Store) SaveVLAN(ctx context.Context, a Actor, id string, in VLAN) (string, error) {
	if in.Number < 1 || in.Number > 4094 {
		return "", auth.FormError("A VLAN number is from 1 to 4094.")
	}
	name, err := clean(in.Name, "The name")
	if err != nil {
		return "", err
	}
	description, err := clean(in.Description, "The description")
	if err != nil {
		return "", err
	}
	err = db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		custom, err := customJSON(ctx, tx, "vlan", in.Custom)
		if err != nil {
			return err
		}
		client, service := noEmpty(in.ClientID), noEmpty(in.ServiceID)
		if id == "" {
			if err := tx.QueryRow(ctx, `INSERT INTO ipam_vlans (tenant_id, number, name, description, client_id, service_id, custom) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id::text`, a.User.TenantID, in.Number, name, description, client, service, custom).Scan(&id); err != nil {
				return err
			}
		} else if err := oneRow(tx.Exec(ctx, `UPDATE ipam_vlans SET number = $2, name = $3, description = $4, client_id = $5, service_id = $6, custom = $7, source = 'manual' WHERE id = $1`, id, in.Number, name, description, client, service, custom)); err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.vlan_save", strconv.Itoa(in.Number), "")
	})
	return id, friendlyLink(duplicate(err, "That VLAN number already exists."))
}

// DeleteVLAN removes a VLAN. Subnets using it stay.
func (s *Store) DeleteVLAN(ctx context.Context, a Actor, id string) error {
	return db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var number int
		err := tx.QueryRow(ctx, `DELETE FROM ipam_vlans WHERE id = $1 RETURNING number`, id).Scan(&number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.vlan_delete", strconv.Itoa(number), "")
	})
}

const subnetColumns = `n.id::text, n.section_id::text, c.name, n.vrf_id::text, COALESCE(f.name, ''), n.vlan_id::text, l.number, COALESCE(l.name, ''),
	n.cidr::text, n.description, n.location, n.threshold, n.scan, n.source,
	(SELECT p.id::text FROM ipam_subnets p WHERE p.cidr >> n.cidr AND p.vrf_id IS NOT DISTINCT FROM n.vrf_id ORDER BY masklen(p.cidr) DESC LIMIT 1),
	(SELECT count(*) FROM ipam_addresses a JOIN ipam_subnets o ON o.id = a.subnet_id WHERE a.address <<= n.cidr AND o.vrf_id IS NOT DISTINCT FROM n.vrf_id AND a.state IN ('active', 'dhcp')),
	(SELECT count(*) FROM ipam_addresses a JOIN ipam_subnets o ON o.id = a.subnet_id WHERE a.address <<= n.cidr AND o.vrf_id IS NOT DISTINCT FROM n.vrf_id AND a.state NOT IN ('active', 'dhcp')),
	(SELECT count(*) FROM ipam_addresses a WHERE a.subnet_id = n.id),
	n.client_id::text, COALESCE(k.name, ''), n.service_id::text, COALESCE(x.name, ''), n.custom,
	n.scan_started_at IS NOT NULL AND n.scan_started_at > now() - interval '15 minutes', n.last_scan_at, n.last_scan_alive`

const subnetFrom = ` FROM ipam_subnets n JOIN ipam_sections c ON c.id = n.section_id LEFT JOIN ipam_vrfs f ON f.id = n.vrf_id LEFT JOIN ipam_vlans l ON l.id = n.vlan_id LEFT JOIN ipam_clients k ON k.id = n.client_id LEFT JOIN ipam_services x ON x.id = n.service_id `

func scanSubnet(r pgx.CollectableRow) (Subnet, error) {
	var n Subnet
	if err := r.Scan(&n.ID, &n.SectionID, &n.SectionName, &n.VRFID, &n.VRFName, &n.VLANID, &n.VLANNumber, &n.VLANName, &n.CIDR, &n.Description, &n.Location, &n.Threshold, &n.Scan, &n.Source, &n.ParentID, &n.Used, &n.Reserved, &n.direct, &n.ClientID, &n.ClientName, &n.ServiceID, &n.ServiceName, &n.Custom, &n.Scanning, &n.LastScanAt, &n.LastScanAlive); err != nil {
		return n, err
	}
	if _, err := netip.ParsePrefix(n.CIDR); err != nil {
		return n, fmt.Errorf("stored subnet %q: %w", n.CIDR, err)
	}
	return n, nil
}

// fillUse works out how much of a subnet is taken, given its direct children. An address outside a
// child counts once. A child counts for all its addresses, except a parent's network and broadcast,
// which were never available.
func fillUse(n *Subnet, children []Subnet) {
	prefix, err := netip.ParsePrefix(n.CIDR)
	if err != nil {
		return
	}
	capacity := Capacity(prefix)
	taken := big.NewInt(int64(n.direct))
	first, last, reserved := reservedEnds(prefix)
	for _, child := range children {
		c, err := netip.ParsePrefix(child.CIDR)
		if err != nil {
			continue
		}
		size := new(big.Int).Lsh(big.NewInt(1), uint(hostBits(c)))
		if reserved && c.Contains(first) {
			size.Sub(size, big.NewInt(1))
		}
		if reserved && c.Contains(last) {
			size.Sub(size, big.NewInt(1))
		}
		taken.Add(taken, size)
	}
	if taken.Cmp(capacity) > 0 {
		taken.Set(capacity)
	}
	n.Capacity = capacity.String()
	n.Taken = taken.String()
	n.FreeCount = new(big.Int).Sub(capacity, taken).String()
	share, _ := new(big.Rat).SetFrac(new(big.Int).Mul(taken, big.NewInt(100)), capacity).Float64()
	n.Percent = min(share, 100)
}

func fillAllUse(list []Subnet) {
	children := map[string][]Subnet{}
	for _, n := range list {
		if n.ParentID != nil {
			children[*n.ParentID] = append(children[*n.ParentID], n)
		}
	}
	for i := range list {
		fillUse(&list[i], children[list[i].ID])
	}
}

// Subnets lists every subnet, in address order.
func (s *Store) Subnets(ctx context.Context, tenantID string) ([]Subnet, error) {
	var out []Subnet
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+subnetColumns+subnetFrom+`ORDER BY family(n.cidr), n.cidr`)
		if err != nil {
			return err
		}
		if out, err = pgx.CollectRows(rows, scanSubnet); err != nil {
			return err
		}
		fillAllUse(out)
		return nil
	})
	return out, err
}

// GetSubnet returns a subnet and what's inside it.
func (s *Store) GetSubnet(ctx context.Context, tenantID, id string) (SubnetDetail, error) {
	var d SubnetDetail
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+subnetColumns+subnetFrom+`WHERE n.id = $1`, id)
		if err != nil {
			return err
		}
		subnet, err := pgx.CollectExactlyOneRow(rows, scanSubnet)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		d.Subnet = subnet
		if d.Addresses, err = subnetAddresses(ctx, tx, id); err != nil {
			return err
		}
		if d.Truncated = len(d.Addresses) > maxAddresses; d.Truncated {
			d.Addresses = d.Addresses[:maxAddresses]
		}
		rows, err = tx.Query(ctx, `SELECT `+subnetColumns+subnetFrom+`WHERE n.cidr << $1::cidr AND n.vrf_id IS NOT DISTINCT FROM $2::uuid ORDER BY n.cidr`, d.CIDR, d.VRFID)
		if err != nil {
			return err
		}
		all, err := pgx.CollectRows(rows, scanSubnet)
		if err != nil {
			return err
		}
		fillAllUse(all)
		// Only direct children: anything deeper shows when you open them.
		d.Children = []Subnet{}
		for _, child := range all {
			if child.ParentID != nil && *child.ParentID == id {
				d.Children = append(d.Children, child)
			}
		}
		fillUse(&d.Subnet, d.Children)
		d.Free, d.NextFree, err = freeSpace(ctx, tx, d.CIDR, id, d.VRFID)
		return err
	})
	return d, err
}

const addressColumns = `a.id::text, a.subnet_id::text, host(a.address), a.state, a.hostname, a.description, a.owner, a.mac, a.device_id::text,
	COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host, ''), a.port, a.seen_on, a.source, a.last_seen,
	a.client_id::text, COALESCE(k.name, ''), a.service_id::text, COALESCE(x.name, ''), a.vlan_id::text, l.number, COALESCE(l.name, ''),
	a.vrf_id::text, COALESCE(f.name, ''), n.cidr::text, a.custom, a.dns_name, a.dns_status, a.dns_checked_at`

// A link set on the address wins, and otherwise it follows its subnet.
const addressFrom = ` FROM ipam_addresses a JOIN ipam_subnets n ON n.id = a.subnet_id LEFT JOIN devices d ON d.id = a.device_id
	LEFT JOIN ipam_clients k ON k.id = COALESCE(a.client_id, n.client_id) LEFT JOIN ipam_services x ON x.id = COALESCE(a.service_id, n.service_id)
	LEFT JOIN ipam_vlans l ON l.id = COALESCE(a.vlan_id, n.vlan_id) LEFT JOIN ipam_vrfs f ON f.id = COALESCE(a.vrf_id, n.vrf_id) `

func scanAddress(r pgx.CollectableRow) (Address, error) {
	var a Address
	err := r.Scan(&a.ID, &a.SubnetID, &a.Address, &a.State, &a.Hostname, &a.Description, &a.Owner, &a.MAC, &a.DeviceID, &a.DeviceName, &a.Port, &a.SeenOn, &a.Source, &a.LastSeen,
		&a.ClientID, &a.ClientName, &a.ServiceID, &a.ServiceName, &a.VLANID, &a.VLANNumber, &a.VLANName, &a.VRFID, &a.VRFName, &a.SubnetCIDR, &a.Custom, &a.DNSName, &a.DNSStatus, &a.DNSChecked)
	return a, err
}

func subnetAddresses(ctx context.Context, tx pgx.Tx, id string) ([]Address, error) {
	rows, err := tx.Query(ctx, `SELECT `+addressColumns+addressFrom+`WHERE a.subnet_id = $1 ORDER BY a.address LIMIT $2`, id, maxAddresses+1)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanAddress)
}

// occupied returns the addresses filed directly in a subnet, and the subnets inside it.
func occupied(ctx context.Context, tx pgx.Tx, cidr, id string, vrf *string) ([]netip.Addr, []netip.Prefix, error) {
	rows, err := tx.Query(ctx, `SELECT host(address) FROM ipam_addresses WHERE subnet_id = $1`, id)
	if err != nil {
		return nil, nil, err
	}
	texts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, err
	}
	used := make([]netip.Addr, 0, len(texts))
	for _, text := range texts {
		if addr, err := netip.ParseAddr(text); err == nil {
			used = append(used, addr)
		}
	}
	rows, err = tx.Query(ctx, `SELECT cidr::text FROM ipam_subnets WHERE cidr << $1::cidr AND vrf_id IS NOT DISTINCT FROM $2::uuid`, cidr, vrf)
	if err != nil {
		return nil, nil, err
	}
	inner, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, err
	}
	children := make([]netip.Prefix, 0, len(inner))
	for _, text := range inner {
		if child, err := netip.ParsePrefix(text); err == nil {
			children = append(children, child)
		}
	}
	return used, children, nil
}

func freeSpace(ctx context.Context, tx pgx.Tx, cidr, id string, vrf *string) ([]FreeRange, string, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		return nil, "", err
	}
	used, children, err := occupied(ctx, tx, cidr, id, vrf)
	if err != nil {
		return nil, "", err
	}
	free := FreeRanges(prefix, used, children)
	next := ""
	if len(free) > 0 {
		next = free[0].First
	}
	return free, next, nil
}

// SubnetInput is what can be set on a subnet.
type SubnetInput struct {
	CIDR        string            `json:"cidr"`
	SectionID   string            `json:"section_id"`
	VRFID       *string           `json:"vrf_id"`
	VLANID      *string           `json:"vlan_id"`
	Description string            `json:"description"`
	Location    string            `json:"location"`
	Threshold   int               `json:"threshold"`
	Scan        bool              `json:"scan"`
	ClientID    *string           `json:"client_id"`
	ServiceID   *string           `json:"service_id"`
	Custom      map[string]string `json:"custom"`
}

func noEmpty(id *string) *string {
	if id != nil && *id == "" {
		return nil
	}
	return id
}

func (in *SubnetInput) validate() error {
	var err error
	if in.Description, err = clean(in.Description, "The description"); err != nil {
		return err
	}
	if in.Location, err = clean(in.Location, "The location"); err != nil {
		return err
	}
	if in.Threshold < 0 || in.Threshold > 100 {
		return auth.FormError("The warning level is a percentage from 0 to 100.")
	}
	in.VRFID, in.VLANID, in.ClientID, in.ServiceID = noEmpty(in.VRFID), noEmpty(in.VLANID), noEmpty(in.ClientID), noEmpty(in.ServiceID)
	return nil
}

func scannable(p netip.Prefix) error {
	if !p.Addr().Is4() || p.Bits() < minScanBits {
		return auth.FormError(fmt.Sprintf("Only IPv4 subnets of /%d or smaller can be scanned.", minScanBits))
	}
	return nil
}

// AddSubnet records a subnet. Addresses already filed in a larger subnet move into it.
func (s *Store) AddSubnet(ctx context.Context, a Actor, in SubnetInput) (string, error) {
	prefix, err := ParsePrefix(in.CIDR)
	if err != nil {
		return "", auth.FormError(err.Error())
	}
	if err := in.validate(); err != nil {
		return "", err
	}
	if in.Scan {
		if err := scannable(prefix); err != nil {
			return "", err
		}
	}
	var id string
	err = db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var inserted error
		id, inserted = insertSubnet(ctx, tx, a.User.TenantID, prefix, in, "manual")
		if inserted != nil {
			return inserted
		}
		return record(ctx, tx, a, "ipam.subnet_add", prefix.String(), id)
	})
	return id, friendly(err)
}

func friendlyLink(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return auth.FormError("That section, client, service, VRF or VLAN no longer exists.")
	}
	if errors.As(err, &pgErr) && pgErr.Code == "22P02" {
		return auth.FormError("Choose from the lists.")
	}
	return err
}

func friendly(err error) error {
	err = friendlyLink(err)
	return duplicate(err, "That subnet already exists in this routing table.")
}

func insertSubnet(ctx context.Context, tx pgx.Tx, tenantID string, prefix netip.Prefix, in SubnetInput, source string) (string, error) {
	var id string
	custom, err := customJSON(ctx, tx, "subnet", in.Custom)
	if err != nil {
		return "", err
	}
	err = tx.QueryRow(ctx, `INSERT INTO ipam_subnets (tenant_id, section_id, vrf_id, vlan_id, cidr, description, location, threshold, scan, source, client_id, service_id, custom)
		VALUES ($1, $2, $3, $4, $5::cidr, $6, $7, $8, $9, $10, $11, $12, $13) RETURNING id::text`, tenantID, in.SectionID, in.VRFID, in.VLANID, prefix.String(), in.Description, in.Location, in.Threshold, in.Scan, source, in.ClientID, in.ServiceID, custom).Scan(&id)
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `UPDATE ipam_addresses a SET subnet_id = $1 FROM ipam_subnets old
		WHERE a.subnet_id = old.id AND old.id <> $1 AND old.vrf_id IS NOT DISTINCT FROM $2::uuid AND a.address <<= $3::cidr AND masklen(old.cidr) < $4`, id, in.VRFID, prefix.String(), prefix.Bits())
	return id, err
}

// UpdateSubnet changes a subnet, including its range. A new range must still hold every address filed
// in the subnet, so nothing someone wrote ends up in the wrong place.
func (s *Store) UpdateSubnet(ctx context.Context, a Actor, id string, in SubnetInput) error {
	if err := in.validate(); err != nil {
		return err
	}
	err := db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var current string
		err := tx.QueryRow(ctx, `SELECT cidr::text FROM ipam_subnets WHERE id = $1 FOR UPDATE`, id).Scan(&current)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		prefix, err := netip.ParsePrefix(current)
		if err != nil {
			return err
		}
		resized := false
		if strings.TrimSpace(in.CIDR) != "" {
			wanted, err := ParsePrefix(in.CIDR)
			if err != nil {
				return auth.FormError(err.Error())
			}
			if wanted != prefix {
				var outside int
				if err := tx.QueryRow(ctx, `SELECT count(*) FROM ipam_addresses WHERE subnet_id = $1 AND NOT address <<= $2::cidr`, id, wanted.String()).Scan(&outside); err != nil {
					return err
				}
				if outside > 0 {
					return auth.FormError(fmt.Sprintf("%d addresses here are outside %s. Move or delete them first.", outside, wanted))
				}
				prefix, resized = wanted, true
			}
		}
		if in.Scan {
			if err := scannable(prefix); err != nil {
				return err
			}
		}
		custom, err := customJSON(ctx, tx, "subnet", in.Custom)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE ipam_subnets SET cidr = $2::cidr, section_id = $3, vrf_id = $4, vlan_id = $5, description = $6, location = $7, threshold = $8, scan = $9, client_id = $10, service_id = $11, custom = $12, source = 'manual' WHERE id = $1`,
			id, prefix.String(), in.SectionID, in.VRFID, in.VLANID, in.Description, in.Location, in.Threshold, in.Scan, in.ClientID, in.ServiceID, custom); err != nil {
			return err
		}
		if resized {
			// Grown, it takes addresses in from anything larger around it.
			if _, err := tx.Exec(ctx, `UPDATE ipam_addresses a SET subnet_id = $1 FROM ipam_subnets old
				WHERE a.subnet_id = old.id AND old.id <> $1 AND old.vrf_id IS NOT DISTINCT FROM $2::uuid AND a.address <<= $3::cidr AND masklen(old.cidr) < $4`, id, in.VRFID, prefix.String(), prefix.Bits()); err != nil {
				return err
			}
		}
		return record(ctx, tx, a, "ipam.subnet_change", prefix.String(), id)
	})
	return friendly(err)
}

// DeleteSubnet removes a subnet. Addresses move to the subnet around it, if there is one.
func (s *Store) DeleteSubnet(ctx context.Context, a Actor, id string) error {
	return db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var cidr string
		var vrf *string
		err := tx.QueryRow(ctx, `SELECT cidr::text, vrf_id::text FROM ipam_subnets WHERE id = $1`, id).Scan(&cidr, &vrf)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE ipam_addresses SET subnet_id = p.id
			FROM (SELECT id FROM ipam_subnets WHERE cidr >> $2::cidr AND vrf_id IS NOT DISTINCT FROM $3::uuid ORDER BY masklen(cidr) DESC LIMIT 1) p WHERE subnet_id = $1`, id, cidr, vrf); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM ipam_subnets WHERE id = $1`, id); err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.subnet_delete", cidr, id)
	})
}

// AddressInput is what someone can record about an address.
type AddressInput struct {
	SubnetID    string            `json:"subnet_id"`
	Address     string            `json:"address"`
	State       string            `json:"state"`
	Hostname    string            `json:"hostname"`
	Description string            `json:"description"`
	Owner       string            `json:"owner"`
	MAC         string            `json:"mac"`
	ClientID    *string           `json:"client_id"`
	ServiceID   *string           `json:"service_id"`
	VLANID      *string           `json:"vlan_id"`
	VRFID       *string           `json:"vrf_id"`
	Custom      map[string]string `json:"custom"`
}

func (in *AddressInput) validate() error {
	var err error
	if in.Hostname, err = clean(in.Hostname, "The hostname"); err != nil {
		return err
	}
	if in.Description, err = clean(in.Description, "The description"); err != nil {
		return err
	}
	if in.Owner, err = clean(in.Owner, "The owner"); err != nil {
		return err
	}
	in.ClientID, in.ServiceID, in.VLANID, in.VRFID = noEmpty(in.ClientID), noEmpty(in.ServiceID), noEmpty(in.VLANID), noEmpty(in.VRFID)
	if in.State == "" {
		in.State = "active"
	}
	if !slices.Contains([]string{"active", "reserved", "offline", "dhcp"}, in.State) {
		return auth.FormError("Choose a state from the list.")
	}
	in.MAC = strings.TrimSpace(in.MAC)
	if in.MAC != "" {
		hw, err := net.ParseMAC(in.MAC)
		if err != nil {
			return auth.FormError("That isn't a MAC address.")
		}
		in.MAC = hw.String()
	}
	return nil
}

// subnetFor finds the subnet an address belongs in, starting from the one given.
func subnetFor(ctx context.Context, tx pgx.Tx, id string, address netip.Addr) (string, netip.Prefix, *string, error) {
	var cidr string
	var vrf *string
	err := tx.QueryRow(ctx, `SELECT cidr::text, vrf_id::text FROM ipam_subnets WHERE id = $1`, id).Scan(&cidr, &vrf)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", netip.Prefix{}, nil, ErrNotFound
	}
	if err != nil {
		return "", netip.Prefix{}, nil, err
	}
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		return "", netip.Prefix{}, nil, err
	}
	if !prefix.Contains(address) {
		return "", netip.Prefix{}, nil, auth.FormError(address.String() + " isn't in " + cidr + ".")
	}
	if !Usable(prefix, address) {
		return "", netip.Prefix{}, nil, auth.FormError(address.String() + " is the network or broadcast address of " + cidr + ".")
	}
	err = tx.QueryRow(ctx, `SELECT id::text, cidr::text FROM ipam_subnets WHERE cidr >>= $1::inet AND vrf_id IS NOT DISTINCT FROM $2::uuid ORDER BY masklen(cidr) DESC LIMIT 1`, address.String(), vrf).Scan(&id, &cidr)
	if err != nil {
		return "", netip.Prefix{}, nil, err
	}
	prefix, err = netip.ParsePrefix(cidr)
	return id, prefix, vrf, err
}

// AddAddress records an address, in the most specific subnet that holds it.
func (s *Store) AddAddress(ctx context.Context, a Actor, in AddressInput) (string, error) {
	if err := in.validate(); err != nil {
		return "", err
	}
	address, err := netip.ParseAddr(strings.TrimSpace(in.Address))
	if err != nil {
		return "", auth.FormError("That isn't an IP address.")
	}
	address = address.Unmap()
	var id string
	err = db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		subnet, _, _, err := subnetFor(ctx, tx, in.SubnetID, address)
		if err != nil {
			return err
		}
		custom, err := customJSON(ctx, tx, "address", in.Custom)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO ipam_addresses (tenant_id, subnet_id, address, state, hostname, description, owner, mac, client_id, service_id, vlan_id, vrf_id, custom) VALUES ($1, $2, $3::inet, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) RETURNING id::text`,
			a.User.TenantID, subnet, address.String(), in.State, in.Hostname, in.Description, in.Owner, in.MAC, in.ClientID, in.ServiceID, in.VLANID, in.VRFID, custom).Scan(&id); err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.address_add", address.String(), subnet)
	})
	return id, friendlyLink(duplicate(err, "That address is already recorded."))
}

// ReserveNext takes the first free address in a subnet. Holding the subnet's row means two people
// asking at once get different addresses.
func (s *Store) ReserveNext(ctx context.Context, a Actor, in AddressInput) (string, error) {
	if in.State == "" {
		in.State = "reserved"
	}
	if err := in.validate(); err != nil {
		return "", err
	}
	var address string
	err := db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var cidr string
		var vrf *string
		err := tx.QueryRow(ctx, `SELECT cidr::text, vrf_id::text FROM ipam_subnets WHERE id = $1 FOR UPDATE`, in.SubnetID).Scan(&cidr, &vrf)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		_, next, err := freeSpace(ctx, tx, cidr, in.SubnetID, vrf)
		if err != nil {
			return err
		}
		if next == "" {
			return auth.FormError(cidr + " is full.")
		}
		address = next
		custom, err := customJSON(ctx, tx, "address", in.Custom)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ipam_addresses (tenant_id, subnet_id, address, state, hostname, description, owner, mac, client_id, service_id, vlan_id, vrf_id, custom) VALUES ($1, $2, $3::inet, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			a.User.TenantID, in.SubnetID, next, in.State, in.Hostname, in.Description, in.Owner, in.MAC, in.ClientID, in.ServiceID, in.VLANID, in.VRFID, custom); err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.address_reserve", next, in.SubnetID)
	})
	return address, friendlyLink(err)
}

// UpdateAddress changes an address, including the address itself. It keeps what discovery saw.
func (s *Store) UpdateAddress(ctx context.Context, a Actor, id string, in AddressInput) error {
	if err := in.validate(); err != nil {
		return err
	}
	err := db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var current, subnet string
		err := tx.QueryRow(ctx, `SELECT host(address), subnet_id::text FROM ipam_addresses WHERE id = $1`, id).Scan(&current, &subnet)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if text := strings.TrimSpace(in.Address); text != "" && text != current {
			address, err := netip.ParseAddr(text)
			if err != nil {
				return auth.FormError("That isn't an IP address.")
			}
			address = address.Unmap()
			if subnet, _, _, err = subnetFor(ctx, tx, subnet, address); err != nil {
				return err
			}
			current = address.String()
		}
		custom, err := customJSON(ctx, tx, "address", in.Custom)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE ipam_addresses SET address = $2::inet, subnet_id = $3, state = $4, hostname = $5, description = $6, owner = $7, mac = $8, client_id = $9, service_id = $10, vlan_id = $11, vrf_id = $12, custom = $13, source = 'manual' WHERE id = $1`,
			id, current, subnet, in.State, in.Hostname, in.Description, in.Owner, in.MAC, in.ClientID, in.ServiceID, in.VLANID, in.VRFID, custom); err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.address_change", current, subnet)
	})
	return friendlyLink(duplicate(err, "That address is already recorded."))
}

// DeleteAddress removes an address. If a device still reports it, discovery will add it back.
func (s *Store) DeleteAddress(ctx context.Context, a Actor, id string) error {
	return db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var address, subnet string
		err := tx.QueryRow(ctx, `DELETE FROM ipam_addresses WHERE id = $1 RETURNING host(address), subnet_id::text`, id).Scan(&address, &subnet)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return record(ctx, tx, a, "ipam.address_delete", address, subnet)
	})
}

// Changes returns who changed what in a subnet, newest first.
func (s *Store) Changes(ctx context.Context, tenantID, subnet string) ([]Change, error) {
	var out []Change
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT at, actor_name, action, target FROM audit_log WHERE tenant_id = $1 AND action LIKE 'ipam.%' AND detail->>'subnet' = $2 ORDER BY at DESC LIMIT 100`, tenantID, subnet)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Change, error) {
			var c Change
			err := r.Scan(&c.At, &c.Actor, &c.Action, &c.Target)
			return c, err
		})
		return err
	})
	return out, err
}

// ImportResult says how an import went, with a reason for each row it couldn't take.
type ImportResult struct {
	Added   int      `json:"added"`
	Skipped int      `json:"skipped"`
	Errors  []string `json:"errors"`
}

// Import reads CSV text with a heading row. Headings beginning cidr make subnets, and address make addresses.
func (s *Store) Import(ctx context.Context, a Actor, text string) (ImportResult, error) {
	result := ImportResult{Errors: []string{}}
	reader := csv.NewReader(strings.NewReader(text))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	head, err := reader.Read()
	if err != nil {
		return result, auth.FormError("That file is empty, or isn't CSV.")
	}
	column := map[string]int{}
	for i, name := range head {
		column[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(name, "\xef\xbb\xbf")))] = i
	}
	_, isSubnets := column["cidr"]
	_, isAddresses := column["address"]
	if !isSubnets && !isAddresses {
		return result, auth.FormError("The first row must name its columns, with cidr for subnets or address for addresses.")
	}
	var rows [][]string
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return result, auth.FormError("That file isn't valid CSV: " + err.Error())
		}
		if rows = append(rows, row); len(rows) > maxImportRows {
			return result, auth.FormError(fmt.Sprintf("Import up to %d rows at a time.", maxImportRows))
		}
	}
	err = db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		for i, row := range rows {
			get := func(name string) string {
				if at, ok := column[name]; ok && at < len(row) {
					return strings.TrimSpace(row[at])
				}
				return ""
			}
			// One bad row shouldn't lose the others, so each gets its own savepoint.
			inner, err := tx.Begin(ctx)
			if err != nil {
				return err
			}
			var problem error
			if isSubnets {
				problem = importSubnet(ctx, inner, a.User.TenantID, get)
			} else {
				problem = importAddress(ctx, inner, a.User.TenantID, get)
			}
			if problem != nil {
				if err := inner.Rollback(ctx); err != nil {
					return err
				}
				var form auth.FormError
				if errors.As(problem, &form) {
					if len(result.Errors) < 50 {
						result.Errors = append(result.Errors, fmt.Sprintf("Row %d: %s", i+2, form.Error()))
					}
					result.Skipped++
					continue
				}
				return problem
			}
			if err := inner.Commit(ctx); err != nil {
				return err
			}
			result.Added++
		}
		kind := "addresses"
		if isSubnets {
			kind = "subnets"
		}
		return record(ctx, tx, a, "ipam.import", fmt.Sprintf("%d %s", result.Added, kind), "")
	})
	return result, err
}

func sectionNamed(ctx context.Context, tx pgx.Tx, tenantID, name string) (string, error) {
	if name == "" {
		name = "Imported"
	}
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO ipam_sections (tenant_id, name) VALUES ($1, $2) ON CONFLICT (tenant_id, name) DO UPDATE SET name = EXCLUDED.name RETURNING id::text`, tenantID, name).Scan(&id)
	return id, err
}

func importSubnet(ctx context.Context, tx pgx.Tx, tenantID string, get func(string) string) error {
	prefix, err := ParsePrefix(get("cidr"))
	if err != nil {
		return auth.FormError(err.Error())
	}
	section, err := sectionNamed(ctx, tx, tenantID, get("section"))
	if err != nil {
		return err
	}
	in := SubnetInput{SectionID: section, Description: get("description"), Location: get("location"), Threshold: 90}
	if err := in.validate(); err != nil {
		return err
	}
	if in.ClientID, err = namedLink(ctx, tx, tenantID, "ipam_clients", get("client")); err != nil {
		return err
	}
	if in.ServiceID, err = namedLink(ctx, tx, tenantID, "ipam_services", get("service")); err != nil {
		return err
	}
	if in.Custom, err = customFromColumns(ctx, tx, "subnet", get); err != nil {
		return err
	}
	if text := get("vlan"); text != "" {
		number, err := strconv.Atoi(text)
		if err != nil || number < 1 || number > 4094 {
			return auth.FormError("VLAN must be a number from 1 to 4094.")
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO ipam_vlans (tenant_id, number) VALUES ($1, $2) ON CONFLICT (tenant_id, number) DO UPDATE SET number = EXCLUDED.number RETURNING id::text`, tenantID, number).Scan(&id); err != nil {
			return err
		}
		in.VLANID = &id
	}
	if name := get("vrf"); name != "" {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO ipam_vrfs (tenant_id, name) VALUES ($1, $2) ON CONFLICT (tenant_id, name) DO UPDATE SET name = EXCLUDED.name RETURNING id::text`, tenantID, name).Scan(&id); err != nil {
			return err
		}
		in.VRFID = &id
	}
	_, err = insertSubnet(ctx, tx, tenantID, prefix, in, "manual")
	return duplicate(err, prefix.String()+" already exists.")
}

func importAddress(ctx context.Context, tx pgx.Tx, tenantID string, get func(string) string) error {
	address, err := netip.ParseAddr(get("address"))
	if err != nil {
		return auth.FormError(get("address") + " isn't an IP address.")
	}
	address = address.Unmap()
	in := AddressInput{State: get("state"), Hostname: get("hostname"), Description: get("description"), Owner: get("owner"), MAC: get("mac")}
	if err := in.validate(); err != nil {
		return err
	}
	var subnet string
	err = tx.QueryRow(ctx, `SELECT id::text FROM ipam_subnets WHERE cidr >>= $1::inet AND vrf_id IS NULL ORDER BY masklen(cidr) DESC LIMIT 1`, address.String()).Scan(&subnet)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.FormError("No subnet holds " + address.String() + ". Add the subnet first.")
	}
	if err != nil {
		return err
	}
	if in.ClientID, err = namedLink(ctx, tx, tenantID, "ipam_clients", get("client")); err != nil {
		return err
	}
	if in.ServiceID, err = namedLink(ctx, tx, tenantID, "ipam_services", get("service")); err != nil {
		return err
	}
	values, err := customFromColumns(ctx, tx, "address", get)
	if err != nil {
		return err
	}
	custom, err := customJSON(ctx, tx, "address", values)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO ipam_addresses (tenant_id, subnet_id, address, state, hostname, description, owner, mac, client_id, service_id, custom) VALUES ($1, $2, $3::inet, $4, $5, $6, $7, $8, $9, $10, $11)`,
		tenantID, subnet, address.String(), in.State, in.Hostname, in.Description, in.Owner, in.MAC, in.ClientID, in.ServiceID, custom)
	return duplicate(err, address.String()+" is already recorded.")
}

// WriteCSV writes every subnet, or one subnet's addresses when id is given, in a form Import can read.
func (s *Store) WriteCSV(ctx context.Context, tenantID, id string, w io.Writer) error {
	out := csv.NewWriter(w)
	if id == "" {
		subnets, err := s.Subnets(ctx, tenantID)
		if err != nil {
			return err
		}
		if err := out.Write([]string{"cidr", "section", "description", "vlan", "vrf", "location", "client", "service", "used", "reserved", "taken", "free", "capacity"}); err != nil {
			return err
		}
		for _, n := range subnets {
			vlan := ""
			if n.VLANNumber != nil {
				vlan = strconv.Itoa(*n.VLANNumber)
			}
			if err := out.Write([]string{n.CIDR, CSVSafe(n.SectionName), CSVSafe(n.Description), vlan, CSVSafe(n.VRFName), CSVSafe(n.Location), CSVSafe(n.ClientName), CSVSafe(n.ServiceName), strconv.Itoa(n.Used), strconv.Itoa(n.Reserved), n.Taken, n.FreeCount, n.Capacity}); err != nil {
				return err
			}
		}
	} else {
		d, err := s.GetSubnet(ctx, tenantID, id)
		if err != nil {
			return err
		}
		if err := out.Write([]string{"address", "hostname", "dns_name", "description", "owner", "client", "service", "vlan", "vrf", "mac", "state", "device", "port", "last_seen"}); err != nil {
			return err
		}
		for _, a := range d.Addresses {
			seen := ""
			if a.LastSeen != nil {
				seen = a.LastSeen.UTC().Format(time.RFC3339)
			}
			vlan := ""
			if a.VLANNumber != nil {
				vlan = strconv.Itoa(*a.VLANNumber)
			}
			if err := out.Write([]string{a.Address, CSVSafe(a.Hostname), CSVSafe(a.DNSName), CSVSafe(a.Description), CSVSafe(a.Owner), CSVSafe(a.ClientName), CSVSafe(a.ServiceName), vlan, CSVSafe(a.VRFName), a.MAC, a.State, CSVSafe(a.DeviceName), CSVSafe(a.Port), seen}); err != nil {
				return err
			}
		}
	}
	out.Flush()
	return out.Error()
}
