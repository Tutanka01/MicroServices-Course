package httpapi

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/files"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
)

// DownloadTimeout bounds the writing of one file to a client (§7): a client
// that stops reading does not hold a connection and a storage reader forever.
const DownloadTimeout = 10 * time.Minute

// Ownership headers of the internal content route: the caller compares them
// with what it expects (tenant check on its side too).
const (
	HeaderCompanyID  = "X-Company-Id"
	HeaderCampaignID = "X-Campaign-Id"
	HeaderTaskID     = "X-Task-Id"
)

// fileMetadata is the JSON answer of getFileReference (contract schema
// FileMetadata): storedFile plus the labels and the filename, absent when not set.
type fileMetadata struct {
	storedFile
	CampaignID string `json:"campaignId,omitempty"`
	TaskID     string `json:"taskId,omitempty"`
	Run        int    `json:"run,omitempty"`
	Filename   string `json:"filename,omitempty"`
}

// fileReference handles GET /internal/v1/files/{fileId}?companyId=.
func (a *api) fileReference(w http.ResponseWriter, r *http.Request) {
	f, err := a.opts.Files.Describe(r.Context(), r.URL.Query().Get("companyId"), r.PathValue("fileId"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, fileMetadata{
		storedFile: newStoredFile(f),
		CampaignID: f.Labels.CampaignID,
		TaskID:     f.Labels.TaskID,
		Run:        f.Labels.Run,
		Filename:   f.Filename,
	})
}

// fileContent handles GET and HEAD /internal/v1/files/{fileId}/content?companyId=.
func (a *api) fileContent(w http.ResponseWriter, r *http.Request) {
	content, err := a.opts.Files.Open(r.Context(), r.URL.Query().Get("companyId"), r.PathValue("fileId"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	f := content.File
	h := w.Header()
	h.Set(HeaderCompanyID, f.CompanyID)
	if f.Labels.CampaignID != "" {
		h.Set(HeaderCampaignID, f.Labels.CampaignID)
	}
	if f.Labels.TaskID != "" {
		h.Set(HeaderTaskID, f.Labels.TaskID)
	}
	h.Set(HeaderContentSHA256, f.SHA256)
	a.serveContent(w, r, content)
}

// serveContent streams an open file with http.ServeContent, which handles
// Range, HEAD and the conditional requests. It closes the content.
//
// The caller has set its own headers; this sets the ones common to every way
// of reading a file. If the storage fails once the answer has started, the
// body ends before Content-Length and net/http closes the connection, so the
// client sees a broken transfer, never a short file that looks complete.
func (a *api) serveContent(w http.ResponseWriter, r *http.Request, content files.Content) {
	f := content.File
	body := &trackedBody{ReadSeeker: content.Body}
	defer func() {
		if err := content.Body.Close(); err != nil {
			logging.FromContext(r.Context()).WarnContext(r.Context(), "cannot close the object reader", logging.Err(err))
		}
	}()

	h := w.Header()
	h.Set("Content-Type", f.ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("ETag", `"`+f.SHA256+`"`) // strong: the checksum of the whole file

	err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(DownloadTimeout))
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		logging.FromContext(r.Context()).WarnContext(r.Context(), "cannot set the download write deadline", logging.Err(err))
	}

	var modTime time.Time
	if f.AvailableAt != nil {
		modTime = *f.AvailableAt
	}
	// The name is empty: the Content-Type is already set, nothing is guessed.
	http.ServeContent(w, r, "", modTime, body)
	a.opts.Metrics.BytesDownloaded(string(f.Kind), body.n)

	if body.err != nil && r.Context().Err() == nil {
		logging.FromContext(r.Context()).ErrorContext(r.Context(), "file transfer broken by a storage error",
			logging.Event("download_broken"),
			slog.String(logging.KeyCompanyID, f.CompanyID), slog.String(logging.KeyFileID, f.ID),
			slog.Int64("bytesRead", body.n), logging.Err(body.err))
	}
}

// trackedBody counts the bytes read from the storage and keeps the first read
// error: http.ServeContent reports neither.
type trackedBody struct {
	io.ReadSeeker
	n   int64
	err error
}

func (b *trackedBody) Read(p []byte) (int, error) {
	n, err := b.ReadSeeker.Read(p)
	b.n += int64(n)
	if err != nil && !errors.Is(err, io.EOF) && b.err == nil {
		b.err = err
	}
	return n, err
}
