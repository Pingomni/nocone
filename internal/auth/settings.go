package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// TenantSettings are what a tenant's administrators control. Nil means the installation's default.
type TenantSettings struct {
	Organization        string `json:"organization"`
	DefaultPollInterval int    `json:"default_poll_interval_s"`
	IdleMinutes         *int   `json:"idle_minutes"`
	RequireTwoFactor    bool   `json:"require_two_factor"`
	EventRetentionDays  *int   `json:"event_retention_days"`
	AlertRetentionDays  *int   `json:"alert_retention_days"`
	SyslogRetentionDays *int   `json:"syslog_retention_days"`
	// SyslogKeepSeverity keeps messages of this severity and worse, from 0 (emergency) to 7 (debug).
	SyslogKeepSeverity int `json:"syslog_keep_severity"`
}

// GetTenantSettings reads a tenant's settings.
func (s *Service) GetTenantSettings(ctx context.Context, tenantID string) (TenantSettings, error) {
	var out TenantSettings
	err := s.pool.QueryRow(ctx, `
		SELECT organization, default_poll_interval_s, idle_minutes, require_two_factor, event_retention_days, alert_retention_days, syslog_retention_days, syslog_keep_severity
		FROM tenants WHERE id = $1`, tenantID).
		Scan(&out.Organization, &out.DefaultPollInterval, &out.IdleMinutes, &out.RequireTwoFactor, &out.EventRetentionDays, &out.AlertRetentionDays, &out.SyslogRetentionDays, &out.SyslogKeepSeverity)
	return out, err
}

func checkDays(value *int, label string) error {
	if value != nil && (*value < 7 || *value > 3650) {
		return FormError(label + " must be between 7 and 3650 days.")
	}
	return nil
}

// SaveTenantSettings changes them. Turning on required two-factor is refused for an administrator
// who hasn't set it up, as it would stop them at their next request. The tenants table has no row
// security, so the update names the tenant itself.
func (s *Service) SaveTenantSettings(ctx context.Context, admin User, ip string, next TenantSettings) (TenantSettings, error) {
	next.Organization = strings.TrimSpace(next.Organization)
	if len(next.Organization) > 128 {
		return next, FormError("The organization name can be up to 128 characters.")
	}
	if next.DefaultPollInterval < 5 || next.DefaultPollInterval > 3600 {
		return next, FormError("The poll interval must be between 5 and 3600 seconds.")
	}
	if next.IdleMinutes != nil && (*next.IdleMinutes < 5 || *next.IdleMinutes > 10080) {
		return next, FormError("The idle timeout must be between 5 minutes and 7 days.")
	}
	if err := errors.Join(checkDays(next.EventRetentionDays, "Event history"), checkDays(next.AlertRetentionDays, "Alert history")); err != nil {
		var form FormError
		if errors.As(err, &form) {
			return next, form
		}
		return next, err
	}
	if next.SyslogRetentionDays != nil && (*next.SyslogRetentionDays < 1 || *next.SyslogRetentionDays > 365) {
		return next, FormError("Syslog can be kept for 1 to 365 days.")
	}
	if next.SyslogKeepSeverity < 0 || next.SyslogKeepSeverity > 7 {
		return next, FormError("Choose a syslog severity to keep.")
	}
	if next.RequireTwoFactor && !admin.TwoFactorEnabled {
		return next, FormError("Turn on two-factor sign-in for your own account first, under Your account.")
	}
	err := db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE tenants SET organization = $2, default_poll_interval_s = $3, idle_minutes = $4, require_two_factor = $5,
				event_retention_days = $6, alert_retention_days = $7, syslog_retention_days = $8, syslog_keep_severity = $9
			WHERE id = $1`, admin.TenantID, next.Organization, next.DefaultPollInterval, next.IdleMinutes, next.RequireTwoFactor, next.EventRetentionDays, next.AlertRetentionDays, next.SyslogRetentionDays, next.SyslogKeepSeverity); err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "settings.update", "tenant settings", ip, map[string]any{
			"organization": next.Organization, "default_poll_interval_s": next.DefaultPollInterval, "idle_minutes": next.IdleMinutes,
			"require_two_factor": next.RequireTwoFactor, "event_retention_days": next.EventRetentionDays, "alert_retention_days": next.AlertRetentionDays,
			"syslog_retention_days": next.SyslogRetentionDays, "syslog_keep_severity": next.SyslogKeepSeverity,
		})
	})
	return next, err
}
