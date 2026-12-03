// Package files holds the use cases of the File Service (IFiles, SAD Table 9):
// store a file, describe it, read it, link to it, delete it.
//
// It sits between the HTTP layer and the two stores (plan §8):
//
//	httpapi -> files -> (store, storage) -> domain
//
// The metadata lives in SQLite (Repository), the bytes in the object storage
// (storage.ObjectStore). Both are interfaces, so the use cases are tested with
// a temporary database and the in-memory object store, without Docker.
//
// Rules shared by every use case:
//
//   - The caller gives the companyID (from the user JWT on public routes, from
//     the trusted caller on internal ones, D12). It is passed to every
//     repository call: there is no access to a file without its company (D9).
//   - Errors returned to the caller are *domain.Error values (possibly wrapping
//     a cause for the logs), except a cancelled context, which is returned as
//     is: the client went away and nobody reads the answer.
//   - Nothing here logs a file name given by a client or file content:
//     identifiers only. (The text of a storage error names the object key,
//     which is made of the company, the kind and the file identifier.)
package files

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
)

// CleanupTimeout bounds the work done after a request has failed or after its
// client went away (remove an object, release a row). It runs on a context
// detached from the request, so it is not cut short by the cancellation.
const CleanupTimeout = 5 * time.Second

// Repository is the metadata store used by the use cases (implemented by
// store.Store). See that package for the exact contract of each method.
type Repository interface {
	InsertPending(ctx context.Context, f domain.File) (domain.File, error)
	FindLiveByTaskKey(ctx context.Context, companyID, taskID string, run int, kind domain.Kind) (domain.File, bool, error)
	TakeOverPending(ctx context.Context, f domain.File, staleBefore, now time.Time) (domain.File, bool, error)
	MarkAvailable(ctx context.Context, f domain.File, now time.Time) (bool, error)
	DeletePending(ctx context.Context, f domain.File) (bool, error)
	AbandonPending(ctx context.Context, f domain.File, now time.Time) (bool, error)
	Get(ctx context.Context, companyID, fileID string) (domain.File, error)
	MarkDeletingByTask(ctx context.Context, companyID, taskID string, run int, now time.Time) ([]domain.File, error)
	MarkDeletingByCampaign(ctx context.Context, companyID, campaignID string, now time.Time) ([]domain.File, error)
	MarkDeletingByCompany(ctx context.Context, companyID string, now time.Time) ([]domain.File, error)
	MarkDeleted(ctx context.Context, companyID, fileID string) (bool, error)
	ReopenDeletion(ctx context.Context, companyID, fileID string, now time.Time) (bool, error)
}

// Options configures a Service.
type Options struct {
	Repository Repository
	Objects    storage.ObjectStore
	// Limits is the maximum size of each kind (§3.2).
	Limits domain.Limits
	// PendingTimeout is the age after which a PENDING upload is considered
	// crashed and may be taken over (FS_PENDING_TIMEOUT, §5.1).
	PendingTimeout time.Duration
	// Now returns the current time; nil means time.Now. Tests use a fake clock.
	Now func() time.Time
}

// Service implements the use cases. It is safe for concurrent use.
type Service struct {
	repo           Repository
	objects        storage.ObjectStore
	limits         domain.Limits
	pendingTimeout time.Duration
	now            func() time.Time
}

// New returns a Service, or an error when an option is missing.
func New(opts Options) (*Service, error) {
	switch {
	case opts.Repository == nil:
		return nil, errors.New("files: a repository is required")
	case opts.Objects == nil:
		return nil, errors.New("files: an object store is required")
	case opts.PendingTimeout <= 0:
		return nil, errors.New("files: the pending timeout must be positive")
	}
	for _, k := range domain.Kinds {
		if opts.Limits.For(k) <= 0 {
			return nil, fmt.Errorf("files: the size limit of kind %s must be positive", k)
		}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Service{
		repo:           opts.Repository,
		objects:        opts.Objects,
		limits:         opts.Limits,
		pendingTimeout: opts.PendingTimeout,
		now:            opts.Now,
	}, nil
}

// cleanupContext returns a context for the work that must still be done when
// the request context is cancelled, bounded by CleanupTimeout. It keeps the
// values of ctx (logger, correlation ID).
func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), CleanupTimeout)
}

// unavailable reports that the database or the object storage cannot be used:
// the caller answers 503 and may retry. The cause only goes to the logs. A
// cancelled request is returned as is (see the package comment).
func unavailable(op string, err error) error {
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: %w", op, err)
	}
	return fmt.Errorf("%w: %s: %w", domain.ErrServiceUnavailable, op, err)
}
