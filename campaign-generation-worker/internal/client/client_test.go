package client_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/client"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
)

const (
	correlationID = "c0a8-41f2-job_789"
	// secretInBody stands for anything an upstream body may hold: it must
	// never reach the logs or the errors.
	secretInBody = "sk-upstream-secret-0123456789"
)

// testOptions are short timeouts, so that the timeout tests are fast.
func testOptions(obs client.Observer) client.Options {
	return client.Options{
		ConnectTimeout:        time.Second,
		ResponseHeaderTimeout: 300 * time.Millisecond,
		TransferTimeout:       time.Second,
		Observer:              obs,
	}
}

// taskContext returns the context of a task: a logger writing to the
// returned buffer and the correlation ID.
func taskContext(t *testing.T) (context.Context, *syncBuffer) {
	t.Helper()
	buf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := logging.WithLogger(t.Context(), logger)
	return logging.WithCorrelationID(ctx, correlationID), buf
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// recordingObserver records the statuses of the calls.
type recordingObserver struct {
	mu       sync.Mutex
	statuses []int
	deps     []string
}

func (o *recordingObserver) HTTPRequestDone(dependency string, status int, _ time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.deps = append(o.deps, dependency)
	o.statuses = append(o.statuses, status)
}

// requireTaskError checks the code and the retry policy of err, and that its
// text never quotes an upstream body.
func requireTaskError(t *testing.T, err error, code domain.Code, retryable bool) {
	t.Helper()
	require.Error(t, err)
	te, ok := errors.AsType[*domain.TaskError](err)
	require.True(t, ok, "want a *domain.TaskError, got %T: %v", err, err)
	assert.Equal(t, code, te.Code, "error: %v", err)
	assert.Equal(t, retryable, te.Retryable)
	assert.NotContains(t, err.Error(), secretInBody)
}

// checkInternalRequest checks what every internal call must carry.
func checkInternalRequest(t *testing.T, r *http.Request) {
	t.Helper()
	assert.Equal(t, correlationID, r.Header.Get("X-Correlation-ID"))
	assert.Equal(t, "generation-worker", r.Header.Get("User-Agent"))
	for name := range r.Header {
		assert.False(t, strings.HasPrefix(strings.ToLower(name), "x-forwarded"), "header %s must never be sent", name)
	}
	assert.Empty(t, r.Header.Get("Authorization"))
}

// statusServer answers every request with status, an error body holding a
// secret and the given headers.
func statusServer(t *testing.T, status int, header map[string]string) *httptest.Server {
	t.Helper()
	return errorServer(t, status, "X", header)
}

// errorServer answers every request with status and the shared error envelope
// carrying code and a secret message.
func errorServer(t *testing.T, status int, code string, header map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":{"code":"`+code+`","message":"`+secretInBody+`"},"correlationId":"`+correlationID+`"}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// blockingServer never answers until the client gives up.
func blockingServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// The server notices a closed connection only once the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	return srv
}

// closedURL is the URL of a server that no longer listens.
func closedURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	return srv.URL
}

// Every call maps the same failures the same way (step 2.5 note of the
// implementation plan): one table, run against the three clients.
func TestFailuresAreMapped(t *testing.T) {
	type call func(ctx context.Context, baseURL string) error
	calls := map[string]call{
		"guideline": func(ctx context.Context, u string) error {
			c, err := client.NewBestPractices(u, testOptions(nil))
			require.NoError(t, err)
			_, err = c.Guideline(ctx, domain.ChannelLinkedIn, "v2")
			return err
		},
		"profile": func(ctx context.Context, u string) error {
			c, err := client.NewAuthCompany(u, testOptions(nil))
			require.NoError(t, err)
			_, err = c.Profile(ctx, "company_001", "brand_v3")
			return err
		},
		"upload": func(ctx context.Context, u string) error {
			c, err := client.NewFileService(u, testOptions(nil))
			require.NoError(t, err)
			_, err = c.Upload(ctx, markdownUpload("# Title\n"))
			return err
		},
		"download": func(ctx context.Context, u string) error {
			c, err := client.NewFileService(u, testOptions(nil))
			require.NoError(t, err)
			content, err := c.Download(ctx, "file_k3j5mfrggzdfmztwq2lknnwg23", client.Owner{CompanyID: "company_001"}, 1<<10)
			if err == nil {
				_, err = io.ReadAll(content.Body)
				_ = content.Body.Close()
			}
			return err
		},
	}
	tests := []struct {
		name      string
		baseURL   func(t *testing.T) string
		code      domain.Code
		retryable bool
		// retryAfter is the expected TaskError.RetryAfter.
		retryAfter time.Duration
		// skip lists the calls the case does not apply to.
		skip []string
	}{
		{name: "500", baseURL: srvURL(http.StatusInternalServerError, nil), code: domain.CodeDependencyUnavailable, retryable: true},
		{name: "502", baseURL: srvURL(http.StatusBadGateway, nil), code: domain.CodeDependencyUnavailable, retryable: true},
		{
			name: "503 with Retry-After", baseURL: srvURL(http.StatusServiceUnavailable, map[string]string{"Retry-After": "5"}),
			code: domain.CodeDependencyUnavailable, retryable: true, retryAfter: 5 * time.Second,
		},
		{name: "429", baseURL: srvURL(http.StatusTooManyRequests, nil), code: domain.CodeDependencyUnavailable, retryable: true},
		{name: "413", baseURL: srvURL(http.StatusRequestEntityTooLarge, nil), code: domain.CodeInputTooLarge},
		{name: "400 is not retried", baseURL: srvURL(http.StatusBadRequest, nil), code: domain.CodeInternalError},
		{name: "405 is not retried", baseURL: srvURL(http.StatusMethodNotAllowed, nil), code: domain.CodeInternalError},
		{name: "404 means not found", baseURL: srvURL(http.StatusNotFound, nil), code: domain.CodeInputNotFound, skip: []string{"upload"}},
		{
			name: "404 on upload means misrouted", baseURL: srvURL(http.StatusNotFound, nil),
			code: domain.CodeDependencyUnavailable, retryable: true, skip: []string{"guideline", "profile", "download"},
		},
		{
			name: "409 on upload: same key in progress elsewhere", baseURL: srvURL(http.StatusConflict, nil),
			code: domain.CodeDependencyUnavailable, retryable: true, skip: []string{"guideline", "profile", "download"},
		},
		{
			name: "400 CHECKSUM_MISMATCH on upload: body damaged on the way, sent again", baseURL: srvCodeURL(http.StatusBadRequest, "CHECKSUM_MISMATCH"),
			code: domain.CodeDependencyUnavailable, retryable: true, skip: []string{"guideline", "profile", "download"},
		},
		{
			name: "400 CHECKSUM_MISMATCH elsewhere is not retried", baseURL: srvCodeURL(http.StatusBadRequest, "CHECKSUM_MISMATCH"),
			code: domain.CodeInternalError, skip: []string{"upload"},
		},
		{name: "400 VALIDATION_ERROR is not retried", baseURL: srvCodeURL(http.StatusBadRequest, "VALIDATION_ERROR"), code: domain.CodeInternalError},
		{name: "timeout", baseURL: func(t *testing.T) string { return blockingServer(t).URL }, code: domain.CodeDependencyUnavailable, retryable: true},
		{name: "connection refused", baseURL: closedURL, code: domain.CodeDependencyUnavailable, retryable: true},
	}
	for _, tt := range tests {
		for name, call := range calls {
			if slices.Contains(tt.skip, name) {
				continue
			}
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				ctx, logs := taskContext(t)
				err := call(ctx, tt.baseURL(t))
				requireTaskError(t, err, tt.code, tt.retryable)
				te, _ := errors.AsType[*domain.TaskError](err)
				assert.Equal(t, tt.retryAfter, te.RetryAfter)
				assert.Contains(t, logs.String(), `"msg":"internal call failed"`)
				assert.NotContains(t, logs.String(), secretInBody, "bodies are never logged")
				assert.NotContains(t, logs.String(), "company_001", "query strings are never logged by the client")
			})
		}
	}
}

func srvURL(status int, header map[string]string) func(t *testing.T) string {
	return func(t *testing.T) string { return statusServer(t, status, header).URL }
}

func srvCodeURL(status int, code string) func(t *testing.T) string {
	return func(t *testing.T) string { return errorServer(t, status, code, nil).URL }
}

// A redirect is never followed: the target is not called.
func TestRedirectIsNotFollowed(t *testing.T) {
	var targetHit bool
	mux := http.NewServeMux()
	mux.HandleFunc("/elsewhere", func(http.ResponseWriter, *http.Request) { targetHit = true })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c, err := client.NewBestPractices(srv.URL, testOptions(nil))
	require.NoError(t, err)
	ctx, _ := taskContext(t)
	_, err = c.Guideline(ctx, domain.ChannelLinkedIn, "v2")
	requireTaskError(t, err, domain.CodeInternalError, false)
	assert.False(t, targetHit)
}

// A cancelled task context (shutdown) is not a task failure: the error wraps
// context.Canceled so that the task is requeued.
func TestCancelledContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	c, err := client.NewAuthCompany(srv.URL, client.Options{ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)

	taskCtx, _ := taskContext(t)
	ctx, cancel := context.WithCancel(taskCtx)
	go cancel()
	_, err = c.Profile(ctx, "company_001", "brand_v3")
	require.ErrorIs(t, err, context.Canceled)
	_, isTaskError := errors.AsType[*domain.TaskError](err)
	assert.False(t, isTaskError)
}

func TestInvalidBaseURL(t *testing.T) {
	for _, raw := range []string{"", "file-service:8080", "ftp://file-service", "http://user:pass@file-service", "http://file-service?x=1"} {
		_, err := client.NewFileService(raw, client.Options{})
		assert.Error(t, err, raw)
		if err != nil {
			assert.NotContains(t, err.Error(), "pass", "the URL is never echoed")
		}
	}
}

func TestObserverAndBasePath(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		http.NotFound(w, r)
	}))
	defer srv.Close()
	obs := &recordingObserver{}
	c, err := client.NewBestPractices(srv.URL+"/prefix/", testOptions(obs))
	require.NoError(t, err)
	ctx, _ := taskContext(t)
	_, err = c.Guideline(ctx, domain.ChannelWeb, "v1")
	requireTaskError(t, err, domain.CodeInputNotFound, false)

	assert.Equal(t, "/prefix/internal/v1/guidelines/WEB", path)
	assert.Equal(t, []string{client.DependencyBestPractices}, obs.deps)
	assert.Equal(t, []int{http.StatusNotFound}, obs.statuses)
}
