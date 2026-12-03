package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/auth"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// createLink asks for a download link as the campaign-manager does.
func (a *testAPI) createLinkRequest(t *testing.T, fileID, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/internal/v1/files/"+fileID+"/download-links", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return a.do(r)
}

// link returns a valid download URL of fileID for userA of companyA.
func (a *testAPI) link(t *testing.T, fileID string) string {
	t.Helper()
	w := a.createLinkRequest(t, fileID, `{"companyId":"`+companyA+`","userId":"`+userA+`"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create link: status = %d, body = %s", w.Code, w.Body)
	}
	return decodeJSON[downloadLink](t, w).URL
}

func downloadPath(fileID string) string { return "/api/v1/files/" + fileID + "/download" }

func bearer(token string) http.Header { return http.Header{"Authorization": {"Bearer " + token}} }

// packageQuery is the upload of a campaign package with a name.
func packageQuery(filename string) url.Values {
	return url.Values{
		"companyId": {companyA}, "kind": {"package"}, "campaignId": {campaign},
		"taskId": {"task_package"}, "run": {"1"}, "filename": {filename},
	}
}

func TestCreateDownloadLink(t *testing.T) {
	api := newTestAPI(t)
	pkg := api.upload(t, packageQuery("campaign.zip"), "application/zip", zipArchive)

	w := api.createLinkRequest(t, pkg.FileID, `{"companyId":"`+companyA+`","userId":"`+userA+`"}`)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
	got := decodeJSON[downloadLink](t, w)
	prefix := "/api/v1/files/" + pkg.FileID + "/download?token="
	if !strings.HasPrefix(got.URL, prefix) {
		t.Fatalf("url = %q, want a relative URL starting with %q", got.URL, prefix)
	}
	if got.ExpiresAt != "2026-12-02T10:30:00Z" { // clock + 15 min
		t.Errorf("expiresAt = %q", got.ExpiresAt)
	}
	token := strings.TrimPrefix(got.URL, prefix)
	if strings.Contains(api.logs.String(), token) {
		t.Error("the token is in the logs")
	}
	if !strings.Contains(api.logs.String(), `"event":"download_link_created"`) {
		t.Error("the link creation is not logged")
	}
}

func TestCreateDownloadLinkRejected(t *testing.T) {
	api := newTestAPI(t)
	pkg := api.upload(t, packageQuery("campaign.zip"), "application/zip", zipArchive)
	pending := api.pendingOtherTask(t)
	body := func(company, user string) string { return `{"companyId":"` + company + `","userId":"` + user + `"}` }

	tests := []struct {
		name   string
		fileID string
		body   string
		status int
		code   domain.Code
	}{
		{"file of another company", pkg.FileID, body(companyB, userB), 404, domain.CodeNotFound},
		{"unknown file", domain.NewFileID(), body(companyA, userA), 404, domain.CodeNotFound},
		{"upload in progress", pending.ID, body(companyA, userA), 404, domain.CodeNotFound},
		{"malformed fileId", "file_x", body(companyA, userA), 400, domain.CodeValidation},
		{"missing userId", pkg.FileID, `{"companyId":"` + companyA + `"}`, 400, domain.CodeValidation},
		{"malformed userId", pkg.FileID, body(companyA, "a b"), 400, domain.CodeValidation},
		{"missing companyId", pkg.FileID, `{"userId":"` + userA + `"}`, 400, domain.CodeValidation},
		{"unknown field", pkg.FileID, `{"companyId":"` + companyA + `","userId":"` + userA + `","ttl":"1h"}`, 400, domain.CodeValidation},
		{"not JSON", pkg.FileID, `companyId=x`, 400, domain.CodeValidation},
		{"empty body", pkg.FileID, ``, 400, domain.CodeValidation},
		{"two objects", pkg.FileID, body(companyA, userA) + body(companyA, userA), 400, domain.CodeValidation},
		{"body over 16 KiB", pkg.FileID, `{"companyId":"` + strings.Repeat("a", 17<<10) + `"}`, 400, domain.CodeValidation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantError(t, api.createLinkRequest(t, tt.fileID, tt.body), tt.status, tt.code)
		})
	}

	t.Run("forwarded request", func(t *testing.T) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/internal/v1/files/"+pkg.FileID+"/download-links", strings.NewReader(body(companyA, userA)))
		r.Header.Set("X-Forwarded-Host", "brightfield.example")
		wantError(t, api.do(r), http.StatusNotFound, domain.CodeNotFound)
	})
}

// E1: the user follows the link and gets exactly the stored bytes, as an attachment.
func TestDownloadWithLink(t *testing.T) {
	api := newTestAPI(t)
	pkg := api.upload(t, packageQuery("Campagne été 2027.zip"), "application/zip", zipArchive)
	link := api.link(t, pkg.FileID)

	w := api.get(t, http.MethodGet, link, nil)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
	if sha256Hex(w.Body.Bytes()) != pkg.SHA256 {
		t.Error("downloaded bytes differ from the uploaded ones")
	}
	for name, want := range map[string]string{
		"Content-Type":            "application/zip",
		"Content-Disposition":     `attachment; filename="Campagne _t_ 2027.zip"; filename*=UTF-8''Campagne%20%C3%A9t%C3%A9%202027.zip`,
		"X-Content-Type-Options":  "nosniff",
		"Cache-Control":           "private, no-store",
		"Content-Security-Policy": "sandbox; default-src 'none'",
		"Referrer-Policy":         "no-referrer",
		"ETag":                    `"` + pkg.SHA256 + `"`,
		"Accept-Ranges":           "bytes",
	} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	// The internal ownership headers are not for browsers.
	for _, name := range []string{HeaderCompanyID, HeaderCampaignID, HeaderTaskID} {
		if _, ok := w.Header()[name]; ok {
			t.Errorf("%s is exposed on the public route", name)
		}
	}
	api.wantNoOpenReader(t)

	// Who downloaded what is logged; the token never is.
	var event map[string]any
	for _, l := range logLines(t, api.logs) {
		if l["event"] == "file_downloaded" {
			event = l
		}
	}
	if event == nil || event["userId"] != userA || event["companyId"] != companyA || event["fileId"] != pkg.FileID || event["via"] != "link" {
		t.Errorf("file_downloaded event = %v", event)
	}
	if token := strings.SplitN(link, "token=", 2)[1]; strings.Contains(api.logs.String(), token) {
		t.Error("the token is in the logs")
	}
}

func TestDownloadHeadAndRange(t *testing.T) {
	api := newTestAPI(t)
	pkg := api.upload(t, packageQuery("campaign.zip"), "application/zip", zipArchive)
	link := api.link(t, pkg.FileID)

	head := api.get(t, http.MethodHead, link, nil)
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Length") != "132" {
		t.Errorf("HEAD: status = %d, body = %d bytes, Content-Length = %q",
			head.Code, head.Body.Len(), head.Header().Get("Content-Length"))
	}
	if head.Header().Get("Content-Disposition") == "" || head.Header().Get("Cache-Control") != "private, no-store" {
		t.Errorf("HEAD headers = %v", head.Header())
	}
	if strings.Contains(api.logs.String(), `"event":"file_downloaded"`) {
		t.Error("a HEAD request is logged as a download")
	}

	part := api.get(t, http.MethodGet, link, http.Header{"Range": {"bytes=0-3"}})
	if part.Code != http.StatusPartialContent || part.Body.String() != "PK\x03\x04" {
		t.Errorf("Range: status = %d, body = %q", part.Code, part.Body)
	}
	if part.Header().Get("Content-Disposition") == "" {
		t.Error("a partial answer must be an attachment too")
	}
}

// A file without a name is downloaded under its identifier.
func TestDownloadWithoutFilename(t *testing.T) {
	api := newTestAPI(t)
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)

	w := api.get(t, http.MethodGet, api.link(t, stored.FileID), nil)

	want := `attachment; filename="` + stored.FileID + `"; filename*=UTF-8''` + stored.FileID
	if w.Code != http.StatusOK || w.Header().Get("Content-Disposition") != want {
		t.Errorf("status = %d, Content-Disposition = %q", w.Code, w.Header().Get("Content-Disposition"))
	}
}

func TestDownloadWithUserJWT(t *testing.T) {
	api := newTestAPI(t)
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)

	w := api.get(t, http.MethodGet, downloadPath(stored.FileID), bearer(api.userJWT(t, userA, companyA, "marketing_user")))

	if w.Code != http.StatusOK || w.Body.String() != string(markdownDoc) {
		t.Fatalf("status = %d, body = %q", w.Code, w.Body)
	}
	if !strings.Contains(api.logs.String(), `"via":"jwt"`) {
		t.Error("the download is not logged with its authentication method")
	}

	// The scheme is case-insensitive (RFC 9110).
	h := http.Header{"Authorization": {"bearer " + api.userJWT(t, userA, companyA, "marketing_user")}}
	if w := api.get(t, http.MethodGet, downloadPath(stored.FileID), h); w.Code != http.StatusOK {
		t.Errorf("lowercase scheme: status = %d", w.Code)
	}
}

// E6: who may not download, and what each one is told (S1, S2, BR9).
func TestDownloadRefused(t *testing.T) {
	api := newTestAPI(t)
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	other := api.upload(t, assetQuery("2"), "text/markdown", markdownDoc)
	path := downloadPath(stored.FileID)
	validLink := api.link(t, stored.FileID)
	validToken := strings.SplitN(validLink, "token=", 2)[1]
	otherToken := strings.SplitN(api.link(t, other.FileID), "token=", 2)[1]
	userToken := api.userJWT(t, userA, companyA, "marketing_user")

	foreign, err := auth.NewLinkTokens([]byte("another-secret-of-32-bytes-long!"), time.Hour, api.clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	forged, _, err := foreign.Issue(auth.Link{FileID: stored.FileID, CompanyID: companyA, UserID: userA})
	if err != nil {
		t.Fatal(err)
	}
	// A valid signature is not enough: the company of the token must own the file.
	links, err := auth.NewLinkTokens([]byte(testLinkSecret), testLinkTTL, api.clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	wrongCompany, _, err := links.Issue(auth.Link{FileID: stored.FileID, CompanyID: companyB, UserID: userB})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		path   string
		header http.Header
		status int
		code   domain.Code
	}{
		{"no credential", path, nil, 401, domain.CodeInvalidToken},
		{"empty token parameter", path + "?token=", nil, 401, domain.CodeInvalidToken},
		{"garbage token", path + "?token=abc", nil, 401, domain.CodeInvalidToken},
		{"token signed by someone else", path + "?token=" + forged, nil, 401, domain.CodeInvalidToken},
		{"token of another file", path + "?token=" + otherToken, nil, 401, domain.CodeInvalidToken},
		{"user JWT used as a download token", path + "?token=" + userToken, nil, 401, domain.CodeInvalidToken},
		{"bad token wins over a valid JWT", path + "?token=abc", bearer(userToken), 401, domain.CodeInvalidToken},
		{"download token used as a JWT", path, bearer(validToken), 401, domain.CodeInvalidToken},
		{"basic authentication", path, http.Header{"Authorization": {"Basic dXNlcjpwYXNz"}}, 401, domain.CodeInvalidToken},
		{"expired JWT", path, bearer(api.userJWT(t, userA, companyA, "marketing_user",
			func(c jwt.MapClaims) { c["exp"] = api.clock.Now().Add(-time.Second).Unix() })), 401, domain.CodeInvalidToken},
		{"JWT for another API", path, bearer(api.userJWT(t, userA, companyA, "marketing_user",
			func(c jwt.MapClaims) { c["aud"] = "another-api" })), 401, domain.CodeInvalidToken},
		{"platform admin", path, bearer(api.userJWT(t, userA, auth.PlatformCompanyID, "platform_admin")), 403, domain.CodeInsufficientRole},
		{"admin claiming the company", path, bearer(api.userJWT(t, userA, companyA, "platform_admin")), 403, domain.CodeInsufficientRole},
		{"user of another company", path, bearer(api.userJWT(t, userB, companyB, "marketing_user")), 404, domain.CodeNotFound},
		{"link of another company", path + "?token=" + wrongCompany, nil, 404, domain.CodeNotFound},
		{"unknown file", downloadPath(domain.NewFileID()), bearer(userToken), 404, domain.CodeNotFound},
		{"malformed fileId", downloadPath("file_1"), bearer(userToken), 400, domain.CodeValidation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := api.get(t, http.MethodGet, tt.path, tt.header)
			wantError(t, w, tt.status, tt.code)
			if tt.status == http.StatusUnauthorized && w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("WWW-Authenticate = %q, want Bearer", w.Header().Get("WWW-Authenticate"))
			}
			if strings.Contains(w.Body.String(), "Launch post") {
				t.Error("a refused download returned file content")
			}
			api.wantNoOpenReader(t)

			// HEAD: same status, no body.
			head := api.get(t, http.MethodHead, tt.path, tt.header)
			if head.Code != tt.status {
				t.Errorf("HEAD status = %d, want %d", head.Code, tt.status)
			}
		})
	}

	// Every 401 has the same body: the reason is only in the logs.
	t.Run("401 answers do not tell why", func(t *testing.T) {
		expired := api.get(t, http.MethodGet, path, bearer(api.userJWT(t, userA, companyA, "marketing_user",
			func(c jwt.MapClaims) { c["exp"] = api.clock.Now().Add(-time.Second).Unix() })))
		missing := api.get(t, http.MethodGet, path, nil)
		if decodeEnvelope(t, expired.Body.Bytes()).Error != decodeEnvelope(t, missing.Body.Bytes()).Error {
			t.Errorf("expired: %s\nmissing: %s", expired.Body, missing.Body)
		}
		if !strings.Contains(api.logs.String(), "token expired") {
			t.Error("the reason is not in the logs")
		}
	})
}

// BR8: a link stops working after 15 minutes.
func TestDownloadLinkExpires(t *testing.T) {
	api := newTestAPI(t)
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	link := api.link(t, stored.FileID)

	api.clock.Advance(testLinkTTL - time.Second)
	if w := api.get(t, http.MethodGet, link, nil); w.Code != http.StatusOK {
		t.Fatalf("one second before expiry: status = %d", w.Code)
	}
	api.clock.Advance(2 * time.Second)
	wantError(t, api.get(t, http.MethodGet, link, nil), http.StatusUnauthorized, domain.CodeInvalidToken)
}

// A link does not outlive its file: the file is checked again at each use.
func TestDownloadLinkOfDeletedFile(t *testing.T) {
	api := newTestAPI(t)
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	link := api.link(t, stored.FileID)
	if _, err := api.store.MarkDeletingByTask(context.Background(), companyA, taskPost, 1, api.clock.Now()); err != nil {
		t.Fatal(err)
	}

	wantError(t, api.get(t, http.MethodGet, link, nil), http.StatusNotFound, domain.CodeNotFound)
}

// The internal routes are not reachable with a user credential trick: they
// ignore Authorization, and the public prefix has no upload or delete.
func TestPublicPrefixOnlyServesDownloads(t *testing.T) {
	api := newTestAPI(t)
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	token := bearer(api.userJWT(t, userA, companyA, "marketing_user"))

	for _, tt := range []struct {
		method, path string
		status       int
	}{
		{http.MethodDelete, downloadPath(stored.FileID), http.StatusMethodNotAllowed},
		{http.MethodPost, downloadPath(stored.FileID), http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v1/files/" + stored.FileID, http.StatusNotFound},
		{http.MethodGet, "/api/v1/files/" + stored.FileID + "/content", http.StatusNotFound},
		{http.MethodGet, "/api/v1/files", http.StatusNotFound},
	} {
		if w := api.get(t, tt.method, tt.path, token); w.Code != tt.status {
			t.Errorf("%s %s: status = %d, want %d", tt.method, tt.path, w.Code, tt.status)
		}
	}
}
