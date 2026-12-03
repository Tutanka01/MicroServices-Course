// Package janitor runs the background cleanup of the File Service (plan §5.4):
//
//  1. retention (BR8): briefs, assets and packages older than the retention
//     period are deleted; logos are kept until their company is closed;
//  2. abandoned uploads: PENDING rows older than the pending timeout belong to
//     an upload that crashed; they are deleted too, which frees their task key;
//  3. pending deletions: the objects of DELETING files are removed, then their
//     rows become DELETED tombstones. A failure leaves the row DELETING for the
//     next run.
//
// One janitor runs in each replica, without leader election (D15). This is
// safe because every step is a conditional update in the database: a row is
// handed to one janitor only, and purging the same file twice is harmless.
package janitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"runtime/debug"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
)

// Defaults of the optional settings.
const (
	// DefaultBatchSize is the number of rows handled by one statement: small,
	// so the write lock of the shared database is never held for long.
	DefaultBatchSize = 100
	// DefaultPurgeGrace leaves the files deleted a moment ago to the request
	// that is removing their objects right now (compensation).
	DefaultPurgeGrace = 30 * time.Second
)

const (
	// maxBatchesPerRun bounds one run. What is left is taken by the next run.
	maxBatchesPerRun = 20
	// maxConsecutivePurgeFailures stops the purge of a run when the object
	// storage looks down, instead of waiting for a timeout on every file.
	maxConsecutivePurgeFailures = 3
	// jitter spreads the runs of the replicas: ±10 % of the interval.
	jitter = 0.10
)

// Repository is the part of the metadata store the janitor uses (implemented
// by store.Store). These methods work across companies.
type Repository interface {
	MarkExpired(ctx context.Context, createdBefore, now time.Time, limit int) ([]domain.File, error)
	MarkAbandoned(ctx context.Context, createdBefore, now time.Time, limit int) ([]domain.File, error)
	ListDeleting(ctx context.Context, deletedBefore time.Time, limit int) ([]domain.File, error)
}

// Purger finishes the deletion of a DELETING file: object first, then the row
// (implemented by files.Service).
type Purger interface {
	Purge(ctx context.Context, f domain.File) error
}

// Report is the outcome of one run.
type Report struct {
	Expired     int // files past the retention period, now DELETING
	Abandoned   int // crashed uploads, now DELETING
	Purged      int // files whose object was removed, now DELETED
	PurgeFailed int // files left DELETING for the next run
	// Err is the first database error of the run, if any. The run stops the
	// phase that failed and goes on with the next one.
	Err error
}

// Options configures a Janitor.
type Options struct {
	Repository Repository
	Purger     Purger
	// Retention is the lifetime of briefs, assets and packages (FS_RETENTION).
	Retention time.Duration
	// PendingTimeout is the age after which an upload is abandoned (FS_PENDING_TIMEOUT).
	PendingTimeout time.Duration
	// Interval is the time between two runs (FS_JANITOR_INTERVAL).
	Interval time.Duration

	BatchSize  int           // optional, DefaultBatchSize
	PurgeGrace time.Duration // optional, DefaultPurgeGrace; negative means none
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Logger receives one summary line per run; nil means slog.Default().
	Logger *slog.Logger
	// OnRun, if set, is called after each run (metrics).
	OnRun func(Report)
}

// Janitor is the background cleaner. Use Run for the periodic loop, or
// RunOnce to do one pass (tests, tools).
type Janitor struct {
	opts Options
}

// New returns a Janitor, or an error when a required option is missing.
func New(opts Options) (*Janitor, error) {
	switch {
	case opts.Repository == nil:
		return nil, errors.New("janitor: a repository is required")
	case opts.Purger == nil:
		return nil, errors.New("janitor: a purger is required")
	case opts.Retention <= 0 || opts.PendingTimeout <= 0 || opts.Interval <= 0:
		return nil, errors.New("janitor: retention, pending timeout and interval must be positive")
	case opts.BatchSize < 0:
		return nil, errors.New("janitor: the batch size must be positive")
	}
	if opts.BatchSize == 0 {
		opts.BatchSize = DefaultBatchSize
	}
	if opts.PurgeGrace == 0 {
		opts.PurgeGrace = DefaultPurgeGrace
	}
	if opts.PurgeGrace < 0 {
		opts.PurgeGrace = 0
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Janitor{opts: opts}, nil
}

// Run runs the janitor until ctx is cancelled: a first pass after a tenth of
// the interval (so a service that restarts often still cleans up), then one
// pass per interval, ±10 %. It returns when ctx is done; a pass in progress is
// interrupted and resumed by the next start.
func (j *Janitor) Run(ctx context.Context) {
	delay := withJitter(j.opts.Interval / 10)
	for {
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		j.runSafely(ctx)
		delay = withJitter(j.opts.Interval)
	}
}

// runSafely does one pass and survives a panic: the janitor must not take the
// service down, nor stop for good.
func (j *Janitor) runSafely(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			j.opts.Logger.ErrorContext(ctx, "janitor panic recovered",
				slog.String("panic", fmt.Sprint(v)), slog.String("stack", string(debug.Stack())))
		}
	}()
	j.RunOnce(ctx)
}

// RunOnce does one pass of the three phases and returns what it did. It also
// logs one summary line and calls OnRun.
func (j *Janitor) RunOnce(ctx context.Context) Report {
	start := time.Now()
	now := j.opts.Now()
	var r Report
	keep := func(phase string, err error) {
		if err != nil && r.Err == nil {
			r.Err = fmt.Errorf("%s: %w", phase, err)
		}
	}
	p := &purger{janitor: j, report: &r}

	// 1 and 2: mark, then purge at once what this run has just marked. Nobody
	// else is working on those files.
	expired, err := j.mark(func(limit int) ([]domain.File, error) {
		return j.opts.Repository.MarkExpired(ctx, now.Add(-j.opts.Retention), now, limit)
	})
	keep("retention", err)
	r.Expired = len(expired)
	p.purge(ctx, expired)

	abandoned, err := j.mark(func(limit int) ([]domain.File, error) {
		return j.opts.Repository.MarkAbandoned(ctx, now.Add(-j.opts.PendingTimeout), now, limit)
	})
	keep("abandoned uploads", err)
	r.Abandoned = len(abandoned)
	p.purge(ctx, abandoned)

	// 3: what earlier runs or requests left DELETING. The most recent ones are
	// skipped: the request that deleted them may still be removing them.
	keep("pending deletions", j.purgePending(ctx, p, now.Add(-j.opts.PurgeGrace)))

	j.report(ctx, r, time.Since(start))
	return r
}

// mark repeats a batch statement until it returns less than a full batch, and
// returns every file marked.
func (j *Janitor) mark(batch func(limit int) ([]domain.File, error)) ([]domain.File, error) {
	var marked []domain.File
	for range maxBatchesPerRun {
		files, err := batch(j.opts.BatchSize)
		marked = append(marked, files...)
		if err != nil {
			return marked, err
		}
		if len(files) < j.opts.BatchSize {
			break
		}
	}
	return marked, nil
}

// purgePending purges the DELETING files marked before deletedBefore, oldest
// first, batch after batch.
func (j *Janitor) purgePending(ctx context.Context, p *purger, deletedBefore time.Time) error {
	for range maxBatchesPerRun {
		files, err := j.opts.Repository.ListDeleting(ctx, deletedBefore, j.opts.BatchSize)
		if err != nil {
			return err
		}
		failedBefore := p.report.PurgeFailed
		p.purge(ctx, files)
		// A file that failed is still DELETING and would be listed again: stop
		// rather than try it twice in the same run.
		if len(files) < j.opts.BatchSize || p.report.PurgeFailed > failedBefore || p.stopped {
			break
		}
	}
	return nil
}

// purger purges files for one run and counts the outcome in its report. After
// a few failures in a row it considers the object storage down and stops for
// the rest of the run: the files stay DELETING for the next one.
type purger struct {
	janitor     *Janitor
	report      *Report
	consecutive int
	stopped     bool
}

func (p *purger) purge(ctx context.Context, files []domain.File) {
	for _, f := range files {
		if p.stopped || ctx.Err() != nil { // storage down, or shutting down
			return
		}
		if err := p.janitor.opts.Purger.Purge(ctx, f); err != nil {
			p.report.PurgeFailed++
			p.consecutive++
			p.janitor.opts.Logger.WarnContext(ctx, "janitor cannot purge a file, it stays DELETING",
				slog.String(logging.KeyCompanyID, f.CompanyID), slog.String(logging.KeyFileID, f.ID), logging.Err(err))
			if p.consecutive >= maxConsecutivePurgeFailures {
				p.stopped = true
			}
			continue
		}
		p.consecutive = 0
		p.report.Purged++
	}
}

func (j *Janitor) report(ctx context.Context, r Report, took time.Duration) {
	level := slog.LevelInfo
	attrs := []slog.Attr{
		logging.Event("janitor_run"),
		slog.Int("expired", r.Expired), slog.Int("abandoned", r.Abandoned),
		slog.Int("purged", r.Purged), slog.Int("purgeFailed", r.PurgeFailed),
		slog.Int64(logging.KeyDurationMs, took.Milliseconds()),
	}
	if r.Err != nil && ctx.Err() == nil {
		level = slog.LevelError
		attrs = append(attrs, logging.Err(r.Err))
	} else if r.PurgeFailed > 0 {
		level = slog.LevelWarn
	}
	j.opts.Logger.LogAttrs(ctx, level, "janitor run", attrs...)
	if j.opts.OnRun != nil {
		j.opts.OnRun(r)
	}
}

// withJitter returns d changed by up to ±10 %.
func withJitter(d time.Duration) time.Duration {
	spread := (rand.Float64()*2 - 1) * jitter //nolint:gosec // scheduling jitter, not a secret
	return d + time.Duration(float64(d)*spread)
}
