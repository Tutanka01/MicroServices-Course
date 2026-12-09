package files

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
)

// Content is an open file: its metadata and a reader on its bytes.
type Content struct {
	File domain.File
	// Body fetches the bytes on demand and supports Seek, so it can be given to
	// http.ServeContent (Range, HEAD). It is bound to the context given to
	// Open and must be closed.
	Body io.ReadSeekCloser
}

// Describe returns the metadata of the AVAILABLE file fileID of companyID
// (getFileReference, SAD Table 9).
//
// An unknown file, a file of another company and a file that is not AVAILABLE
// (upload in progress, deleted) all give domain.ErrNotFound: the caller cannot
// tell them apart (D9).
func (s *Service) Describe(ctx context.Context, companyID, fileID string) (domain.File, error) {
	if err := checkFileRef(companyID, fileID); err != nil {
		return domain.File{}, err
	}
	f, err := s.repo.Get(ctx, companyID, fileID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.File{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.File{}, unavailable("get file", err)
	}
	return f, nil
}

// Open returns the AVAILABLE file fileID of companyID with a reader on its
// bytes. Errors are those of Describe, plus SERVICE_UNAVAILABLE when the
// object storage cannot be used.
func (s *Service) Open(ctx context.Context, companyID, fileID string) (Content, error) {
	f, err := s.Describe(ctx, companyID, fileID)
	if err != nil {
		return Content{}, err
	}
	body, _, err := s.objects.Open(ctx, f.ObjectKey)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		// The row says AVAILABLE but the bytes are gone: only a deletion racing
		// with this read, or a damaged bucket, can cause it. For the caller the
		// file does not exist; for us it is worth an error line.
		logging.FromContext(ctx).ErrorContext(ctx, "available file has no object",
			logging.Event("missing_object"),
			slog.String(logging.KeyCompanyID, companyID), slog.String(logging.KeyFileID, fileID))
		return Content{}, domain.ErrNotFound
	case err != nil:
		return Content{}, unavailable("open object", err)
	}
	return Content{File: f, Body: body}, nil
}

// checkFileRef validates the two identifiers every read needs.
func checkFileRef(companyID, fileID string) error {
	switch {
	case companyID == "":
		return domain.Invalid("companyId is required.")
	case !domain.ValidID(companyID):
		return domain.Invalid("companyId is malformed.")
	case !domain.ValidFileID(fileID):
		return domain.Invalid("fileId is malformed.")
	}
	return nil
}
