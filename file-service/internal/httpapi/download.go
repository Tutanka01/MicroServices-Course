package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/auth"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/metrics"
)

// maxJSONBodyBytes bounds a JSON request body (§6.1).
const maxJSONBodyBytes = 16 << 10

// queryDownloadToken is the query parameter carrying a download token. A
// browser link cannot send an Authorization header, hence the URL (D10).
const queryDownloadToken = "token"

// downloadLinkRequest is the body of createDownloadLink.
type downloadLinkRequest struct {
	CompanyID string `json:"companyId"`
	UserID    string `json:"userId"`
}

// downloadLink is the answer of createDownloadLink.
type downloadLink struct {
	// URL is relative: same origin as the frontend, behind the gateway.
	URL       string `json:"url"`
	ExpiresAt string `json:"expiresAt"`
}

// createDownloadLink handles POST /internal/v1/files/{fileId}/download-links.
// The campaign-manager calls it with the company and the user of the JWT it
// has validated; the link is personal and short-lived (BR8).
func (a *api) createDownloadLink(w http.ResponseWriter, r *http.Request) {
	var req downloadLinkRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		a.fail(w, r, err)
		return
	}
	switch {
	case req.UserID == "":
		a.fail(w, r, domain.Invalid("userId is required."))
		return
	case !domain.ValidID(req.UserID):
		a.fail(w, r, domain.Invalid("userId is malformed."))
		return
	}

	// The file must exist, be AVAILABLE and belong to the company: 404 otherwise.
	f, err := a.opts.Files.Describe(r.Context(), req.CompanyID, r.PathValue("fileId"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	token, expiresAt, err := a.opts.Links.Issue(auth.Link{FileID: f.ID, CompanyID: f.CompanyID, UserID: req.UserID})
	if err != nil {
		a.fail(w, r, err)
		return
	}

	logging.FromContext(r.Context()).InfoContext(r.Context(), "download link created",
		logging.Event("download_link_created"),
		slog.String(logging.KeyCompanyID, f.CompanyID), slog.String(logging.KeyFileID, f.ID),
		slog.String(logging.KeyUserID, req.UserID))
	writeJSON(w, http.StatusCreated, downloadLink{
		URL:       "/api/v1/files/" + f.ID + "/download?" + queryDownloadToken + "=" + url.QueryEscape(token),
		ExpiresAt: expiresAt.UTC().Format(time.RFC3339),
	})
}

// downloadFile handles GET and HEAD /api/v1/files/{fileId}/download (FR12),
// the only way for a user to read a file.
func (a *api) downloadFile(w http.ResponseWriter, r *http.Request) {
	fileID := r.PathValue("fileId")
	if !domain.ValidFileID(fileID) {
		a.fail(w, r, domain.Invalid("fileId is malformed."))
		return
	}

	who, via, err := a.downloader(r, fileID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	// The company comes from the token only. A file of another company is a
	// 404 like an unknown one (D9).
	content, err := a.opts.Files.Open(r.Context(), who.CompanyID, fileID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			// Worth watching: someone holding a valid credential asks for a file
			// that is not theirs, or no longer there.
			a.opts.Metrics.SecurityEvent(metrics.SecurityDownloadNotFound)
		}
		a.fail(w, r, err)
		return
	}
	f := content.File

	h := w.Header()
	// Always a download, never rendered: the content comes from users and LLMs.
	h.Set("Content-Disposition", domain.ContentDisposition(f.Filename, f.ID))
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Referrer-Policy", "no-referrer") // the token is in the URL

	if r.Method == http.MethodGet {
		logging.FromContext(r.Context()).InfoContext(r.Context(), "file downloaded",
			logging.Event("file_downloaded"),
			slog.String(logging.KeyCompanyID, f.CompanyID), slog.String(logging.KeyFileID, f.ID),
			slog.String(logging.KeyUserID, who.UserID), slog.String(logging.KeyKind, string(f.Kind)),
			slog.String("via", via))
	}
	a.serveContent(w, r, content)
}

// downloader authenticates a download. A download token, when the parameter
// is present, is the only credential looked at; otherwise the user JWT is.
// It returns who downloads and how ("link" or "jwt").
func (a *api) downloader(r *http.Request, fileID string) (auth.Principal, string, error) {
	if q := r.URL.Query(); q.Has(queryDownloadToken) {
		link, err := a.opts.Links.Verify(q.Get(queryDownloadToken), fileID)
		if err != nil {
			a.tokenRefused(r, err)
			return auth.Principal{}, "", err
		}
		// A link is created for a marketing user by the campaign-manager.
		return auth.Principal{UserID: link.UserID, CompanyID: link.CompanyID, Role: auth.RoleMarketingUser}, "link", nil
	}
	p, err := a.marketingUser(r)
	return p, "jwt", err
}

// marketingUser authenticates the user JWT of a public request and checks its
// role: the files of the companies are not for platform administrators (BR9).
func (a *api) marketingUser(r *http.Request) (auth.Principal, error) {
	p, err := a.opts.Users.Verify(bearerToken(r.Header.Get("Authorization")))
	if err != nil {
		a.tokenRefused(r, err)
		return auth.Principal{}, err
	}
	if p.Role != auth.RoleMarketingUser {
		logging.FromContext(r.Context()).WarnContext(r.Context(), "role refused",
			logging.Event("insufficient_role"), slog.String(logging.KeyUserID, p.UserID))
		a.opts.Metrics.SecurityEvent(metrics.SecurityInsufficientRole)
		return auth.Principal{}, domain.ErrInsufficientRole
	}
	return p, nil
}

// tokenRefused logs why a token was refused. The caller only ever sees the
// same 401; the token itself is never logged.
func (a *api) tokenRefused(r *http.Request, err error) {
	logging.FromContext(r.Context()).WarnContext(r.Context(), "token refused",
		logging.Event("invalid_token"), logging.Err(err))
	a.opts.Metrics.SecurityEvent(metrics.SecurityInvalidToken)
}

// bearerToken returns the token of an "Authorization: Bearer <token>" header,
// or "" when the header is absent or uses another scheme.
func bearerToken(header string) string {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// decodeJSONBody reads a small JSON object into v. Unknown fields, trailing
// data and bodies over 16 KiB are refused with a 400.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return domain.Invalid("The request body is too large.")
		}
		return domain.Invalid("The request body is not the expected JSON object.")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return domain.Invalid("The request body must hold a single JSON object.")
	}
	return nil
}
