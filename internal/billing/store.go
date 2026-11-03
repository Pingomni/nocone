package billing

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// ErrNotFound means that bill isn't in this tenant.
var ErrNotFound = errors.New("bill not found")

// BillPort is a port on a bill, or one that has since left its device.
type BillPort struct {
	ID         string `json:"id"`
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Name       string `json:"name"`
	Alias      string `json:"alias"`
	Removed    bool   `json:"removed"`
}

// Bill is a customer's traffic bill.
type Bill struct {
	Terms
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	BillingDay  int        `json:"billing_day"`
	CustomerID  string     `json:"customer_id"`
	Reference   string     `json:"reference"`
	Notes       string     `json:"notes"`
	CreatedAt   time.Time  `json:"created_at"`
	LastSample  *time.Time `json:"last_sample_at"`
	PortIDs     []string   `json:"port_ids"`
	Ports       []BillPort `json:"ports,omitempty"`
	PeriodStart time.Time  `json:"period_start"`
	PeriodEnd   time.Time  `json:"period_end"`
	Usage       Usage      `json:"usage"`
	UsedPercent float64    `json:"used_percent"`
	OverBps     float64    `json:"over_bps"`
	OverBytes   float64    `json:"over_bytes"`
	Expected    int        `json:"expected_samples"`
	ExpectedNow int        `json:"expected_so_far"`
}

// ClosedPeriod is a finished period, with the terms it was measured against.
type ClosedPeriod struct {
	Terms
	Usage
	ID       string    `json:"id"`
	Start    time.Time `json:"period_start"`
	End      time.Time `json:"period_end"`
	OverBps  float64   `json:"over_bps"`
	OverByte float64   `json:"over_bytes"`
	Expected int       `json:"expected_samples"`
}

// Input is what someone enters for a bill.
type Input struct {
	Terms
	Name       string   `json:"name"`
	BillingDay int      `json:"billing_day"`
	CustomerID string   `json:"customer_id"`
	Reference  string   `json:"reference"`
	Notes      string   `json:"notes"`
	PortIDs    []string `json:"port_ids"`
}

var portID = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

// Validate checks a bill, and clears what doesn't apply to its kind.
func (b *Input) Validate() error {
	b.Name = strings.TrimSpace(b.Name)
	if b.Name == "" || len(b.Name) > 128 {
		return auth.FormError("Enter a description of up to 128 characters.")
	}
	switch b.Kind {
	case "cdr":
		if b.CommitBps <= 0 {
			return auth.FormError("Enter the committed rate.")
		}
		if b.Basis != "max" && b.Basis != "sum" {
			b.Basis = "max"
		}
		b.QuotaBytes = 0
	case "quota":
		if b.QuotaBytes <= 0 {
			return auth.FormError("Enter the transfer quota.")
		}
		b.CommitBps, b.Basis = 0, "max"
	default:
		return auth.FormError("Choose a kind of bill.")
	}
	if b.BillingDay < 1 || b.BillingDay > 31 {
		return auth.FormError("The billing day must be between 1 and 31.")
	}
	if len(b.CustomerID) > 128 || len(b.Reference) > 128 || len(b.Notes) > 2000 {
		return auth.FormError("That's too long.")
	}
	if len(b.PortIDs) == 0 || len(b.PortIDs) > 500 {
		return auth.FormError("Choose between 1 and 500 ports.")
	}
	seen := map[string]bool{}
	unique := make([]string, 0, len(b.PortIDs))
	for _, id := range b.PortIDs {
		if !portID.MatchString(id) {
			return auth.FormError("Choose ports from the list.")
		}
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	b.PortIDs = unique
	return nil
}

// Store holds bills. Every method is scoped to one tenant.
type Store struct{ pool *pgxpool.Pool }

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

const billColumns = `b.id::text, b.name, b.kind, b.basis, b.commit_bps, b.quota_bytes, b.billing_day, b.customer_id, b.reference, b.notes, b.created_at, b.last_sample_at,
	(SELECT COALESCE(array_agg(p.port_id::text), '{}') FROM bill_ports p WHERE p.bill_id = b.id)`

func scanBill(row pgx.Row) (Bill, error) {
	var b Bill
	err := row.Scan(&b.ID, &b.Name, &b.Kind, &b.Basis, &b.CommitBps, &b.QuotaBytes, &b.BillingDay, &b.CustomerID, &b.Reference, &b.Notes, &b.CreatedAt, &b.LastSample, &b.PortIDs)
	return b, err
}

func samplesBetween(ctx context.Context, tx pgx.Tx, billID string, start, end time.Time) ([]Sample, error) {
	rows, err := tx.Query(ctx, `SELECT at, in_bytes, out_bytes FROM bill_samples WHERE bill_id = $1 AND at > $2 AND at <= $3 ORDER BY at`, billID, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sample
	for rows.Next() {
		var s Sample
		if err := rows.Scan(&s.At, &s.InBytes, &s.OutBytes); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// fillCurrent works out where a bill stands in its current period.
func fillCurrent(ctx context.Context, tx pgx.Tx, b *Bill, now time.Time) error {
	b.PeriodStart, b.PeriodEnd = Period(b.BillingDay, now)
	samples, err := samplesBetween(ctx, tx, b.ID, b.PeriodStart, b.PeriodEnd)
	if err != nil {
		return err
	}
	b.Usage = Measure(samples, b.Basis)
	b.UsedPercent = UsedPercent(b.Terms, b.Usage)
	b.OverBps, b.OverBytes = Over(b.Terms, b.Usage)
	b.Expected = Expected(b.PeriodStart, b.PeriodEnd, b.CreatedAt)
	b.ExpectedNow = Expected(b.PeriodStart, now, b.CreatedAt)
	return nil
}

// List gives the tenant's bills with where each stands now.
func (s *Store) List(ctx context.Context, tenantID string, now time.Time) ([]Bill, error) {
	out := []Bill{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+billColumns+` FROM bills b ORDER BY lower(b.name)`)
		if err != nil {
			return err
		}
		for rows.Next() {
			b, err := scanBill(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, b)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range out {
			if err := fillCurrent(ctx, tx, &out[i], now); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// Get gives one bill with its ports and finished periods, newest first.
func (s *Store) Get(ctx context.Context, tenantID, id string, now time.Time) (Bill, []ClosedPeriod, error) {
	var b Bill
	periods := []ClosedPeriod{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var err error
		b, err = scanBill(tx.QueryRow(ctx, `SELECT `+billColumns+` FROM bills b WHERE b.id = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := fillCurrent(ctx, tx, &b, now); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT bp.port_id::text,
				COALESCE(p.device_id::text, x.device_id::text, ''),
				COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host, ''),
				COALESCE(p.name, x.name, ''), COALESCE(p.alias, ''), p.id IS NULL
			FROM bill_ports bp
			LEFT JOIN ports p ON p.id = bp.port_id
			LEFT JOIN deleted_ports x ON x.id = bp.port_id
			LEFT JOIN devices d ON d.id = COALESCE(p.device_id, x.device_id)
			WHERE bp.bill_id = $1 ORDER BY 3, 4`, id)
		if err != nil {
			return err
		}
		b.Ports = []BillPort{}
		for rows.Next() {
			var p BillPort
			if err := rows.Scan(&p.ID, &p.DeviceID, &p.DeviceName, &p.Name, &p.Alias, &p.Removed); err != nil {
				rows.Close()
				return err
			}
			b.Ports = append(b.Ports, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		closed, err := tx.Query(ctx, `SELECT id::text, period_start, period_end, kind, basis, commit_bps, quota_bytes, in_95_bps, out_95_bps, rate_95_bps, in_bytes, out_bytes, over_bps, over_bytes, samples, expected_samples
			FROM bill_periods WHERE bill_id = $1 ORDER BY period_start DESC LIMIT 120`, id)
		if err != nil {
			return err
		}
		defer closed.Close()
		for closed.Next() {
			var p ClosedPeriod
			if err := closed.Scan(&p.ID, &p.Start, &p.End, &p.Kind, &p.Basis, &p.CommitBps, &p.QuotaBytes, &p.In95Bps, &p.Out95Bps, &p.Rate95, &p.InBytes, &p.OutBytes, &p.OverBps, &p.OverByte, &p.Samples, &p.Expected); err != nil {
				return err
			}
			periods = append(periods, p)
		}
		return closed.Err()
	})
	return b, periods, err
}

// Samples gives a bill's samples for one period: the current one unless a start is given.
func (s *Store) Samples(ctx context.Context, tenantID, id string, at time.Time) (Bill, []Sample, error) {
	var b Bill
	var out []Sample
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var err error
		b, err = scanBill(tx.QueryRow(ctx, `SELECT `+billColumns+` FROM bills b WHERE b.id = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		start, end := Period(b.BillingDay, at)
		b.PeriodStart, b.PeriodEnd = start, end
		out, err = samplesBetween(ctx, tx, id, start, end)
		return err
	})
	return b, out, err
}

func setPorts(ctx context.Context, tx pgx.Tx, tenantID, id string, ports []string) error {
	// Row security hides other tenants' ports, so they can't be put on a bill.
	var known int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM ports WHERE id = ANY($1::uuid[])`, ports).Scan(&known); err != nil {
		return err
	}
	var gone int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM deleted_ports WHERE id = ANY($1::uuid[])`, ports).Scan(&gone); err != nil {
		return err
	}
	if known+gone != len(ports) {
		return auth.FormError("Choose ports from the list.")
	}
	if _, err := tx.Exec(ctx, `DELETE FROM bill_ports WHERE bill_id = $1`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO bill_ports (bill_id, tenant_id, port_id) SELECT $1, $2, unnest($3::uuid[])`, id, tenantID, ports)
	return err
}

func detail(in Input) map[string]any {
	return map[string]any{"kind": in.Kind, "commit_bps": in.CommitBps, "quota_bytes": in.QuotaBytes, "basis": in.Basis, "billing_day": in.BillingDay, "ports": len(in.PortIDs)}
}

// Create adds a bill, and gives its ID.
func (s *Store) Create(ctx context.Context, user auth.User, ip string, in Input) (string, error) {
	var id string
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO bills (tenant_id, name, kind, basis, commit_bps, quota_bytes, billing_day, customer_id, reference, notes)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id::text`,
			user.TenantID, in.Name, in.Kind, in.Basis, in.CommitBps, in.QuotaBytes, in.BillingDay, in.CustomerID, in.Reference, in.Notes).Scan(&id)
		if err != nil {
			return uniqueName(err)
		}
		if err := setPorts(ctx, tx, user.TenantID, id, in.PortIDs); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "bill.create", in.Name, ip, detail(in))
	})
	return id, err
}

func uniqueName(err error) error {
	if err != nil && strings.Contains(err.Error(), "bills_tenant_id_name_key") {
		return auth.FormError("There's already a bill with that description.")
	}
	return err
}

// Update changes a bill. Finished periods keep the terms they were measured against.
func (s *Store) Update(ctx context.Context, user auth.User, ip, id string, in Input) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE bills SET name = $2, kind = $3, basis = $4, commit_bps = $5, quota_bytes = $6, billing_day = $7, customer_id = $8, reference = $9, notes = $10 WHERE id = $1`,
			id, in.Name, in.Kind, in.Basis, in.CommitBps, in.QuotaBytes, in.BillingDay, in.CustomerID, in.Reference, in.Notes)
		if err != nil {
			return uniqueName(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if err := setPorts(ctx, tx, user.TenantID, id, in.PortIDs); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "bill.update", in.Name, ip, detail(in))
	})
}

// Delete removes a bill and all its history.
func (s *Store) Delete(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM bills WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "bill.delete", name, ip, nil)
	})
}
