// Package db owns the PostgreSQL connection pool, migrations and tenant scoping.
package db

import (
	"errors"
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver for goose
	"github.com/pressly/goose/v3"

	"github.com/Pingomni/nocone/migrations"
)

// minPoolConns is the smallest pool Connect opens unless the URL sets pool_max_conns. pgx's own
// default is one per CPU, which a few background workers and the poller can use up between them.
const minPoolConns = 16

// Connect opens a connection pool and checks that the server is reachable.
func Connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if !strings.Contains(url, "pool_max_conns") {
		cfg.MaxConns = max(cfg.MaxConns, minPoolConns)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("reach database: %w", err)
	}
	// Tenants are kept apart by row-level security, which a superuser or a BYPASSRLS role skips
	// without a word. Refuse to start rather than show every tenant everything.
	var bypass bool
	if err := pool.QueryRow(ctx, `SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&bypass); err != nil {
		pool.Close()
		return nil, fmt.Errorf("check database role: %w", err)
	}
	if bypass {
		pool.Close()
		return nil, errors.New("the database user is a superuser or can bypass row-level security, which would let tenants see each other's data: connect as an ordinary role (NOSUPERUSER NOBYPASSRLS)")
	}
	return pool, nil
}

// WithLock runs fn only if this server takes the session advisory lock key, and reports whether
// it did. Background work uses it so that, with several servers, one does each job at a time.
//
// The lock is held on its own connection, opened outside the pool. Holding it on a pooled
// connection while fn waits for another one deadlocks once every pooled connection is a lock
// holder waiting for a second: on 2026-11-06 five workers did that to a five-connection pool and
// stopped all polling. Closing the connection releases the lock, so it also goes if the server dies.
func WithLock(ctx context.Context, pool *pgxpool.Pool, key int64, fn func() error) (held bool, err error) {
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		return false, fmt.Errorf("open lock connection: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&held); err != nil {
		return false, fmt.Errorf("take lock: %w", err)
	}
	if !held {
		return false, nil
	}
	return true, fn()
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

// Scoped reports whether this context is limited to some device groups. Anything that reads
// device data from outside the database has to apply the limit itself.
func Scoped(ctx context.Context) bool {
	_, ok := ctx.Value(scopeKey{}).(string)
	return ok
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

// InternalTargets returns a lookup of whether a tenant may reach this server's own addresses and,
// on a hosted server, the provider's network. The tenants table has no row security.
func InternalTargets(pool *pgxpool.Pool) func(ctx context.Context, tenantID string) (bool, error) {
	return func(ctx context.Context, tenantID string) (bool, error) {
		var allowed bool
		err := pool.QueryRow(ctx, `SELECT internal_targets FROM tenants WHERE id = $1`, tenantID).Scan(&allowed)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return allowed, err
	}
}
