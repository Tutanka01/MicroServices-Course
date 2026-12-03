package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/auth"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/files"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/store"
)

// Identifiers of the fixtures.
const (
	companyA = "a7d4e2b1-1c3f-4b5a-8e9d-2f6c0b1a3d45"
	companyB = "b0000000-0000-4000-8000-000000000002"
	campaign = "cmp_123"
	taskPost = "task_789_linkedin_post"
)

// testPendingTimeout is the FS_PENDING_TIMEOUT of the test service.
const testPendingTimeout = 15 * time.Minute

// Token settings of the test service.
const (
	testLinkSecret = "test-download-token-secret-0123456789" // gitleaks:allow
	testLinkTTL    = 15 * time.Minute
	userA          = "3f1c2a9e-7b4d-4e2a-9c1f-5d8e6b7a1c20" // marketing user of companyA
	userB          = "5d8e6b7a-1c20-4e2a-9c1f-3f1c2a9e7b4d" // marketing user of companyB
)

// testAuthKey is the key pair of the fake auth service, generated once per
// test run and never written anywhere.
var testAuthKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// userJWT signs a user token as the auth service does, valid at the time of
// the test clock. mutate, if given, changes its claims.
func (a *testAPI) userJWT(t *testing.T, userID, companyID, role string, mutate ...func(jwt.MapClaims)) string {
	t.Helper()
	now := a.clock.Now()
	claims := jwt.MapClaims{
		"userId": userID, "companyId": companyID, "role": role,
		"iss": auth.UserIssuer, "aud": auth.UserAudience,
		"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(44 * time.Minute).Unix(),
	}
	for _, m := range mutate {
		m(claims)
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = auth.UserKeyID
	signed, err := tok.SignedString(testAuthKey())
	if err != nil {
		t.Fatalf("sign user JWT: %v", err)
	}
	return signed
}

// Sample contents, each matching its content type.
var (
	markdownDoc = []byte("# Launch post\n\nBrightfield helps marketing teams ship campaigns faster.\n")
	pngImage    = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0x00, 0x42}, 64)...)
	zipArchive  = append([]byte("PK\x03\x04"), bytes.Repeat([]byte{0x00, 0x17}, 64)...)
)

// fakeClock is the clock of the test service.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// testAPI is the whole service on a temporary database and the in-memory
// object store: everything but MinIO is real.
type testAPI struct {
	handler http.Handler
	store   *store.Store
	objects *storage.Memory
	clock   *fakeClock
	logs    *bytes.Buffer
}

// newTestAPI builds the service. mutate, if given, adjusts the handler options.
func newTestAPI(t *testing.T, mutate ...func(*Options)) *testAPI {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "file.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	api := &testAPI{
		store:   db,
		objects: storage.NewMemory(),
		clock:   &fakeClock{now: time.Date(2026, 12, 2, 10, 15, 0, 0, time.UTC)},
		logs:    &bytes.Buffer{},
	}
	service, err := files.New(files.Options{
		Repository:     db,
		Objects:        api.objects,
		Limits:         domain.DefaultLimits(),
		PendingTimeout: testPendingTimeout,
		Now:            api.clock.Now,
	})
	if err != nil {
		t.Fatalf("files.New: %v", err)
	}
	users, err := auth.NewUserVerifier(&testAuthKey().PublicKey, api.clock.Now)
	if err != nil {
		t.Fatalf("auth.NewUserVerifier: %v", err)
	}
	links, err := auth.NewLinkTokens([]byte(testLinkSecret), testLinkTTL, api.clock.Now)
	if err != nil {
		t.Fatalf("auth.NewLinkTokens: %v", err)
	}
	opts := Options{Logger: newTestLogger(api.logs), Files: service, Users: users, Links: links}
	for _, m := range mutate {
		m(&opts)
	}
	api.handler = NewHandler(opts)
	return api
}

// do serves one request and returns the recorded response.
func (a *testAPI) do(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	a.handler.ServeHTTP(w, r)
	return w
}

// assetQuery returns the query of an asset upload for (companyA, taskPost, run).
func assetQuery(run string) url.Values {
	return url.Values{
		"companyId":  {companyA},
		"kind":       {"asset"},
		"campaignId": {campaign},
		"taskId":     {taskPost},
		"run":        {run},
	}
}

// uploadRequest builds an internal upload. Content-Length is the body size.
func uploadRequest(t *testing.T, q url.Values, contentType string, body []byte) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/internal/v1/files?"+q.Encode(), bytes.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	return r
}

// upload stores a file through the API and returns its description.
func (a *testAPI) upload(t *testing.T, q url.Values, contentType string, body []byte) storedFile {
	t.Helper()
	w := a.do(uploadRequest(t, q, contentType, body))
	if w.Code != http.StatusCreated {
		t.Fatalf("upload: status = %d, want 201; body: %s", w.Code, w.Body)
	}
	return decodeJSON[storedFile](t, w)
}

func decodeJSON[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("invalid JSON body %q: %v", w.Body, err)
	}
	return v
}

// wantError checks the status and the code of an error envelope.
func wantError(t *testing.T, w *httptest.ResponseRecorder, status int, code domain.Code) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, status, w.Body)
	}
	env := decodeEnvelope(t, w.Body.Bytes())
	if env.Error.Code != code {
		t.Errorf("error code = %q, want %q (message %q)", env.Error.Code, code, env.Error.Message)
	}
	if env.CorrelationID == "" || env.CorrelationID != w.Header().Get(HeaderCorrelationID) {
		t.Errorf("correlationId = %q, header = %q", env.CorrelationID, w.Header().Get(HeaderCorrelationID))
	}
}

// wantNothingStored checks that no object exists and that the asset key of
// (companyA, taskPost, run 1) is free.
func (a *testAPI) wantNothingStored(t *testing.T) {
	t.Helper()
	if keys := a.objects.Keys(); len(keys) != 0 {
		t.Errorf("objects stored: %v, want none", keys)
	}
	_, found, err := a.store.FindLiveByTaskKey(context.Background(), companyA, taskPost, 1, domain.KindAsset)
	if err != nil || found {
		t.Errorf("task key still used: found=%v err=%v", found, err)
	}
}

// pendingAsset inserts the PENDING row of an upload of (companyA, taskPost,
// run 1) started at the given time, as another replica would have.
func (a *testAPI) pendingAsset(t *testing.T, createdAt time.Time) domain.File {
	t.Helper()
	id := domain.NewFileID()
	f, err := a.store.InsertPending(context.Background(), domain.File{
		ID: id, CompanyID: companyA, Kind: domain.KindAsset, Status: domain.StatusPending,
		ObjectKey: domain.ObjectKey(companyA, domain.KindAsset, id), ContentType: domain.TypeMarkdown,
		SizeBytes: int64(len(markdownDoc)),
		Labels:    domain.Labels{CampaignID: campaign, TaskID: taskPost, Run: 1},
		CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatalf("InsertPending: %v", err)
	}
	return f
}
