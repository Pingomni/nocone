package db_test

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

func lockTestURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("NOCONE_TEST_DATABASE_URL")
	if url == "" {
		t.Fatal("NOCONE_TEST_DATABASE_URL is not set; run `make dev-up` and `source .dev/env`")
	}
	return url
}

// More lock holders than pooled connections, each needing a pooled connection while it holds its
// lock. With locks held on pooled connections this hung forever, which stopped all polling in
// production on 2026-11-06.
func TestWithLockDoesNotStarveThePool(t *testing.T) {
	url := lockTestURL(t) + "&pool_max_conns=2"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	const holders = 6
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, holders)
	for i := range holders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.WithLock(ctx, pool, 7249000+int64(i), func() error {
				<-start // every holder has its lock before any asks the pool
				return db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, `SELECT pg_sleep(0.05)`)
					return err
				})
			})
			errs <- err
		}()
	}
	time.Sleep(500 * time.Millisecond)
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("lock holder failed (a timeout here means the pool deadlocked): %v", err)
		}
	}
}

func TestWithLockIsExclusiveAndReleased(t *testing.T) {
	ctx := context.Background()
	pool, err := db.Connect(ctx, lockTestURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const key = 7249100

	var inner bool
	held, err := db.WithLock(ctx, pool, key, func() error {
		var err error
		inner, err = db.WithLock(ctx, pool, key, func() error {
			t.Error("a second holder ran while the lock was held")
			return nil
		})
		return err
	})
	if err != nil || !held {
		t.Fatalf("first holder: held=%v err=%v", held, err)
	}
	if inner {
		t.Fatal("second holder reported it took a held lock")
	}

	ran := false
	held, err = db.WithLock(ctx, pool, key, func() error { ran = true; return nil })
	if err != nil || !held || !ran {
		t.Fatalf("lock wasn't released: held=%v ran=%v err=%v", held, ran, err)
	}
}

func TestConnectRaisesTheDefaultPoolSize(t *testing.T) {
	ctx := context.Background()
	pool, err := db.Connect(ctx, lockTestURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if got := pool.Config().MaxConns; got < 16 {
		t.Fatalf("MaxConns = %d, want at least 16", got)
	}
	small, err := db.Connect(ctx, lockTestURL(t)+"&pool_max_conns=3")
	if err != nil {
		t.Fatal(err)
	}
	defer small.Close()
	if got := small.Config().MaxConns; got != 3 {
		t.Fatalf("pool_max_conns=3 gave MaxConns = %d", got)
	}
}
