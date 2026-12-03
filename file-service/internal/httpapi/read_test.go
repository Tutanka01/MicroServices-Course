package httpapi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/files"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
)

// get serves a GET (or another method) on an internal file route.
func (a *testAPI) get(t *testing.T, method, path string, header http.Header) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	for k, v := range header {
		r.Header[http.CanonicalHeaderKey(k)] = v
	}
	return a.do(r)
}

func referencePath(fileID, companyID string) string {
	return "/internal/v1/files/" + fileID + "?companyId=" + url.QueryEscape(companyID)
}

func contentPath(fileID, companyID string) string {
	return "/internal/v1/files/" + fileID + "/content?companyId=" + url.QueryEscape(companyID)
}

// wantNoOpenReader checks that the handler closed its storage reader.
func (a *testAPI) wantNoOpenReader(t *testing.T) {
	t.Helper()
	if n := a.objects.OpenReaders(); n != 0 {
		t.Errorf("%d storage reader(s) left open", n)
	}
}

func TestFileReference(t *testing.T) {
	api := newTestAPI(t)
	q := assetQuery("1")
	q.Set("filename", "post.md")
	asset := api.upload(t, q, "text/markdown", markdownDoc)
	logo := api.upload(t, url.Values{"companyId": {companyA}, "kind": {"logo"}}, "image/png", pngImage)

	t.Run("asset with its labels", func(t *testing.T) {
		w := api.get(t, http.MethodGet, referencePath(asset.FileID, companyA), nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body)
		}
		got := decodeJSON[fileMetadata](t, w)
		want := fileMetadata{storedFile: asset, CampaignID: campaign, TaskID: taskPost, Run: 1, Filename: "post.md"}
		if got != want {
			t.Errorf("metadata = %+v\nwant       %+v", got, want)
		}
	})

	// auth-company accepts a logoFileId only when kind is "logo".
	t.Run("logo without labels", func(t *testing.T) {
		w := api.get(t, http.MethodGet, referencePath(logo.FileID, companyA), nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body)
		}
		fields := decodeJSON[map[string]any](t, w)
		if fields["kind"] != "logo" {
			t.Errorf("kind = %v, want logo", fields["kind"])
		}
		for _, absent := range []string{"campaignId", "taskId", "run", "filename"} {
			if _, ok := fields[absent]; ok {
				t.Errorf("%s is present for a logo: %v", absent, fields)
			}
		}
	})
}

// Every way a file can be "not there" looks the same to the caller (D9).
func TestFileRoutesNotFound(t *testing.T) {
	api := newTestAPI(t)
	ctx := context.Background()
	available := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	pending := api.pendingOtherTask(t) // hidden while its upload runs

	deleting := api.upload(t, assetQuery("2"), "text/markdown", markdownDoc)
	deleted := api.upload(t, assetQuery("3"), "text/markdown", markdownDoc)
	for _, run := range []int{2, 3} {
		if _, err := api.store.MarkDeletingByTask(ctx, companyA, taskPost, run, api.clock.Now()); err != nil {
			t.Fatalf("MarkDeletingByTask: %v", err)
		}
	}
	if ok, err := api.store.MarkDeleted(ctx, companyA, deleted.FileID); err != nil || !ok {
		t.Fatalf("MarkDeleted: ok=%v err=%v", ok, err)
	}

	tests := []struct {
		name            string
		fileID, company string
	}{
		{"file of another company", available.FileID, companyB},
		{"unknown file", domain.NewFileID(), companyA},
		{"upload in progress", pending.ID, companyA},
		{"file being deleted", deleting.FileID, companyA},
		{"deleted file", deleted.FileID, companyA},
	}
	for _, tt := range tests {
		for route, path := range map[string]string{
			"reference": referencePath(tt.fileID, tt.company),
			"content":   contentPath(tt.fileID, tt.company),
		} {
			t.Run(tt.name+"/"+route, func(t *testing.T) {
				w := api.get(t, http.MethodGet, path, nil)
				wantError(t, w, http.StatusNotFound, domain.CodeNotFound)
				if strings.Contains(w.Body.String(), "company") {
					t.Errorf("the answer hints at the reason: %s", w.Body)
				}
				api.wantNoOpenReader(t)
			})
		}
	}
}

// pendingOtherTask inserts the PENDING row of an upload in progress for
// another task of companyA.
func (a *testAPI) pendingOtherTask(t *testing.T) domain.File {
	t.Helper()
	id := domain.NewFileID()
	f, err := a.store.InsertPending(context.Background(), domain.File{
		ID: id, CompanyID: companyA, Kind: domain.KindAsset, Status: domain.StatusPending,
		ObjectKey: domain.ObjectKey(companyA, domain.KindAsset, id), ContentType: domain.TypeMarkdown,
		SizeBytes: 10, Labels: domain.Labels{CampaignID: campaign, TaskID: "task_other", Run: 1},
		CreatedAt: a.clock.Now(),
	})
	if err != nil {
		t.Fatalf("InsertPending: %v", err)
	}
	return f
}

func TestFileRoutesValidation(t *testing.T) {
	api := newTestAPI(t)
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)

	tests := []struct {
		name string
		path string
	}{
		{"reference, malformed fileId", referencePath("file_NOT-AN-ID", companyA)},
		{"reference, missing companyId", "/internal/v1/files/" + stored.FileID},
		{"reference, malformed companyId", referencePath(stored.FileID, "a/b")},
		{"content, malformed fileId", contentPath("123", companyA)},
		{"content, missing companyId", "/internal/v1/files/" + stored.FileID + "/content"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantError(t, api.get(t, http.MethodGet, tt.path, nil), http.StatusBadRequest, domain.CodeValidation)
		})
	}

	t.Run("forwarded request", func(t *testing.T) {
		for _, path := range []string{referencePath(stored.FileID, companyA), contentPath(stored.FileID, companyA)} {
			w := api.get(t, http.MethodGet, path, http.Header{"X-Forwarded-For": {"203.0.113.7"}})
			wantError(t, w, http.StatusNotFound, domain.CodeNotFound)
		}
	})
}

func TestFileContent(t *testing.T) {
	api := newTestAPI(t)
	api.clock.Advance(1500 * time.Millisecond) // Last-Modified has a one-second precision
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	path := contentPath(stored.FileID, companyA)
	etag := `"` + stored.SHA256 + `"`

	t.Run("whole file", func(t *testing.T) {
		w := api.get(t, http.MethodGet, path, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body)
		}
		if w.Body.String() != string(markdownDoc) {
			t.Errorf("body differs from the upload")
		}
		for name, want := range map[string]string{
			"Content-Type":           "text/markdown",
			"Content-Length":         "72",
			"ETag":                   etag,
			"Last-Modified":          "Wed, 02 Dec 2026 10:15:01 GMT",
			"Accept-Ranges":          "bytes",
			"X-Content-Type-Options": "nosniff",
			HeaderCompanyID:          companyA,
			HeaderCampaignID:         campaign,
			HeaderTaskID:             taskPost,
			HeaderContentSHA256:      stored.SHA256,
		} {
			if got := w.Header().Get(name); got != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		}
		api.wantNoOpenReader(t)
	})

	t.Run("range", func(t *testing.T) {
		w := api.get(t, http.MethodGet, path, http.Header{"Range": {"bytes=2-12"}})
		if w.Code != http.StatusPartialContent {
			t.Fatalf("status = %d, want 206", w.Code)
		}
		if w.Body.String() != "Launch post" || w.Header().Get("Content-Range") != "bytes 2-12/72" {
			t.Errorf("body = %q, Content-Range = %q", w.Body, w.Header().Get("Content-Range"))
		}
		if w.Header().Get(HeaderCompanyID) != companyA {
			t.Error("a partial answer must carry the ownership headers too")
		}
		api.wantNoOpenReader(t)
	})

	t.Run("range outside the file", func(t *testing.T) {
		w := api.get(t, http.MethodGet, path, http.Header{"Range": {"bytes=500-600"}})
		if w.Code != http.StatusRequestedRangeNotSatisfiable {
			t.Errorf("status = %d, want 416", w.Code)
		}
		api.wantNoOpenReader(t)
	})

	t.Run("head", func(t *testing.T) {
		w := api.get(t, http.MethodHead, path, nil)
		if w.Code != http.StatusOK || w.Body.Len() != 0 {
			t.Errorf("status = %d, body length = %d", w.Code, w.Body.Len())
		}
		if w.Header().Get("Content-Length") != "72" || w.Header().Get("ETag") != etag {
			t.Errorf("headers = %v", w.Header())
		}
		api.wantNoOpenReader(t)
	})

	t.Run("not modified", func(t *testing.T) {
		w := api.get(t, http.MethodGet, path, http.Header{"If-None-Match": {etag}})
		if w.Code != http.StatusNotModified || w.Body.Len() != 0 {
			t.Errorf("status = %d, body length = %d, want 304 without body", w.Code, w.Body.Len())
		}
		api.wantNoOpenReader(t)
	})
}

// A logo has no campaign and no task: the headers are absent, not empty.
func TestFileContentWithoutLabels(t *testing.T) {
	api := newTestAPI(t)
	logo := api.upload(t, url.Values{"companyId": {companyA}, "kind": {"logo"}}, "image/png", pngImage)

	w := api.get(t, http.MethodGet, contentPath(logo.FileID, companyA), nil)

	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("status = %d, Content-Type = %q", w.Code, w.Header().Get("Content-Type"))
	}
	for _, name := range []string{HeaderCampaignID, HeaderTaskID} {
		if _, ok := w.Header()[name]; ok {
			t.Errorf("%s is present for a logo", name)
		}
	}
}

func TestFileContentStorageUnavailable(t *testing.T) {
	api := newTestAPI(t)
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	api.objects.SetUnavailable(true)

	w := api.get(t, http.MethodGet, contentPath(stored.FileID, companyA), nil)

	wantError(t, w, http.StatusServiceUnavailable, domain.CodeServiceUnavailable)
	if w.Header().Get("Retry-After") != "5" {
		t.Errorf("Retry-After = %q", w.Header().Get("Retry-After"))
	}

	// The metadata does not need the object storage.
	if w := api.get(t, http.MethodGet, referencePath(stored.FileID, companyA), nil); w.Code != http.StatusOK {
		t.Errorf("reference with the storage down: status = %d, want 200", w.Code)
	}
}

// The row is AVAILABLE but the bytes are gone: 404 for the caller, an error for us.
func TestFileContentMissingObject(t *testing.T) {
	api := newTestAPI(t)
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	if err := api.objects.Remove(context.Background(), domain.ObjectKey(companyA, domain.KindAsset, stored.FileID)); err != nil {
		t.Fatal(err)
	}

	w := api.get(t, http.MethodGet, contentPath(stored.FileID, companyA), nil)

	wantError(t, w, http.StatusNotFound, domain.CodeNotFound)
	if !strings.Contains(api.logs.String(), `"event":"missing_object"`) {
		t.Error("the missing object is not logged")
	}
}

// The storage fails after the answer has started: the transfer is cut short of
// Content-Length, net/http closes the connection, and the break is logged. The
// client must see an error, never a short body that looks complete.
func TestServeContentBrokenTransfer(t *testing.T) {
	var logs bytes.Buffer
	logger := newTestLogger(&logs)
	a := &api{opts: Options{Logger: logger}}
	data := bytes.Repeat([]byte("x"), 64<<10)
	availableAt := time.Date(2026, 12, 2, 10, 15, 0, 0, time.UTC)
	f := domain.File{
		ID: domain.NewFileID(), CompanyID: companyA, ContentType: domain.TypeMarkdown,
		SHA256: sha256Hex(data), AvailableAt: &availableAt,
	}
	srv := httptest.NewServer(withMiddlewares(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := &brokenBody{Reader: bytes.NewReader(data), failAfter: 10_000}
		a.serveContent(w, r, files.Content{File: f, Body: body})
	}), logger, nil))

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	got, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	srv.Close() // waits for the handler: the logs are complete

	if resp.ContentLength != int64(len(data)) {
		t.Fatalf("Content-Length = %d, want %d", resp.ContentLength, len(data))
	}
	if readErr == nil || len(got) >= len(data) {
		t.Errorf("client read %d bytes without error, want a broken transfer", len(got))
	}
	if !strings.Contains(logs.String(), `"event":"download_broken"`) {
		t.Errorf("the broken transfer is not logged:\n%s", logs.String())
	}
}

// brokenBody delivers failAfter bytes, then fails like a storage that went away.
type brokenBody struct {
	*bytes.Reader
	failAfter int64
	read      int64
}

func (b *brokenBody) Read(p []byte) (int, error) {
	left := b.failAfter - b.read
	if left <= 0 {
		return 0, storage.ErrUnavailable
	}
	if int64(len(p)) > left {
		p = p[:left]
	}
	n, err := b.Reader.Read(p)
	b.read += int64(n)
	return n, err
}

func (b *brokenBody) Close() error { return nil }
