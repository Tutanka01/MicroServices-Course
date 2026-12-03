package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/store"
)

// t0 is the fake "now" of the tests.
var t0 = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

func dbPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "file.db")
}

func openStore(t *testing.T, path string) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	return openStore(t, dbPath(t))
}

// rawDB opens the file without the store, to inspect it as an operator would.
func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func pragma(t *testing.T, db *sql.DB, name string) string {
	t.Helper()
	var v string
	if err := db.QueryRowContext(context.Background(), "PRAGMA "+name).Scan(&v); err != nil {
		t.Fatalf("PRAGMA %s: %v", name, err)
	}
	return v
}

func TestOpenRejectsURIPaths(t *testing.T) {
	for _, p := range []string{"", "/data/x.db?mode=ro", "/data/x#y", "/data/x%20.db"} {
		if s, err := store.Open(context.Background(), p); err == nil {
			_ = s.Close()
			t.Errorf("Open(%q) succeeded, want an error", p)
		}
	}
}

func TestMigrationsAppliedOnce(t *testing.T) {
	ctx := context.Background()
	path := dbPath(t)

	s, err := store.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	f := insert(t, s, newAsset("cmp_a", "task_1", 1, t0))
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// A second open finds user_version = 1 and must not run 001 again
	// (CREATE TABLE would fail), and the data is still there.
	s = openStore(t, path)
	if _, found, err := s.GetAny(ctx, f.CompanyID, f.ID); err != nil || !found {
		t.Fatalf("file lost after reopen: found=%v err=%v", found, err)
	}
	db := rawDB(t, path)
	if v := pragma(t, db, "user_version"); v != "1" {
		t.Errorf("user_version = %s, want 1", v)
	}
	var indexes int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master
		WHERE type = 'index' AND name IN ('ux_files_task_run_kind', 'ix_files_company_campaign', 'ix_files_status_created')`).
		Scan(&indexes); err != nil {
		t.Fatal(err)
	}
	if indexes != 3 {
		t.Errorf("found %d of the 3 indexes", indexes)
	}
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	path := dbPath(t)
	openStore(t, path)
	if _, err := rawDB(t, path).ExecContext(context.Background(), "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	if s, err := store.Open(context.Background(), path); err == nil {
		_ = s.Close()
		t.Fatal("Open succeeded on a schema newer than the binary")
	}
}

// Two replicas starting together on a new volume: both opens succeed and the
// schema is created once.
func TestConcurrentOpenOfNewFile(t *testing.T) {
	for range 5 {
		path := dbPath(t)
		const replicas = 4
		var wg sync.WaitGroup
		errs := make([]error, replicas)
		for i := range replicas {
			wg.Go(func() {
				s, err := store.Open(context.Background(), path)
				if err == nil {
					t.Cleanup(func() { _ = s.Close() })
				}
				errs[i] = err
			})
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("replica %d: Open: %v", i, err)
			}
		}
		if v := pragma(t, rawDB(t, path), "user_version"); v != "1" {
			t.Fatalf("user_version = %s, want 1", v)
		}
	}
}

func TestWALMode(t *testing.T) {
	path := dbPath(t)
	s := openStore(t, path)
	insert(t, s, newAsset("cmp_a", "task_1", 1, t0))

	// journal_mode=WAL is persistent: a plain connection sees it too.
	if mode := pragma(t, rawDB(t, path), "journal_mode"); mode != "wal" {
		t.Errorf("journal_mode = %q, want wal", mode)
	}
}

func TestPing(t *testing.T) {
	path := dbPath(t)
	s := openStore(t, path)
	if err := s.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	// Another replica holds the write lock: Ping gives up at its deadline.
	tx, err := rawDB(t, path).BeginTx(context.Background(), nil) // BEGIN IMMEDIATE
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := s.Ping(ctx); err == nil {
		t.Error("Ping succeeded while another connection holds the write lock")
	}
	// The deadline of the context wins over the 5 s busy timeout of SQLite.
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Ping took %s, want it to stop at the 100 ms deadline", d)
	}

	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := s.Ping(context.Background()); err != nil {
		t.Errorf("Ping after the lock is released: %v", err)
	}
}

// The store must keep the retention rule of the domain: every kind is retained
// except logos (MarkExpired filters on kind <> 'logo').
func TestRetentionMatchesDomainRules(t *testing.T) {
	for _, k := range domain.Kinds {
		if got, want := domain.RuleOf(k).Retained, k != domain.KindLogo; got != want {
			t.Errorf("kind %s: Retained = %v, but MarkExpired assumes %v", k, got, want)
		}
	}
}
