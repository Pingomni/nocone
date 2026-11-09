package auth

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Pingomni/nocone/internal/db"
)

var safeName = regexp.MustCompile(`[^a-z0-9._@-]`)

// externalProfile is what an identity provider says about a person who has just proved who they are.
type externalProfile struct {
	Tenant, Subject, Username, Email, Name, Role, Source string
	// SyncRole makes the provider's role replace the stored one on every sign-in.
	SyncRole bool
}

const externalColumns = `id::text, tenant_id::text, username, display_name, role, totp_secret IS NOT NULL`

func scanExternal(row pgx.Row, user *User) error {
	return row.Scan(&user.ID, &user.TenantID, &user.Username, &user.DisplayName, &user.Role, &user.TwoFactorEnabled)
}

// unusableHash is the hash of a discarded random value, so nobody can use a password on the account.
func unusableHash() (string, error) {
	unusable, err := randomValue()
	if err != nil {
		return "", err
	}
	return HashPassword(unusable)
}

// provisionExternal finds the account linked to a provider's stable subject, or creates it.
// The subject links accounts, never a name or email that could be reassigned. The one exception
// is an account SCIM created: that came from the identity provider too, so its name can be linked.
func (s *Service) provisionExternal(ctx context.Context, p externalProfile, client Client) (User, error) {
	var user User
	err := scanExternal(s.pool.QueryRow(ctx, `SELECT `+externalColumns+` FROM users WHERE oidc_subject = $1 AND disabled_at IS NULL`, p.Subject), &user)
	if err == nil {
		if p.SyncRole && user.Role != p.Role {
			err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `UPDATE users SET role = $2, updated_at = now() WHERE id = $1`, user.ID, p.Role); err != nil {
					return err
				}
				return Audit(ctx, tx, user.TenantID, user.ID, user.Username, "user.update", user.Username, client.IP, map[string]any{"role": p.Role, "source": p.Source})
			})
			if err != nil {
				return User{}, err
			}
			user.Role = p.Role
		}
		return user, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return User{}, fmt.Errorf("find account: %w", err)
	}
	// A linked but disabled account must stay out, rather than be recreated.
	var disabled bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE oidc_subject = $1)`, p.Subject).Scan(&disabled); err != nil {
		return User{}, err
	}
	if disabled {
		return User{}, ErrInvalidCredentials
	}
	chosen := strings.TrimSpace(p.Username)
	if chosen == "" {
		chosen = p.Email
	}
	raw := strings.TrimSpace(chosen)
	chosen = safeName.ReplaceAllString(NormalizeUsername(raw), "")
	// A name that changed on the way, by losing characters or by case or Unicode folding (BOB, or a
	// Kelvin sign for k), may be someone else's name, so it never links to an existing account, only
	// creates a new one. Linking needs the provider's name to be exactly the stored one.
	lossy := chosen != raw
	if chosen == "" || len(chosen) > maxUsernameLen {
		return User{}, errors.New("the identity provider gave no usable username")
	}
	hash, err := unusableHash()
	if err != nil {
		return User{}, err
	}
	var tenantID string
	if err := s.pool.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = $1 AND suspended_at IS NULL`, p.Tenant).Scan(&tenantID); err != nil {
		return User{}, fmt.Errorf("find tenant %q: %w", p.Tenant, err)
	}
	err = db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var existing, existingTenant string
		var scimManaged, linked, off bool
		err := tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, scim_managed, oidc_subject IS NOT NULL, disabled_at IS NOT NULL FROM users WHERE username = $1`, chosen).
			Scan(&existing, &existingTenant, &scimManaged, &linked, &off)
		switch {
		case err == nil && (!scimManaged || linked || existingTenant != tenantID || lossy):
			return ErrSSOConflict
		case err == nil && off:
			return ErrInvalidCredentials
		case err == nil:
			if err := scanExternal(tx.QueryRow(ctx, `UPDATE users SET oidc_subject = $2, updated_at = now() WHERE id = $1 RETURNING `+externalColumns, existing, p.Subject), &user); err != nil {
				return err
			}
			return Audit(ctx, tx, tenantID, user.ID, user.Username, "user.link", user.Username, client.IP, map[string]any{"source": p.Source})
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		err = scanExternal(tx.QueryRow(ctx, `
			INSERT INTO users (tenant_id, username, display_name, password_hash, role, oidc_subject) VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING `+externalColumns, tenantID, chosen, truncate(p.Name, 128), hash, p.Role, p.Subject), &user)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrSSOConflict // the name is used in another tenant
		}
		if err != nil {
			return err
		}
		return Audit(ctx, tx, tenantID, user.ID, user.Username, "user.create", user.Username, client.IP, map[string]any{"role": user.Role, "source": p.Source})
	})
	if err != nil {
		return User{}, err
	}
	return user, nil
}
