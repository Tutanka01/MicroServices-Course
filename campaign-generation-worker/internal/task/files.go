package task

import (
	"context"
	"io"
)

// FileKind is the file category of file-service (not the asset kind).
type FileKind string

// File categories written by this worker.
const (
	FileKindAsset   FileKind = "asset"
	FileKindPackage FileKind = "package"
)

// Upload is one file to store in file-service
// (POST /internal/v1/files, raw body, file-service D3).
//
// (CompanyID, TaskID, Run, Kind) is the idempotency key (file-service D6): the
// same key again returns the file stored first, with the same fileId, and the
// body is ignored. A redelivered task therefore never creates a second file.
type Upload struct {
	CompanyID  string
	CampaignID string
	TaskID     string
	Run        int
	Kind       FileKind
	// Filename is kept by file-service for Content-Disposition only. It is
	// built from enums (channel, asset kind), never from message text.
	Filename    string
	ContentType string
	// Body holds exactly Size bytes (Content-Length).
	Body io.Reader
	Size int64
	// SHA256 is the hex SHA-256 of the body (X-Content-SHA256), checked by
	// file-service.
	SHA256 string
}

// StoredFile is file-service's answer to an upload. On an idempotent replay
// it describes the file stored first, which may differ from the body sent.
type StoredFile struct {
	FileID string
	// CompanyID is echoed by file-service; the caller checks it (tenant check).
	CompanyID   string
	ContentType string
	SizeBytes   int64
	SHA256      string
}

// Files stores files in file-service (implemented by the HTTP client).
//
// Errors are *domain.TaskError: DEPENDENCY_UNAVAILABLE (timeout, 5xx, 409
// upload in progress elsewhere), INPUT_TOO_LARGE (413). A cancelled ctx gives
// an error wrapping context.Canceled.
type Files interface {
	Upload(ctx context.Context, u Upload) (StoredFile, error)
}

// FileOwner is what a downloaded file must belong to: its company, and its
// campaign and task labels when they are set.
type FileOwner struct {
	CompanyID  string
	CampaignID string
	TaskID     string
}

// FileContent is a file being downloaded.
type FileContent struct {
	// Body streams the file; Close must be called.
	Body        io.ReadCloser
	ContentType string
	// Size is the Content-Length, -1 when unknown.
	Size int64
	// SHA256 is the hex SHA-256 computed by file-service at upload, "" when absent.
	SHA256 string
}

// FileSource reads files from file-service (implemented by the HTTP client).
//
// Download starts the download of fileID, which must belong to owner, and of
// at most limit bytes. Errors are *domain.TaskError: INPUT_NOT_FOUND (unknown
// file, file of another company, not stored yet), TENANT_MISMATCH (campaign or
// task label of another owner), INPUT_TOO_LARGE (announced size over limit),
// DEPENDENCY_UNAVAILABLE (timeout, 5xx). Reads of Body fail with
// INPUT_TOO_LARGE past limit and DEPENDENCY_UNAVAILABLE when the transfer
// breaks. A cancelled ctx gives an error wrapping context.Canceled.
type FileSource interface {
	Download(ctx context.Context, fileID string, owner FileOwner, limit int64) (FileContent, error)
}
