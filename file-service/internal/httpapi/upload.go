package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/files"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
)

// HeaderContentSHA256 carries the optional checksum of an upload, and the
// checksum of a file on the internal content route.
const HeaderContentSHA256 = "X-Content-SHA256"

// storedFile is the JSON answer to an upload (contract schema StoredFile).
type storedFile struct {
	FileID      string      `json:"fileId"`
	CompanyID   string      `json:"companyId"` // echoed: the caller checks it
	Kind        domain.Kind `json:"kind"`
	ContentType string      `json:"contentType"`
	SizeBytes   int64       `json:"sizeBytes"`
	SHA256      string      `json:"sha256"`
	CreatedAt   string      `json:"createdAt"`
}

func newStoredFile(f domain.File) storedFile {
	return storedFile{
		FileID:      f.ID,
		CompanyID:   f.CompanyID,
		Kind:        f.Kind,
		ContentType: f.ContentType,
		SizeBytes:   f.SizeBytes,
		SHA256:      f.SHA256,
		CreatedAt:   f.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// storeFile handles POST /internal/v1/files: the raw body is the file, the
// metadata is in the query string (D3).
func (a *api) storeFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind, err := domain.ParseKind(q.Get("kind"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	labels, err := labelsFromQuery(q)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.upload(w, r, files.UploadInput{
		CompanyID: q.Get("companyId"),
		Kind:      kind,
		Labels:    labels,
		Filename:  q.Get("filename"),
	})
}

// upload streams the request body into the file described by in, and answers
// 201 (new file) or 200 (idempotent replay). It is shared by the internal
// route and the public logo route.
func (a *api) upload(w http.ResponseWriter, r *http.Request, in files.UploadInput) {
	in.ContentType = r.Header.Get("Content-Type")
	in.Size = r.ContentLength // -1 without Content-Length (chunked): refused with 411
	in.SHA256 = r.Header.Get(HeaderContentSHA256)
	in.Body = r.Body

	// One deadline for the whole upload. The context stops the storage call;
	// the read deadline stops a client that stalls, which a context cannot
	// interrupt once a read of the connection is blocked.
	ctx, cancel := context.WithTimeout(r.Context(), a.opts.UploadTimeout)
	defer cancel()
	err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(a.opts.UploadTimeout))
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		logging.FromContext(ctx).WarnContext(ctx, "cannot set the upload read deadline", logging.Err(err))
	}

	stored, err := a.opts.Files.Upload(ctx, in)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if stored.Created {
		status = http.StatusCreated
		a.opts.Metrics.BytesUploaded(string(stored.File.Kind), stored.File.SizeBytes)
	}
	writeJSON(w, status, newStoredFile(stored.File))
}

// labelsFromQuery reads campaignId, taskId and run. Whether each one is
// required or forbidden depends on the kind and is checked by the use case.
func labelsFromQuery(q url.Values) (domain.Labels, error) {
	labels := domain.Labels{CampaignID: q.Get("campaignId"), TaskID: q.Get("taskId")}
	if q.Has("run") {
		run, err := parseRun(q.Get("run"))
		if err != nil {
			return domain.Labels{}, err
		}
		labels.Run = run
	}
	return labels, nil
}

// parseRun reads a run number: a decimal integer >= 1 (CM-D3).
func parseRun(s string) (int, error) {
	run, err := strconv.Atoi(s)
	if err != nil || run < 1 {
		return 0, domain.Invalid("run must be an integer >= 1.")
	}
	return run, nil
}

// uploadLogo handles POST /api/v1/files/logos (D11): the browser sends the
// image as the raw body with the user JWT. The company and the uploader come
// from the token only; a logo has no label and is never deduplicated.
func (a *api) uploadLogo(w http.ResponseWriter, r *http.Request) {
	user, err := a.marketingUser(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.upload(w, r, files.UploadInput{
		CompanyID:  user.CompanyID,
		Kind:       domain.KindLogo,
		Filename:   r.URL.Query().Get("filename"),
		UploadedBy: user.UserID,
	})
}
