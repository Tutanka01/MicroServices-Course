package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestStoreFileCreated(t *testing.T) {
	api := newTestAPI(t)
	q := assetQuery("1")
	q.Set("filename", "../../drafts/post.md")
	r := uploadRequest(t, q, "text/markdown; charset=utf-8", markdownDoc)
	r.Header.Set(HeaderCorrelationID, "c0a8-41f2-job_789")

	w := api.do(r)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body: %s", w.Code, w.Body)
	}
	if got := w.Header().Get(HeaderCorrelationID); got != "c0a8-41f2-job_789" {
		t.Errorf("X-Correlation-ID = %q", got)
	}
	got := decodeJSON[storedFile](t, w)
	want := storedFile{
		FileID: got.FileID, CompanyID: companyA, Kind: domain.KindAsset, ContentType: domain.TypeMarkdown,
		SizeBytes: int64(len(markdownDoc)), SHA256: sha256Hex(markdownDoc), CreatedAt: "2026-12-02T10:15:00Z",
	}
	if got != want {
		t.Errorf("body = %+v\nwant   %+v", got, want)
	}
	if !domain.ValidFileID(got.FileID) {
		t.Errorf("fileId = %q", got.FileID)
	}

	// The file is AVAILABLE, with its labels and a sanitised name.
	f, err := api.store.Get(context.Background(), companyA, got.FileID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if f.Labels != (domain.Labels{CampaignID: campaign, TaskID: taskPost, Run: 1}) || f.Filename != "post.md" || f.UploadedBy != "" {
		t.Errorf("stored file = %+v", f)
	}
	// The bytes are under the key of the company, never under a client name.
	key := domain.ObjectKey(companyA, domain.KindAsset, got.FileID)
	if data, ok := api.objects.Bytes(key); !ok || !bytes.Equal(data, markdownDoc) {
		t.Errorf("object %s: found=%v, content differs=%v", key, ok, !bytes.Equal(data, markdownDoc))
	}
	if keys := api.objects.Keys(); len(keys) != 1 {
		t.Errorf("objects = %v, want exactly one", keys)
	}
}

func TestStoreFileKinds(t *testing.T) {
	tests := []struct {
		name        string
		query       url.Values
		contentType string
		body        []byte
		wantType    string
	}{
		{"brief", url.Values{"companyId": {companyA}, "kind": {"brief"}, "campaignId": {campaign}},
			"text/plain", []byte("Our brief."), domain.TypeText},
		{"package", url.Values{"companyId": {companyA}, "kind": {"package"}, "campaignId": {campaign}, "taskId": {"task_pkg"}, "run": {"2"}},
			"application/x-zip-compressed", zipArchive, domain.TypeZIP},
		{"logo", url.Values{"companyId": {companyA}, "kind": {"logo"}},
			"image/png", pngImage, domain.TypePNG},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newTestAPI(t)
			got := api.upload(t, tt.query, tt.contentType, tt.body)
			if got.ContentType != tt.wantType || string(got.Kind) != tt.name {
				t.Errorf("stored as kind %q, type %q", got.Kind, got.ContentType)
			}
		})
	}
}

// The same (companyId, taskId, run, kind) again returns the first file (D6).
func TestStoreFileReplay(t *testing.T) {
	api := newTestAPI(t)
	first := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)

	api.clock.Advance(time.Minute)
	other := []byte("# Another text\n\nThe LLM never writes the same thing twice.\n")
	w := api.do(uploadRequest(t, assetQuery("1"), "text/markdown", other))

	if w.Code != http.StatusOK {
		t.Fatalf("replay: status = %d, want 200; body: %s", w.Code, w.Body)
	}
	if got := decodeJSON[storedFile](t, w); got != first {
		t.Errorf("replay = %+v\nwant the first file %+v", got, first)
	}
	if keys := api.objects.Keys(); len(keys) != 1 {
		t.Fatalf("objects = %v, want one", keys)
	}
	if data, _ := api.objects.Bytes(api.objects.Keys()[0]); !bytes.Equal(data, markdownDoc) {
		t.Error("the replay overwrote the first content")
	}

	// Another run of the task is another file.
	second := api.upload(t, assetQuery("2"), "text/markdown", other)
	if second.FileID == first.FileID {
		t.Error("run 2 got the file of run 1")
	}
}

// A replay does not read its body: a wrong body or checksum changes nothing.
func TestStoreFileReplayIgnoresBody(t *testing.T) {
	api := newTestAPI(t)
	first := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)

	r := uploadRequest(t, assetQuery("1"), "text/markdown", []byte("x"))
	r.Header.Set(HeaderContentSHA256, strings.Repeat("0", 64))
	body := &countingReader{r: r.Body}
	r.Body = body
	w := api.do(r)

	if w.Code != http.StatusOK || decodeJSON[storedFile](t, w).FileID != first.FileID {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
	if body.n != 0 {
		t.Errorf("the replay read %d bytes of its body", body.n)
	}
}

type countingReader struct {
	r io.ReadCloser
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func (c *countingReader) Close() error { return c.r.Close() }

// Files without a task (briefs, logos) are never deduplicated.
func TestStoreFileWithoutTaskIsNotDeduplicated(t *testing.T) {
	api := newTestAPI(t)
	q := url.Values{"companyId": {companyA}, "kind": {"brief"}, "campaignId": {campaign}}

	a := api.upload(t, q, "text/plain", []byte("Our brief."))
	b := api.upload(t, q, "text/plain", []byte("Our brief."))

	if a.FileID == b.FileID {
		t.Error("two brief uploads share one file")
	}
}

// The key is per company: the same task ID in another company is another file.
func TestStoreFileKeyIsPerCompany(t *testing.T) {
	api := newTestAPI(t)
	a := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	q := assetQuery("1")
	q.Set("companyId", companyB)

	b := api.upload(t, q, "text/markdown", markdownDoc)

	if b.FileID == a.FileID || b.CompanyID != companyB {
		t.Errorf("company B got %+v", b)
	}
	if _, err := api.store.Get(context.Background(), companyB, a.FileID); err == nil {
		t.Error("company B can read the file of company A")
	}
}

func TestStoreFileUploadInProgress(t *testing.T) {
	api := newTestAPI(t)
	pending := api.pendingAsset(t, api.clock.Now())
	api.clock.Advance(testPendingTimeout) // exactly the timeout: not stale yet

	w := api.do(uploadRequest(t, assetQuery("1"), "text/markdown", markdownDoc))

	wantError(t, w, http.StatusConflict, domain.CodeConflict)
	if len(api.objects.Keys()) != 0 {
		t.Errorf("objects = %v, want none", api.objects.Keys())
	}
	live, found, err := api.store.FindLiveByTaskKey(context.Background(), companyA, taskPost, 1, domain.KindAsset)
	if err != nil || !found || live.ID != pending.ID || live.Status != domain.StatusPending {
		t.Errorf("the running upload was disturbed: %+v found=%v err=%v", live, found, err)
	}
}

// A PENDING row older than the pending timeout belongs to a crashed upload.
func TestStoreFileTakesOverStaleUpload(t *testing.T) {
	api := newTestAPI(t)
	stale := api.pendingAsset(t, api.clock.Now())
	api.clock.Advance(testPendingTimeout + time.Second)

	got := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)

	if got.FileID == stale.ID {
		t.Fatal("the new attempt reused the ID of the stale one")
	}
	if _, err := api.store.Get(context.Background(), companyA, got.FileID); err != nil {
		t.Errorf("new file not available: %v", err)
	}
	// The stale row is left to the janitor, which removes its object if any.
	deleting, err := api.store.ListDeleting(context.Background(), api.clock.Now().Add(time.Second), 10)
	if err != nil || len(deleting) != 1 || deleting[0].ID != stale.ID || deleting[0].DeleteReason != domain.ReasonAbandoned {
		t.Errorf("deleting = %+v, err = %v, want the stale attempt as ABANDONED", deleting, err)
	}
	if !strings.Contains(api.logs.String(), `"event":"upload_taken_over"`) {
		t.Error("the takeover is not logged")
	}
}

func TestStoreFileRejected(t *testing.T) {
	set := func(key, value string) func(url.Values) { return func(q url.Values) { q.Set(key, value) } }
	del := func(key string) func(url.Values) { return func(q url.Values) { q.Del(key) } }
	type request struct {
		query       func(url.Values)
		contentType string
		body        []byte
		header      http.Header
		length      *int64 // overrides Content-Length
	}
	length := func(n int64) *int64 { return &n }
	md := "text/markdown"

	tests := []struct {
		name   string
		req    request
		status int
		code   domain.Code
	}{
		{"missing companyId", request{query: del("companyId"), contentType: md}, 400, domain.CodeValidation},
		{"malformed companyId", request{query: set("companyId", "../other"), contentType: md}, 400, domain.CodeValidation},
		{"missing kind", request{query: del("kind"), contentType: md}, 400, domain.CodeValidation},
		{"unknown kind", request{query: set("kind", "video"), contentType: md}, 400, domain.CodeValidation},
		{"asset without taskId", request{query: del("taskId"), contentType: md}, 400, domain.CodeValidation},
		{"asset without run", request{query: del("run"), contentType: md}, 400, domain.CodeValidation},
		{"asset without campaignId", request{query: del("campaignId"), contentType: md}, 400, domain.CodeValidation},
		{"run zero", request{query: set("run", "0"), contentType: md}, 400, domain.CodeValidation},
		{"run not a number", request{query: set("run", "one"), contentType: md}, 400, domain.CodeValidation},
		{"malformed taskId", request{query: set("taskId", "task 1"), contentType: md}, 400, domain.CodeValidation},
		{"logo with a task", request{query: set("kind", "logo"), contentType: "image/png", body: pngImage}, 400, domain.CodeValidation},
		{"missing Content-Type", request{}, 400, domain.CodeValidation},
		{"malformed Content-Type", request{contentType: "text/"}, 400, domain.CodeValidation},
		{"malformed checksum header", request{contentType: md, header: http.Header{HeaderContentSHA256: {"abc"}}}, 400, domain.CodeValidation},
		{"empty file", request{contentType: md, body: []byte{}}, 400, domain.CodeValidation},
		{"body shorter than Content-Length", request{contentType: md, length: length(int64(len(markdownDoc)) + 10)}, 400, domain.CodeValidation},
		{"checksum mismatch", request{contentType: md, header: http.Header{HeaderContentSHA256: {strings.Repeat("0", 64)}}}, 400, domain.CodeChecksumMismatch},
		{"no Content-Length", request{contentType: md, length: length(-1)}, 411, domain.CodeLengthRequired},
		{"Content-Length over the limit", request{contentType: md, length: length(domain.DefaultMaxAssetBytes + 1)}, 413, domain.CodeFileTooLarge},
		{"type not allowed for the kind", request{contentType: "application/pdf", body: []byte("%PDF-1.7")}, 415, domain.CodeUnsupportedType},
		{"unknown type", request{contentType: "image/svg+xml", body: []byte("<svg/>")}, 415, domain.CodeUnsupportedType},
		{"content is not the declared type", request{contentType: "image/png", body: markdownDoc}, 415, domain.CodeUnsupportedType},
		{"binary sent as text", request{contentType: md, body: []byte("MZ\x00\x00binary")}, 415, domain.CodeUnsupportedType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newTestAPI(t)
			q := assetQuery("1")
			if tt.req.query != nil {
				tt.req.query(q)
			}
			body := tt.req.body
			if body == nil {
				body = markdownDoc
			}
			r := uploadRequest(t, q, tt.req.contentType, body)
			for k, v := range tt.req.header {
				r.Header[http.CanonicalHeaderKey(k)] = v
			}
			if tt.req.length != nil {
				r.ContentLength = *tt.req.length
			}

			w := api.do(r)

			wantError(t, w, tt.status, tt.code)
			api.wantNothingStored(t)
			if deleting, err := api.store.ListDeleting(context.Background(), api.clock.Now().Add(time.Hour), 10); err != nil || len(deleting) != 0 {
				t.Errorf("rows left behind: %+v, err = %v", deleting, err)
			}
		})
	}
}

// After a refused upload, the same key can be sent again at once.
func TestStoreFileRetryAfterChecksumMismatch(t *testing.T) {
	api := newTestAPI(t)
	bad := uploadRequest(t, assetQuery("1"), "text/markdown", markdownDoc)
	bad.Header.Set(HeaderContentSHA256, sha256Hex([]byte("something else")))
	wantError(t, api.do(bad), http.StatusBadRequest, domain.CodeChecksumMismatch)

	good := uploadRequest(t, assetQuery("1"), "text/markdown", markdownDoc)
	good.Header.Set(HeaderContentSHA256, strings.ToUpper(sha256Hex(markdownDoc))) // case-insensitive
	w := api.do(good)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body: %s", w.Code, w.Body)
	}
	if got := decodeJSON[storedFile](t, w); got.SHA256 != sha256Hex(markdownDoc) {
		t.Errorf("sha256 = %q, want lowercase hex of the content", got.SHA256)
	}
}

// MinIO fails once: 503, nothing left, and the retry of the caller succeeds.
func TestStoreFileStorageFailure(t *testing.T) {
	api := newTestAPI(t)
	api.objects.FailNext(storage.OpPut, nil)

	w := api.do(uploadRequest(t, assetQuery("1"), "text/markdown", markdownDoc))

	wantError(t, w, http.StatusServiceUnavailable, domain.CodeServiceUnavailable)
	if w.Header().Get("Retry-After") != "5" {
		t.Errorf("Retry-After = %q, want 5", w.Header().Get("Retry-After"))
	}
	if body := w.Body.String(); strings.Contains(body, "storage") || strings.Contains(body, "companies/") {
		t.Errorf("the answer reveals internals: %s", body)
	}
	api.wantNothingStored(t)

	api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
}

// MinIO is down for good: the object cannot be removed either. The row must
// not block the key (409) until the pending timeout: it is abandoned at once.
func TestStoreFileStorageDown(t *testing.T) {
	api := newTestAPI(t)
	api.objects.SetUnavailable(true)

	w := api.do(uploadRequest(t, assetQuery("1"), "text/markdown", markdownDoc))

	wantError(t, w, http.StatusServiceUnavailable, domain.CodeServiceUnavailable)
	api.wantNothingStored(t)
	deleting, err := api.store.ListDeleting(context.Background(), api.clock.Now().Add(time.Second), 10)
	if err != nil || len(deleting) != 1 || deleting[0].DeleteReason != domain.ReasonAbandoned {
		t.Errorf("deleting = %+v, err = %v, want the failed attempt as ABANDONED", deleting, err)
	}

	api.objects.SetUnavailable(false)
	api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
}

// Twenty replicas receive the same task at once: one file, one object.
func TestStoreFileConcurrentSameKey(t *testing.T) {
	api := newTestAPI(t)
	const n = 20
	responses := make([]*httptest.ResponseRecorder, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			responses[i] = api.do(uploadRequest(t, assetQuery("1"), "text/markdown", markdownDoc))
		})
	}
	wg.Wait()

	created, fileIDs := 0, map[string]bool{}
	for i, w := range responses {
		switch w.Code {
		case http.StatusCreated:
			created++
			fileIDs[decodeJSON[storedFile](t, w).FileID] = true
		case http.StatusOK:
			fileIDs[decodeJSON[storedFile](t, w).FileID] = true
		case http.StatusConflict: // lost the race while the winner was uploading
		default:
			t.Errorf("request %d: status %d, body %s", i, w.Code, w.Body)
		}
	}
	if created != 1 || len(fileIDs) != 1 {
		t.Errorf("created = %d, distinct fileIds = %d, want 1 and 1", created, len(fileIDs))
	}
	if keys := api.objects.Keys(); len(keys) != 1 {
		t.Errorf("objects = %v, want exactly one", keys)
	}
}

// A request that came through Traefik never reaches an internal route (D12).
func TestInternalRouteRefusesForwardedRequests(t *testing.T) {
	for _, header := range []string{"X-Forwarded-For", "X-Forwarded-Host"} {
		t.Run(header, func(t *testing.T) {
			api := newTestAPI(t)
			r := uploadRequest(t, assetQuery("1"), "text/markdown", markdownDoc)
			r.Header.Set(header, "203.0.113.7")

			w := api.do(r)

			wantError(t, w, http.StatusNotFound, domain.CodeNotFound)
			api.wantNothingStored(t)
			if !strings.Contains(api.logs.String(), `"event":"internal_route_forwarded"`) {
				t.Error("the refused request is not logged")
			}
		})
	}
}

// The client left before the answer: nothing is stored and it is not a 500.
func TestStoreFileCancelledByClient(t *testing.T) {
	api := newTestAPI(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := uploadRequest(t, assetQuery("1"), "text/markdown", markdownDoc).WithContext(ctx)

	w := api.do(r)

	if w.Code != statusClientClosedRequest {
		t.Errorf("status = %d, want %d", w.Code, statusClientClosedRequest)
	}
	api.wantNothingStored(t)
	if line := accessLine(t, api.logs); line["level"] != "INFO" {
		t.Errorf("access log level = %v, want INFO", line["level"])
	}
}

// The logs name the file by its identifiers and never show the query string
// (it carries the client file name) or the content.
func TestStoreFileLogs(t *testing.T) {
	api := newTestAPI(t)
	q := assetQuery("1")
	q.Set("filename", "secret-launch-plan.md")

	stored := api.upload(t, q, "text/markdown", markdownDoc)

	logs := api.logs.String()
	for _, leak := range []string{"secret-launch-plan", "Launch post", "companies/"} {
		if strings.Contains(logs, leak) {
			t.Errorf("logs contain %q:\n%s", leak, logs)
		}
	}
	var event map[string]any
	for _, l := range logLines(t, api.logs) {
		if l["event"] == "file_stored" {
			event = l
		}
	}
	if event == nil {
		t.Fatalf("no file_stored event:\n%s", logs)
	}
	for key, want := range map[string]any{
		"fileId": stored.FileID, "companyId": companyA, "taskId": taskPost, "kind": "asset",
		"sizeBytes": float64(len(markdownDoc)),
	} {
		if event[key] != want {
			t.Errorf("file_stored %s = %v, want %v", key, event[key], want)
		}
	}
	if event["correlationId"] == "" || event["correlationId"] != accessLine(t, api.logs)["correlationId"] {
		t.Errorf("file_stored and the access log do not share a correlationId")
	}
	if line := accessLine(t, api.logs); line["route"] != "/internal/v1/files" {
		t.Errorf("route = %v", line["route"])
	}
}

// --- Over a real connection: deadlines only exist there ---

// serveTestAPI serves the API on a local port and returns its address.
func serveTestAPI(t *testing.T, api *testAPI) string {
	t.Helper()
	ln := listen(t)
	srv := NewServer("", api.handler, discardLogger)
	ctx, cancel := testContext(t)
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, srv, ln, time.Second) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("Serve() = %v", err)
		}
	})
	return ln.Addr().String()
}

// A client that stalls in the middle of its body is cut at the upload
// deadline, and its attempt is released.
func TestStoreFileStalledClient(t *testing.T) {
	api := newTestAPI(t, func(o *Options) { o.UploadTimeout = 200 * time.Millisecond })
	addr := serveTestAPI(t, api)

	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))

	// Announce 4096 bytes, send 1024, then nothing.
	half := bytes.Repeat([]byte("a"), 1024)
	_, err = fmt.Fprintf(conn, "POST /internal/v1/files?%s HTTP/1.1\r\nHost: file-service\r\n"+
		"Content-Type: text/markdown\r\nContent-Length: 4096\r\n\r\n%s", assetQuery("1").Encode(), half)
	if err != nil {
		t.Fatalf("write: %v", err)
	}

	start := time.Now()
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer to the stalled upload: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("answered after %s, want about the upload timeout", elapsed)
	}
	api.wantNothingStored(t)
}

// A real upload over HTTP, body sent in several writes.
func TestStoreFileOverHTTP(t *testing.T) {
	api := newTestAPI(t)
	addr := serveTestAPI(t, api)
	big := bytes.Repeat([]byte("Brightfield campaign text. "), 40_000) // ~1 MiB

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		"http://"+addr+"/internal/v1/files?"+assetQuery("1").Encode(), iotest(big))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = int64(len(big))
	req.Header.Set("Content-Type", "text/markdown")
	req.Header.Set(HeaderContentSHA256, sha256Hex(big))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 201; body: %s", resp.StatusCode, body)
	}
	keys := api.objects.Keys()
	if len(keys) != 1 {
		t.Fatalf("objects = %v", keys)
	}
	if data, _ := api.objects.Bytes(keys[0]); !bytes.Equal(data, big) {
		t.Error("stored content differs from the upload")
	}
}

// iotest returns a reader that delivers b in small reads, like a slow network.
func iotest(b []byte) io.Reader {
	return &chunkReader{data: b, chunk: 4096}
}

type chunkReader struct {
	data  []byte
	chunk int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := min(len(p), c.chunk, len(c.data))
	copy(p, c.data[:n])
	c.data = c.data[n:]
	return n, nil
}
