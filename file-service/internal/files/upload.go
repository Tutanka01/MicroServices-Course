package files

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/store"
)

// maxReserveRounds bounds how many times an upload re-reads its task key when
// other uploads of the same key keep changing it under it. Each round only
// repeats after losing a race, so three rounds are plenty; after that the
// caller gets a retryable 409.
const maxReserveRounds = 3

// Messages of the upload validation errors (user-safe, plan §3.1).
const (
	msgEmptyFile = "The file is empty."
	msgShortBody = "The request body is shorter than Content-Length."
)

var sha256Hex = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// UploadInput is one file to store.
type UploadInput struct {
	CompanyID string
	Kind      domain.Kind
	// Labels must follow the rule of the kind (domain.Labels.Validate). For a
	// kind with a task, (CompanyID, TaskID, Run, Kind) is the idempotency key (D6).
	Labels domain.Labels
	// Filename is the name sent by the client, if any. It is sanitised here
	// and only used for display (Content-Disposition).
	Filename string
	// ContentType is the Content-Type header of the request, as received.
	ContentType string
	// Size is the Content-Length of the request, or -1 when there is none.
	Size int64
	// SHA256 is the optional X-Content-SHA256 header (hex).
	SHA256 string
	// UploadedBy is the userId of a public upload, empty for an internal one.
	UploadedBy string
	// Body is the raw file. Upload reads at most Size bytes from it, and
	// nothing when the answer is a replay or an early error.
	Body io.Reader
}

// Stored is the answer to an upload.
type Stored struct {
	File domain.File
	// Created is false for an idempotent replay: File is the one stored first
	// and the body sent this time was not read.
	Created bool
}

// Upload stores one file (plan §5.1). The checks run in the order of the
// contract: parameters and labels, content type of the kind, size, idempotency
// key, first bytes, then actual size and checksum. The file becomes AVAILABLE,
// and so visible, only once every byte is stored and checked (D5).
//
// Errors: VALIDATION_ERROR, UNSUPPORTED_FILE_TYPE, LENGTH_REQUIRED,
// FILE_TOO_LARGE, CHECKSUM_MISMATCH, CONFLICT (same key being uploaded
// elsewhere, retry later) and SERVICE_UNAVAILABLE. After any error nothing of
// this attempt stays visible, and the same key can be sent again.
func (s *Service) Upload(ctx context.Context, in UploadInput) (Stored, error) {
	attempt, wantSHA, err := s.newAttempt(in)
	if err != nil {
		return Stored{}, err
	}
	ctx, log := logging.With(ctx,
		slog.String(logging.KeyCompanyID, attempt.CompanyID),
		slog.String(logging.KeyKind, string(attempt.Kind)))
	if attempt.Labels.TaskID != "" {
		ctx, log = logging.With(ctx, slog.String(logging.KeyTaskID, attempt.Labels.TaskID))
	}

	reserved, existing, err := s.reserve(ctx, attempt)
	if err != nil {
		return Stored{}, err
	}
	if existing != nil {
		log.InfoContext(ctx, "upload replayed, first file kept",
			logging.Event("file_upload_replayed"), slog.String(logging.KeyFileID, existing.ID))
		return Stored{File: *existing}, nil
	}

	ctx, log = logging.With(ctx, slog.String(logging.KeyFileID, reserved.ID))
	file, err := s.receive(ctx, reserved, wantSHA, in.Body)
	if err != nil {
		return Stored{}, err
	}
	log.InfoContext(ctx, "file stored",
		logging.Event("file_stored"), slog.Int64(logging.KeySizeBytes, file.SizeBytes))
	return Stored{File: file, Created: true}, nil
}

// newAttempt validates the input and returns the PENDING file of a new upload
// attempt, with a new ID and object key, and the expected checksum in lower
// case ("" when the client sent none).
func (s *Service) newAttempt(in UploadInput) (domain.File, string, error) {
	switch {
	case in.CompanyID == "":
		return domain.File{}, "", domain.Invalid("companyId is required.")
	case !domain.ValidID(in.CompanyID):
		return domain.File{}, "", domain.Invalid("companyId is malformed.")
	case in.UploadedBy != "" && !domain.ValidID(in.UploadedBy):
		return domain.File{}, "", domain.Invalid("userId is malformed.")
	}
	kind, err := domain.ParseKind(string(in.Kind))
	if err != nil {
		return domain.File{}, "", err
	}
	if err := in.Labels.Validate(kind); err != nil {
		return domain.File{}, "", err
	}

	contentType, err := domain.NormalizeContentType(in.ContentType)
	if err != nil {
		return domain.File{}, "", err
	}
	if !domain.RuleOf(kind).Allows(contentType) {
		return domain.File{}, "", domain.ErrUnsupportedType
	}

	switch {
	case in.Size < 0:
		return domain.File{}, "", domain.ErrLengthRequired
	case in.Size == 0:
		return domain.File{}, "", domain.Invalid(msgEmptyFile)
	case in.Size > s.limits.For(kind):
		return domain.File{}, "", domain.ErrFileTooLarge
	}

	wantSHA := strings.ToLower(in.SHA256)
	if wantSHA != "" && !sha256Hex.MatchString(wantSHA) {
		return domain.File{}, "", domain.Invalid("X-Content-SHA256 must be 64 hexadecimal characters.")
	}

	id := domain.NewFileID()
	return domain.File{
		ID:          id,
		CompanyID:   in.CompanyID,
		Kind:        kind,
		Status:      domain.StatusPending,
		ObjectKey:   domain.ObjectKey(in.CompanyID, kind, id),
		ContentType: contentType,
		SizeBytes:   in.Size,
		Filename:    domain.SanitizeFilename(in.Filename),
		Labels:      in.Labels,
		UploadedBy:  in.UploadedBy,
		CreatedAt:   s.now(),
	}, wantSHA, nil
}

// reserve inserts the PENDING row of the attempt, or finds that the task key
// of the attempt is already taken (D6). It returns exactly one of:
//
//   - reserved: the row of this attempt, as stored. The caller now owns the
//     key and must either complete the upload or release the row;
//   - existing: the AVAILABLE file stored first for the same key (replay);
//   - an error: ErrUploadInProgress when another upload of the key is running.
//
// A PENDING row older than the pending timeout belongs to a crashed upload:
// it is taken over instead of answering 409 (§5.1).
func (s *Service) reserve(ctx context.Context, attempt domain.File) (reserved domain.File, existing *domain.File, err error) {
	if attempt.Labels.TaskID == "" {
		// Briefs and logos have no key: every upload is a new file.
		reserved, err = s.repo.InsertPending(ctx, attempt)
		if err != nil {
			return domain.File{}, nil, unavailable("insert pending file", err)
		}
		return reserved, nil, nil
	}

	staleBefore := attempt.CreatedAt.Add(-s.pendingTimeout)
	for range maxReserveRounds {
		live, found, err := s.repo.FindLiveByTaskKey(ctx,
			attempt.CompanyID, attempt.Labels.TaskID, attempt.Labels.Run, attempt.Kind)
		if err != nil {
			return domain.File{}, nil, unavailable("find file by task key", err)
		}

		switch {
		case !found:
			reserved, err = s.repo.InsertPending(ctx, attempt)
			if errors.Is(err, store.ErrDuplicateTaskKey) {
				continue // another upload of the key won the race: read it
			}
			if err != nil {
				return domain.File{}, nil, unavailable("insert pending file", err)
			}
			return reserved, nil, nil

		case live.Status == domain.StatusAvailable:
			return domain.File{}, &live, nil

		case !live.CreatedAt.Before(staleBefore):
			return domain.File{}, nil, domain.ErrUploadInProgress

		default: // stale PENDING row
			var ok bool
			reserved, ok, err = s.repo.TakeOverPending(ctx, attempt, staleBefore, attempt.CreatedAt)
			if err != nil {
				return domain.File{}, nil, unavailable("take over pending file", err)
			}
			if ok {
				logging.FromContext(ctx).WarnContext(ctx, "stale upload taken over",
					logging.Event("upload_taken_over"), slog.String("staleFileId", live.ID))
				return reserved, nil, nil
			}
			// It changed meanwhile (finished, abandoned or taken over): read it again.
		}
	}
	// The key keeps changing under us: let the caller retry.
	return domain.File{}, nil, domain.ErrUploadInProgress
}

// receive streams the body of the reserved attempt f into the object storage,
// checks it, and makes the file AVAILABLE. It never buffers the file (D2): the
// only bytes held are the sniffing prefix and the buffers of the transfer.
//
// On any failure it releases the attempt, so the key can be sent again.
func (s *Service) receive(ctx context.Context, f domain.File, wantSHA string, body io.Reader) (domain.File, error) {
	// Sniff the first bytes without consuming them.
	br := bufio.NewReaderSize(body, domain.SniffLen)
	prefix, err := br.Peek(domain.SniffLen)
	if err != nil && !errors.Is(err, io.EOF) { // EOF: the file is shorter than the prefix
		s.release(ctx, f, false)
		return domain.File{}, transferError(err)
	}
	if int64(len(prefix)) > f.SizeBytes {
		prefix = prefix[:f.SizeBytes]
	}
	if err := domain.CheckContent(f.ContentType, prefix); err != nil {
		s.release(ctx, f, false)
		return domain.File{}, err
	}

	// Put reads exactly f.SizeBytes bytes and stops reading the source before
	// it returns, so the hash is complete and stable afterwards.
	hash := sha256.New()
	if err := s.objects.Put(ctx, f.ObjectKey, io.TeeReader(br, hash), f.SizeBytes, f.ContentType); err != nil {
		s.release(ctx, f, true)
		return domain.File{}, transferError(err)
	}
	f.SHA256 = hex.EncodeToString(hash.Sum(nil))
	if wantSHA != "" && wantSHA != f.SHA256 {
		s.release(ctx, f, true)
		return domain.File{}, domain.ErrChecksumMismatch
	}

	// Every byte is stored: finish even if the client has just gone away, so
	// that its retry finds the file instead of uploading it again.
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	now := s.now()
	available, err := s.repo.MarkAvailable(cctx, f, now)
	if err != nil {
		// Unknown outcome: the row is PENDING or AVAILABLE. Keep the object in
		// both cases. If the row is still PENDING, the janitor or the next
		// upload of the key abandons it, and the object is removed with it.
		return domain.File{}, unavailable("mark file available", err)
	}
	if !available {
		// The row was abandoned, taken over or deleted while the bytes were
		// coming in: this attempt lost. Its object must not outlive it.
		if err := s.objects.Remove(cctx, f.ObjectKey); err != nil {
			s.leaveToJanitor(cctx, f, err)
		}
		return domain.File{}, domain.ErrUploadInProgress
	}
	f.Status = domain.StatusAvailable
	f.AvailableAt = &now
	return f, nil
}

// release gives up the PENDING attempt f after a failed upload: it removes the
// object the attempt may have written, then its row. It is best effort and
// never fails the request further: whatever is left is cleaned by the janitor.
//
// The order matters. The row is deleted only once the object is known to be
// gone; if the object cannot be removed, the row moves to DELETING instead,
// which frees the task key at once and leaves the removal to the janitor. A
// row is thus never dropped while its object may still exist.
func (s *Service) release(ctx context.Context, f domain.File, objectMayExist bool) {
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	log := logging.FromContext(ctx)

	if objectMayExist {
		if err := s.objects.Remove(cctx, f.ObjectKey); err != nil {
			log.WarnContext(ctx, "cannot remove the object of a failed upload, left to the janitor", logging.Err(err))
			abandoned, abandonErr := s.repo.AbandonPending(cctx, f, s.now())
			switch {
			case abandonErr != nil:
				log.WarnContext(ctx, "cannot abandon the row of a failed upload, left to the janitor", logging.Err(abandonErr))
			case !abandoned:
				// The row left PENDING meanwhile (deleted or abandoned by someone else).
				s.leaveToJanitor(cctx, f, err)
			}
			return
		}
	}
	if _, err := s.repo.DeletePending(cctx, f); err != nil {
		log.WarnContext(ctx, "cannot delete the row of a failed upload, left to the janitor", logging.Err(err))
	}
}

// leaveToJanitor handles the object of an attempt whose row is no longer
// PENDING and that could not be removed (cause). If the row is DELETING, the
// janitor will remove the object with it. If it is already DELETED, the
// janitor has finished with it before the object existed: the row is put back
// to DELETING, otherwise nothing would ever lead to these bytes.
func (s *Service) leaveToJanitor(ctx context.Context, f domain.File, cause error) {
	log := logging.FromContext(ctx)
	if _, err := s.repo.ReopenDeletion(ctx, f.CompanyID, f.ID, s.now()); err != nil {
		log.ErrorContext(ctx, "object of a deleted upload may be orphaned",
			logging.Event("orphan_object"), logging.Err(errors.Join(cause, err)))
		return
	}
	log.WarnContext(ctx, "cannot remove the object of a deleted upload, left to the janitor", logging.Err(cause))
}

// transferError maps a failure of the transfer (reading the request body or
// writing to the object storage) to the answer for the caller.
func transferError(err error) error {
	switch {
	case errors.Is(err, storage.ErrUnavailable):
		return unavailable("store object", err)
	case errors.Is(err, io.ErrUnexpectedEOF):
		// The body ended before Content-Length bytes: the client lied or left.
		return fmt.Errorf("%w: %w", domain.Invalid(msgShortBody), err)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		// The upload deadline passed (slow client or slow storage). There is no
		// 408 in the contract: 503 tells the caller to retry, which is right.
		return unavailable("upload deadline exceeded", err)
	default:
		// A cancelled request is returned as is; anything else is unexpected (500).
		return fmt.Errorf("store object: %w", err)
	}
}
