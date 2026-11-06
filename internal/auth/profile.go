package auth

import (
	"context"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// A tenant says how it uses NOCOne: as an ISP, a data centre, a hosting platform or a company.
// That decides what NOCOne calls the things it groups the network by (customers, or projects)
// and whether billing is shown. Each can still be changed on its own.

// OrgTypes are the ways a tenant can use NOCOne, in the order they're offered.
var OrgTypes = []string{"isp", "datacenter", "hosting", "company"}

// orgDefaults are the names and billing each type starts with.
var orgDefaults = map[string]struct {
	singular, plural string
	billing          bool
}{
	"isp":        {"Customer", "Customers", true},
	"datacenter": {"Customer", "Customers", true},
	"hosting":    {"Customer", "Customers", true},
	"company":    {"Project", "Projects", false},
}

// TenantProfile is how a tenant uses NOCOne, with the names and modules that follow from it.
type TenantProfile struct {
	// OrgType is empty until an administrator chooses; the tenant then works as an ISP.
	OrgType string `json:"org_type"`
	// Singular and Plural are what workspaces are called, such as Customer and Customers.
	Singular string `json:"singular"`
	Plural   string `json:"plural"`
	Billing  bool   `json:"billing"`
	// The names and billing as chosen, before defaults fill in; empty or nil means the type's.
	CustomSingular string `json:"custom_singular"`
	CustomPlural   string `json:"custom_plural"`
	CustomBilling  *bool  `json:"custom_billing"`
}

func (p *TenantProfile) fill() {
	kind := p.OrgType
	if kind == "" {
		kind = "isp"
	}
	d := orgDefaults[kind]
	p.Singular, p.Plural, p.Billing = d.singular, d.plural, d.billing
	if p.CustomSingular != "" {
		p.Singular = p.CustomSingular
	}
	if p.CustomPlural != "" {
		p.Plural = p.CustomPlural
	}
	if p.CustomBilling != nil {
		p.Billing = *p.CustomBilling
	}
}

// GetTenantProfile reads how a tenant uses NOCOne.
func (s *Service) GetTenantProfile(ctx context.Context, tenantID string) (TenantProfile, error) {
	var p TenantProfile
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(org_type, ''), term_singular, term_plural, billing_enabled FROM tenants WHERE id = $1`, tenantID).
		Scan(&p.OrgType, &p.CustomSingular, &p.CustomPlural, &p.CustomBilling)
	p.fill()
	return p, err
}

func cleanTerm(text string) (string, error) {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 32 {
		return "", FormError("Keep each name to 32 characters.")
	}
	return text, nil
}

// SaveTenantProfile changes how a tenant uses NOCOne. Names left empty follow the type.
func (s *Service) SaveTenantProfile(ctx context.Context, admin User, ip string, next TenantProfile) (TenantProfile, error) {
	if !slices.Contains(OrgTypes, next.OrgType) {
		return next, FormError("Choose how you use NOCOne.")
	}
	var err error
	if next.CustomSingular, err = cleanTerm(next.CustomSingular); err != nil {
		return next, err
	}
	if next.CustomPlural, err = cleanTerm(next.CustomPlural); err != nil {
		return next, err
	}
	if (next.CustomSingular == "") != (next.CustomPlural == "") {
		return next, FormError("Give both names, one and many, such as Project and Projects, or neither.")
	}
	next.fill()
	err = db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE tenants SET org_type = $2, term_singular = $3, term_plural = $4, billing_enabled = $5 WHERE id = $1`,
			admin.TenantID, next.OrgType, next.CustomSingular, next.CustomPlural, next.CustomBilling); err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "settings.profile", "how NOCOne is used", ip, map[string]any{
			"org_type": next.OrgType, "singular": next.Singular, "plural": next.Plural, "billing": next.Billing})
	})
	return next, err
}

// SetTenantType records how a new tenant, found by its name, will use NOCOne.
func (s *Service) SetTenantType(ctx context.Context, name, orgType string) error {
	_, err := s.pool.Exec(ctx, `UPDATE tenants SET org_type = $2 WHERE name = $1`, strings.TrimSpace(name), orgType)
	return err
}
