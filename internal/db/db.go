// Package db owns the PostgreSQL connection pool, migrations and tenant scoping.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver for goose
	"github.com/pressly/goose/v3"

	"github.com/Pingomni/nocone/migrations"
)

// Connect opens a connection pool and checks that the server is reachable.
func Connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("reach database: %w", err)
	}
	return pool, nil
}

// Migrate applies all pending schema migrations.
func Migrate(ctx context.Context, url string) error {
	conn, err := sql.Open("pgx", url)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer conn.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, conn, migrations.FS)
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

type scopeKey struct{}

// WithDeviceScope limits every query made with this context to devices in these groups. Nil
// means no limit. It is applied in the database, so no query can forget it.
func WithDeviceScope(ctx context.Context, groups []string) context.Context {
	if groups == nil {
		return ctx
	}
	return context.WithValue(ctx, scopeKey{}, strings.Join(groups, ","))
}

// TenantActive is a SQL condition for background work and sign-in: it leaves out rows of suspended
// tenants. It needs a tenant_id column that isn't ambiguous in the query.
const TenantActive = `tenant_id NOT IN (SELECT id FROM tenants WHERE suspended_at IS NOT NULL)`

// InTenant runs fn in a transaction whose row-level security is scoped to one tenant.
// An empty tenantID means no tenant, which can read no tenant-owned rows.
func InTenant(ctx context.Context, pool *pgxpool.Pool, tenantID string, fn func(pgx.Tx) error) error {
	scope, _ := ctx.Value(scopeKey{}).(string)
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true), set_config('app.device_scope', $2, true)`, tenantID, scope); err != nil {
			return fmt.Errorf("scope tenant: %w", err)
		}
		return fn(tx)
	})
}

// AsSystem runs fn in a transaction that can see every tenant's rows. It is only for background
// work such as polling, never for handling a user's request.
func AsSystem(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.system', 'on', true)`); err != nil {
			return fmt.Errorf("enter system scope: %w", err)
		}
		return fn(tx)
	})
}
