// Package store holds the task log: one SQLite file shared by every replica of
// the worker on a named volume (SAD ADR-03, docs/design.md §5.4).
//
// Transactions are short and never span an LLM or HTTP call.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// Connection settings. busy_timeout makes a writer wait for another replica
// instead of failing; _txlock=immediate takes the write lock at BEGIN, so that
// a read-then-write transaction cannot deadlock.
const (
	dsnParams    = "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	maxOpenConns = 4
)

const schema = `
CREATE TABLE IF NOT EXISTS task_log (
	task_id         TEXT    NOT NULL,
	run             INTEGER NOT NULL,
	task_type       TEXT    NOT NULL,
	attempt         INTEGER NOT NULL,
	state           TEXT    NOT NULL,
	deliveries      INTEGER NOT NULL,
	retry_published INTEGER NOT NULL DEFAULT 0,
	result          BLOB,
	updated_at      INTEGER NOT NULL,
	PRIMARY KEY (task_id, run)
);
CREATE INDEX IF NOT EXISTS task_log_updated_at ON task_log (updated_at);
`

// TaskLog is the SQLite task log. It is safe for concurrent use, also from
// several processes sharing the file.
type TaskLog struct {
	db  *sql.DB
	now func() time.Time
}

// Option configures a TaskLog.
type Option func(*TaskLog)

// WithClock replaces time.Now (tests).
func WithClock(now func() time.Time) Option { return func(l *TaskLog) { l.now = now } }

// Open opens (and creates if needed) the task log at path.
func Open(ctx context.Context, path string, opts ...Option) (*TaskLog, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("task log path %q must be a plain file path", path)
	}
	db, err := sql.Open("sqlite", "file:"+path+dsnParams)
	if err != nil {
		return nil, fmt.Errorf("open task log: %w", err)
	}
	db.SetMaxOpenConns(maxOpenConns)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create task log schema: %w", err)
	}
	l := &TaskLog{db: db, now: time.Now}
	for _, opt := range opts {
		opt(l)
	}
	return l, nil
}

// Close closes the database.
func (l *TaskLog) Close() error { return l.db.Close() }

// Ping checks that the task log is writable: it takes the write lock and
// releases it (readiness check).
func (l *TaskLog) Ping(ctx context.Context) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("task log not writable: %w", err)
	}
	return tx.Rollback()
}

// BeginDelivery records a delivery of the attempt described by e and returns
// the entry as it is after the delivery:
//
//   - first delivery of the run: a new IN_PROGRESS entry with one delivery;
//   - final entry: returned unchanged (the caller replays its result);
//   - newer attempt than the entry: the entry moves to it, IN_PROGRESS, one delivery;
//   - same attempt: one more delivery, state unchanged;
//   - older attempt (a stale copy): returned unchanged, with a higher Attempt
//     than e; the caller drops the delivery.
func (l *TaskLog) BeginDelivery(ctx context.Context, e domain.Envelope) (domain.LogEntry, error) {
	var entry domain.LogEntry
	err := l.inTx(ctx, func(tx *sql.Tx) error {
		cur, found, err := get(ctx, tx, e.TaskID, e.Run)
		if err != nil {
			return err
		}
		now := l.now()
		switch {
		case !found:
			entry = domain.LogEntry{
				TaskID: e.TaskID, Run: e.Run, TaskType: e.TaskType, Attempt: e.Attempt,
				State: domain.StateInProgress, Deliveries: 1, UpdatedAt: now,
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO task_log
				(task_id, run, task_type, attempt, state, deliveries, retry_published, result, updated_at)
				VALUES (?, ?, ?, ?, ?, 1, 0, NULL, ?)`,
				e.TaskID, e.Run, string(e.TaskType), e.Attempt, string(domain.StateInProgress), now.UnixMilli())
			return err
		case cur.State.Final() || e.Attempt < cur.Attempt:
			entry = cur
			return nil
		case e.Attempt > cur.Attempt:
			entry = cur
			entry.Attempt, entry.State, entry.Deliveries, entry.RetryPublished, entry.UpdatedAt =
				e.Attempt, domain.StateInProgress, 1, false, now
		default:
			entry = cur
			entry.Deliveries++
			entry.UpdatedAt = now
		}
		_, err = tx.ExecContext(ctx, `UPDATE task_log
			SET attempt = ?, state = ?, deliveries = ?, retry_published = ?, updated_at = ?
			WHERE task_id = ? AND run = ?`,
			entry.Attempt, string(entry.State), entry.Deliveries, entry.RetryPublished, now.UnixMilli(),
			e.TaskID, e.Run)
		return err
	})
	if err != nil {
		return domain.LogEntry{}, fmt.Errorf("begin delivery: %w", err)
	}
	return entry, nil
}

// Get returns the entry of a run.
func (l *TaskLog) Get(ctx context.Context, taskID string, run int) (domain.LogEntry, bool, error) {
	return get(ctx, l.db, taskID, run)
}

// RecordFinal stores the final outcome of an attempt and its result message.
// It fails with domain.ErrLogConflict if the run already has a final outcome
// or moved to another attempt.
func (l *TaskLog) RecordFinal(ctx context.Context, taskID string, run, attempt int, state domain.TaskState, result []byte) error {
	if !state.Final() {
		return fmt.Errorf("record final: %s is not a final state", state)
	}
	if len(result) == 0 {
		return errors.New("record final: empty result")
	}
	return l.update(ctx, "record final", `UPDATE task_log SET state = ?, result = ?, updated_at = ?
		WHERE task_id = ? AND run = ? AND attempt = ? AND state IN (?, ?)`,
		string(state), result, l.now().UnixMilli(), taskID, run, attempt,
		string(domain.StateInProgress), string(domain.StateRetryScheduled))
}

// RecordRetryScheduled records that the attempt failed and must be retried.
// It fails with domain.ErrLogConflict if the run is final or moved to another attempt.
func (l *TaskLog) RecordRetryScheduled(ctx context.Context, taskID string, run, attempt int) error {
	return l.update(ctx, "record retry", `UPDATE task_log SET state = ?, updated_at = ?
		WHERE task_id = ? AND run = ? AND attempt = ? AND state IN (?, ?)`,
		string(domain.StateRetryScheduled), l.now().UnixMilli(), taskID, run, attempt,
		string(domain.StateInProgress), string(domain.StateRetryScheduled))
}

// RecordDeferral records that the current delivery of the attempt ended with
// a deferral (D12: breaker open, a copy with the same attempt was confirmed):
// it no longer counts as a delivery without an outcome, so deferred copies
// never bring the attempt closer to the poison limit. It fails with
// domain.ErrLogConflict if the run has an outcome or moved to another attempt.
func (l *TaskLog) RecordDeferral(ctx context.Context, taskID string, run, attempt int) error {
	return l.update(ctx, "record deferral", `UPDATE task_log SET deliveries = deliveries - 1, updated_at = ?
		WHERE task_id = ? AND run = ? AND attempt = ? AND state = ? AND deliveries > 0`,
		l.now().UnixMilli(), taskID, run, attempt, string(domain.StateInProgress))
}

// MarkRetryPublished records that the retry copy of the attempt was confirmed.
func (l *TaskLog) MarkRetryPublished(ctx context.Context, taskID string, run, attempt int) error {
	return l.update(ctx, "mark retry published", `UPDATE task_log SET retry_published = 1, updated_at = ?
		WHERE task_id = ? AND run = ? AND attempt = ? AND state = ?`,
		l.now().UnixMilli(), taskID, run, attempt, string(domain.StateRetryScheduled))
}

// Prune deletes the entries not updated since before (BR8 retention). It
// returns the number of deleted entries.
func (l *TaskLog) Prune(ctx context.Context, before time.Time) (int64, error) {
	res, err := l.db.ExecContext(ctx, `DELETE FROM task_log WHERE updated_at < ?`, before.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("prune task log: %w", err)
	}
	return res.RowsAffected()
}

// RunPruner prunes the entries older than retention every interval, until ctx
// is done. Errors are logged; the next run tries again.
func (l *TaskLog) RunPruner(ctx context.Context, interval, retention time.Duration, logger *slog.Logger) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		n, err := l.Prune(ctx, l.now().Add(-retention))
		switch {
		case err != nil && ctx.Err() == nil:
			logger.Warn("task log prune failed", slog.String("error", err.Error()))
		case n > 0:
			logger.Info("task log pruned", slog.Int64("deleted", n))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (l *TaskLog) update(ctx context.Context, op, query string, args ...any) error {
	res, err := l.db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n == 0 {
		return fmt.Errorf("%s: %w", op, domain.ErrLogConflict)
	}
	return nil
}

func (l *TaskLog) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func get(ctx context.Context, q querier, taskID string, run int) (domain.LogEntry, bool, error) {
	var (
		e         domain.LogEntry
		taskType  string
		state     string
		updatedAt int64
	)
	err := q.QueryRowContext(ctx, `SELECT task_id, run, task_type, attempt, state, deliveries, retry_published, result, updated_at
		FROM task_log WHERE task_id = ? AND run = ?`, taskID, run).
		Scan(&e.TaskID, &e.Run, &taskType, &e.Attempt, &state, &e.Deliveries, &e.RetryPublished, &e.Result, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.LogEntry{}, false, nil
	}
	if err != nil {
		return domain.LogEntry{}, false, fmt.Errorf("read task log: %w", err)
	}
	e.TaskType, e.State, e.UpdatedAt = domain.TaskType(taskType), domain.TaskState(state), time.UnixMilli(updatedAt)
	return e, true, nil
}
