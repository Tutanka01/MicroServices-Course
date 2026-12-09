// Package store keeps the file metadata in SQLite (file_db, SAD ADR-03, plan
// D4). The file is shared by every replica of the service on one volume, so
// every write is either a single statement or a short IMMEDIATE transaction,
// and no transaction ever spans a MinIO or HTTP call.
//
// Rules followed by every method:
//
//   - Tenant isolation (D9, §6.1): every method that reads or writes one file
//     takes the companyID and filters on it. A file of another company is "not
//     found". Only the janitor batch methods (MarkExpired, MarkAbandoned,
//     ListDeleting) work across companies, because the janitor does.
//   - Visibility (D5): Get only returns AVAILABLE files; PENDING, DELETING and
//     DELETED files are reported as domain.ErrNotFound, so a read route cannot
//     leak an incomplete or deleted file by mistake. The upload needs to see
//     PENDING rows: it uses FindLiveByTaskKey, which returns PENDING and
//     AVAILABLE rows. The deletion and janitor steps work with the files
//     returned by their own calls.
//   - Transitions (§4.2): each one is a single conditional UPDATE ... WHERE
//     status = ?. Methods report whether a row changed; false means another
//     request or replica already did it (or the file does not exist), which
//     is not an error.
//   - Time: the caller passes the current time, there is no time.Now here, so
//     tests and the janitor can use a fake clock. Times are stored as RFC 3339
//     UTC with a fixed millisecond precision (2026-12-02T10:15:00.000Z), so
//     that text order is time order.
//
// Each upload attempt has its own row, ID and object key. MarkAvailable and
// DeletePending only touch the PENDING row of the caller's attempt (same ID
// and CreatedAt). When a stale PENDING file is taken over (TakeOverPending),
// its row moves to DELETING and the new attempt gets a new row: the old
// attempt, if it ever wakes up, can neither complete its row nor touch the
// row or the object of the new one.
//
// The janitor does not delete abandoned PENDING rows directly: MarkAbandoned
// moves them to DELETING (reason ABANDONED) and they follow the normal
// DELETING -> DELETED path, which removes the object first. This frees the
// task key at once and leaves no orphan object if the removal fails.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"modernc.org/sqlite" // also registers the "sqlite" driver
	sqlite3 "modernc.org/sqlite/lib"
)

// Connection settings (§4.1). busy_timeout makes a writer wait for the other
// replica instead of failing; _txlock=immediate takes the write lock at BEGIN,
// so a read-then-write transaction cannot fail half-way on a lock upgrade.
const (
	dsnParams    = "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate"
	maxOpenConns = 4
)

// timeLayout is RFC 3339 in UTC with a fixed width, so stored times sort as text.
const timeLayout = "2006-01-02T15:04:05.000Z"

// ErrDuplicateTaskKey is returned by InsertPending when a PENDING or AVAILABLE
// file already has the same (companyId, taskId, run, kind) (D6). The caller
// reads it with FindLiveByTaskKey and answers as for an idempotent replay.
var ErrDuplicateTaskKey = errors.New("store: a live file already has this task key")

// Store is the file metadata repository. It is safe for concurrent use, also
// by several processes sharing the database file.
type Store struct {
	db *sql.DB
}

// Open opens (and creates if needed) the database at path and applies the
// pending migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" || strings.ContainsAny(path, "?#%") {
		return nil, fmt.Errorf("database path %q must be a plain file path", path)
	}
	db, err := sql.Open("sqlite", "file:"+path+dsnParams)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(maxOpenConns)
	db.SetMaxIdleConns(maxOpenConns) // keep connections: the DSN pragmas run once per connection
	if err := connect(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// connect opens the first connection, whose journal_mode(WAL) pragma converts
// a new file to WAL. When two replicas create the file at the same moment,
// both try the conversion and the loser gets SQLITE_BUSY at once: SQLite does
// not call the busy handler there. So it retries for about the busy timeout.
// Once the file is in WAL mode, the pragma is a no-op and cannot be busy.
func connect(ctx context.Context, db *sql.DB) error {
	const attempts = 60 // ~5 s with the delays below
	delay := 5 * time.Millisecond
	for i := 1; ; i++ {
		err := db.PingContext(ctx)
		if err == nil || !isBusy(err) || i == attempts {
			return err
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
		delay = min(2*delay, 100*time.Millisecond)
	}
}

func isBusy(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_BUSY
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Ping checks that the database file is writable (readiness, §7): it takes the
// write lock with BEGIN IMMEDIATE and releases it with ROLLBACK. Give it a
// context with a deadline: while another replica writes, it waits for the lock.
func (s *Store) Ping(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("database not writable: %w", err)
	}
	return tx.Rollback()
}

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

// normalize returns t as it is stored: UTC, millisecond precision.
func normalize(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("stored time %q: %w", s, err)
	}
	return t.UTC(), nil
}

func parseOptionalTime(s sql.NullString) (*time.Time, error) {
	if !s.Valid {
		return nil, nil
	}
	t, err := parseTime(s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
