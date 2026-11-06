package device

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// A tenant can give its devices fields of its own, such as owner, contract, rack or circuit ID.
// Values are text, checked against the field's kind, and kept on the device by field id.

// Field kinds.
var fieldKinds = []string{"text", "number", "date", "choice", "link"}

const (
	maxFields      = 40
	maxFieldValue  = 500
	maxFieldChoice = 50
)

// ErrUnknownField is returned for a field that doesn't exist in this tenant.
var ErrUnknownField = errors.New("unknown device field")

// Field is one of a tenant's own device fields.
type Field struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	Choices    []string  `json:"choices"`
	ShowInList bool      `json:"show_in_list"`
	Position   int       `json:"position"`
	Used       int       `json:"used"` // devices with a value
	CreatedAt  time.Time `json:"created_at"`
}

func (f *Field) check() error {
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" || len(f.Name) > 60 {
		return auth.FormError("Give the field a name of up to 60 characters.")
	}
	if !slices.Contains(fieldKinds, f.Kind) {
		return auth.FormError("Choose what kind of value the field holds.")
	}
	choices := []string{}
	for _, c := range f.Choices {
		if c = strings.TrimSpace(c); c != "" && !slices.Contains(choices, c) {
			if len(c) > 100 {
				return auth.FormError("Keep each choice to 100 characters.")
			}
			choices = append(choices, c)
		}
	}
	if f.Kind == "choice" && len(choices) == 0 {
		return auth.FormError("List the choices, one per line.")
	}
	if len(choices) > maxFieldChoice {
		return auth.FormError(fmt.Sprintf("A field can have up to %d choices.", maxFieldChoice))
	}
	if f.Kind != "choice" {
		choices = []string{}
	}
	f.Choices = choices
	return nil
}

// checkValue tidies one value for a field, or says what's wrong with it. An empty value clears it.
func (f Field) checkValue(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if len(v) > maxFieldValue {
		return "", auth.FormError(fmt.Sprintf("%s is too long.", f.Name))
	}
	switch f.Kind {
	case "number":
		n, err := strconv.ParseFloat(strings.ReplaceAll(v, ",", ""), 64)
		if err != nil {
			return "", auth.FormError(fmt.Sprintf("%s must be a number.", f.Name))
		}
		return strconv.FormatFloat(n, 'f', -1, 64), nil
	case "date":
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return "", auth.FormError(fmt.Sprintf("%s must be a date such as 2027-03-31.", f.Name))
		}
	case "choice":
		if !slices.Contains(f.Choices, v) {
			return "", auth.FormError(fmt.Sprintf("%s must be one of its choices.", f.Name))
		}
	case "link":
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return "", auth.FormError(fmt.Sprintf("%s must be a web address starting with https://.", f.Name))
		}
	}
	return v, nil
}

// Fields lists a tenant's device fields in their order.
func (s *Store) Fields(ctx context.Context, tenantID string) ([]Field, error) {
	out := []Field{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = listFields(ctx, tx)
		return err
	})
	return out, err
}

func listFields(ctx context.Context, tx pgx.Tx) ([]Field, error) {
	rows, err := tx.Query(ctx, `
		SELECT f.id::text, f.name, f.kind, f.choices, f.show_in_list, f.position,
		       (SELECT count(*) FROM devices d WHERE d.custom ? f.id::text)::int, f.created_at
		FROM device_fields f ORDER BY f.position, f.created_at`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Field])
}

// SaveField adds a field, or changes one when f.ID is set. Changing a choice field's choices
// leaves values no longer offered as they are.
func (s *Store) SaveField(ctx context.Context, user auth.User, ip string, f Field) (string, error) {
	if err := f.check(); err != nil {
		return "", err
	}
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var err error
		if f.ID == "" {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM device_fields`).Scan(&n); err != nil {
				return err
			}
			if n >= maxFields {
				return auth.FormError(fmt.Sprintf("A tenant can have up to %d device fields.", maxFields))
			}
			err = tx.QueryRow(ctx, `
				INSERT INTO device_fields (tenant_id, name, kind, choices, show_in_list, position)
				VALUES ($1, $2, $3, $4, $5, (SELECT COALESCE(max(position), 0) + 1 FROM device_fields)) RETURNING id::text`,
				user.TenantID, f.Name, f.Kind, f.Choices, f.ShowInList).Scan(&f.ID)
		} else {
			var tag interface{ RowsAffected() int64 }
			tag, err = tx.Exec(ctx, `UPDATE device_fields SET name = $2, kind = $3, choices = $4, show_in_list = $5 WHERE id = $1`, f.ID, f.Name, f.Kind, f.Choices, f.ShowInList)
			if err == nil && tag.RowsAffected() == 0 {
				return ErrUnknownField
			}
		}
		if err != nil {
			if strings.Contains(err.Error(), "device_fields_tenant_id_name_key") {
				return auth.FormError("There's already a field with that name.")
			}
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "device_field.save", f.Name, ip, map[string]any{"kind": f.Kind, "choices": len(f.Choices), "show_in_list": f.ShowInList})
	})
	return f.ID, err
}

// DeleteField removes a field and its value from every device.
func (s *Store) DeleteField(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM device_fields WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknownField
		}
		if err != nil {
			return err
		}
		// Only administrators, who see every device in the tenant, can delete a field.
		if _, err := tx.Exec(ctx, `UPDATE devices SET custom = custom - $1 WHERE custom ? $1`, id); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "device_field.delete", name, ip, nil)
	})
}

// SetFieldValues changes some of one device's field values; an empty value clears that field.
func (s *Store) SetFieldValues(ctx context.Context, user auth.User, ip, deviceID string, values map[string]string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		fields, err := listFields(ctx, tx)
		if err != nil {
			return err
		}
		var current map[string]string
		var name string
		err = tx.QueryRow(ctx, `SELECT custom, COALESCE(NULLIF(display_name, ''), NULLIF(sys_name, ''), host) FROM devices WHERE id = $1`, deviceID).Scan(&current, &name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if current == nil {
			current = map[string]string{}
		}
		var changed []string
		for id, raw := range values {
			i := slices.IndexFunc(fields, func(f Field) bool { return f.ID == id })
			if i < 0 {
				return auth.FormError("One of those fields no longer exists. Reload the page.")
			}
			v, err := fields[i].checkValue(raw)
			if err != nil {
				return err
			}
			if current[id] == v {
				continue
			}
			if v == "" {
				delete(current, id)
			} else {
				current[id] = v
			}
			changed = append(changed, fields[i].Name)
		}
		if len(changed) == 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE devices SET custom = $2 WHERE id = $1`, deviceID, current); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "device.fields", name, ip, map[string]any{"fields": changed})
	})
}
