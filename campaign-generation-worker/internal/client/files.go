package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

const (
	routeStoreFile   = "POST /internal/v1/files"
	routeFileContent = "GET /internal/v1/files/{fileId}/content"
)

// File kinds of file-service written by this worker (not the asset kinds).
const (
	FileKindAsset   = "asset"
	FileKindPackage = "package"
)

// maxBytesOfKind is the size limit of each file kind this worker uploads.
var maxBytesOfKind = map[string]int64{
	FileKindAsset:   MaxAssetBytes,
	FileKindPackage: MaxPackageBytes,
}

// fileServiceErrorChecksumMismatch is the file-service error code of a body
// that does not match X-Content-SHA256 (400): the bytes were damaged on the
// way, nothing was stored, and the same upload may be sent again.
const fileServiceErrorChecksumMismatch = "CHECKSUM_MISMATCH"

// FileService stores and reads files in file-service (contract:
// file-service/docs/openapi.yaml). app adapts it to task.Files.
type FileService struct{ b *base }

// NewFileService returns the client of file-service at baseURL.
func NewFileService(baseURL string, opts Options) (*FileService, error) {
	b, err := newBase(DependencyFileService, baseURL, opts)
	if err != nil {
		return nil, err
	}
	return &FileService{b: b}, nil
}

// Upload is one file to store (POST /internal/v1/files, raw body).
// (CompanyID, TaskID, Run, Kind) is the idempotency key of file-service.
type Upload struct {
	CompanyID  string
	CampaignID string
	TaskID     string
	Run        int
	// Kind is FileKindAsset or FileKindPackage.
	Kind string
	// Filename is for display only (Content-Disposition of the download).
	Filename    string
	ContentType string
	// Body holds exactly Size bytes.
	Body io.Reader
	Size int64
	// SHA256 is the hex SHA-256 of the body (X-Content-SHA256), optional.
	SHA256 string
}

// StoredFile is the answer to an upload: the file stored by this call (201),
// or the one stored first under the same key (200, idempotent replay).
type StoredFile struct {
	FileID      string `json:"fileId"`
	CompanyID   string `json:"companyId"`
	Kind        string `json:"kind"`
	ContentType string `json:"contentType"`
	SizeBytes   int64  `json:"sizeBytes"`
	SHA256      string `json:"sha256"`
	// Replayed is true for a 200 answer: the body sent was ignored.
	Replayed bool `json:"-"`
}

// Upload stores a file.
//
// The upload of an asset is bounded like a JSON call, by the response header
// timeout: this worker only uploads text assets, a few KB each, and
// config.MinTextTaskDeadline counts the upload as one such call. A package is
// bounded by the transfer timeout (its task has its own, unscaled deadline).
//
// Errors are *domain.TaskError: DEPENDENCY_UNAVAILABLE (timeout, 5xx, 409
// upload of the same key in progress elsewhere, 400 CHECKSUM_MISMATCH body
// damaged on the way, unusable answer),
// INPUT_TOO_LARGE (over the limit of the kind, or 413), TENANT_MISMATCH (the
// answer names another company). A cancelled ctx gives an error wrapping
// context.Canceled.
func (c *FileService) Upload(ctx context.Context, u Upload) (StoredFile, error) {
	limit, ok := maxBytesOfKind[u.Kind]
	switch {
	case !ok:
		return StoredFile{}, programError("unknown file kind %.16q", u.Kind)
	case u.Size <= 0 || u.Body == nil:
		return StoredFile{}, programError("empty upload")
	case u.Size > limit:
		return StoredFile{}, domain.NewError(domain.CodeInputTooLarge,
			fmt.Errorf("%s: %d bytes, limit of %s is %d", routeStoreFile, u.Size, u.Kind, limit))
	case u.Run < 1:
		return StoredFile{}, programError("run %d is below 1", u.Run)
	}

	q := url.Values{
		"companyId":  {u.CompanyID},
		"kind":       {u.Kind},
		"campaignId": {u.CampaignID},
		"taskId":     {u.TaskID},
		"run":        {strconv.Itoa(u.Run)},
	}
	if u.Filename != "" {
		q.Set("filename", u.Filename)
	}
	h := http.Header{
		"Content-Type": {u.ContentType},
		"Accept":       {"application/json"},
	}
	if u.SHA256 != "" {
		h.Set("X-Content-SHA256", u.SHA256)
	}
	resp, err := c.b.send(ctx, request{
		method:         http.MethodPost,
		route:          routeStoreFile,
		segments:       []string{"internal", "v1", "files"},
		query:          q,
		header:         h,
		body:           u.Body,
		size:           u.Size,
		transfer:       u.Kind == FileKindPackage,
		ok:             []int{http.StatusCreated, http.StatusOK},
		retryable:      []int{http.StatusConflict},
		retryableCodes: []string{fileServiceErrorChecksumMismatch},
		// The route exists: a 404 means the call was misrouted (X-Forwarded-*).
		notFound: domain.CodeDependencyUnavailable,
	})
	if err != nil {
		return StoredFile{}, err
	}
	a := StoredFile{Replayed: resp.StatusCode == http.StatusOK}
	if err := c.b.decode(ctx, routeStoreFile, resp, &a); err != nil {
		return StoredFile{}, err
	}

	switch {
	case a.CompanyID != u.CompanyID:
		return StoredFile{}, tenantMismatch(ctx, c.b.dependency, routeStoreFile, "stored_file")
	case a.Kind != u.Kind:
		return StoredFile{}, invalidAnswer(c.b.dependency, routeStoreFile, "another file kind")
	case !domain.ValidID(a.FileID) || a.SizeBytes <= 0:
		return StoredFile{}, invalidAnswer(c.b.dependency, routeStoreFile, "no valid fileId or size")
	}
	return a, nil
}

// Owner is what a downloaded file must belong to. CompanyID is always
// checked; CampaignID and TaskID only when set.
type Owner struct {
	CompanyID  string
	CampaignID string
	TaskID     string
}

// Content is a file being downloaded.
type Content struct {
	// Body streams at most the limit given to Download: reading past it fails
	// with INPUT_TOO_LARGE. Close must be called; it ends the call.
	Body        io.ReadCloser
	ContentType string
	// Size is the Content-Length, -1 when unknown.
	Size int64
	// SHA256 is the X-Content-SHA256 header (computed at upload), "" when absent.
	SHA256 string
}

// Download starts the download of a file of owner.CompanyID
// (GET /internal/v1/files/{fileId}/content?companyId=…). The whole transfer
// is bounded by the transfer timeout; limit bounds its size.
//
// Errors are *domain.TaskError: INPUT_NOT_FOUND (unknown file, file of
// another company, not stored yet), TENANT_MISMATCH (X-Company-Id,
// X-Campaign-Id or X-Task-Id differ from owner), INPUT_TOO_LARGE (over
// limit), DEPENDENCY_UNAVAILABLE (timeout, 5xx). A cancelled ctx gives an
// error wrapping context.Canceled; the same holds for the reads of Body.
func (c *FileService) Download(ctx context.Context, fileID string, owner Owner, limit int64) (Content, error) {
	if limit <= 0 {
		return Content{}, programError("download limit must be positive")
	}
	resp, err := c.b.send(ctx, request{
		method:   http.MethodGet,
		route:    routeFileContent,
		segments: []string{"internal", "v1", "files", fileID, "content"},
		query:    url.Values{"companyId": {owner.CompanyID}},
		transfer: true,
		ok:       []int{http.StatusOK},
	})
	if err != nil {
		return Content{}, err
	}
	h := resp.Header
	switch {
	case h.Get("X-Company-Id") != owner.CompanyID,
		owner.CampaignID != "" && h.Get("X-Campaign-Id") != owner.CampaignID,
		owner.TaskID != "" && h.Get("X-Task-Id") != owner.TaskID:
		resp.Close()
		return Content{}, tenantMismatch(ctx, c.b.dependency, routeFileContent, "file")
	case resp.ContentLength > limit:
		resp.Close()
		return Content{}, domain.NewError(domain.CodeInputTooLarge,
			fmt.Errorf("%s: file of %d bytes, limit is %d", routeFileContent, resp.ContentLength, limit))
	}
	return Content{
		Body:        &limitedBody{ctx: ctx, b: c.b, resp: resp, r: io.LimitReader(resp.Body, limit+1), limit: limit},
		ContentType: h.Get("Content-Type"),
		Size:        resp.ContentLength,
		SHA256:      h.Get("X-Content-SHA256"),
	}, nil
}

// limitedBody streams a download, fails past its limit and maps read errors.
type limitedBody struct {
	// ctx is the caller's: the reads belong to the call started by Download.
	ctx   context.Context
	b     *base
	resp  *response
	r     io.Reader
	limit int64
	read  int64
}

func (l *limitedBody) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	l.read += int64(n)
	if l.read > l.limit {
		return n, domain.NewError(domain.CodeInputTooLarge,
			fmt.Errorf("%s: file over %d bytes", routeFileContent, l.limit))
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return n, l.b.transportError(l.ctx, routeFileContent, err)
	}
	return n, err
}

func (l *limitedBody) Close() error {
	l.resp.Close()
	return nil
}
