package httpapi

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/buildinfo"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/metrics"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
)

func getPath(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return w
}

func TestReady(t *testing.T) {
	ok := ReadyCheck{Name: "sqlite", Check: func(context.Context) error { return nil }}
	down := ReadyCheck{Name: "minio", Check: func(context.Context) error {
		return errors.New("dial tcp 10.0.0.7:9000: connection refused")
	}}

	t.Run("every check passes", func(t *testing.T) {
		h := NewHandler(Options{Logger: discardLogger, Ready: []ReadyCheck{ok, ok}})
		w := getPath(t, h, ReadyPath)
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
			t.Errorf("status = %d, body = %s", w.Code, w.Body)
		}
	})

	t.Run("no check configured", func(t *testing.T) {
		if w := getPath(t, NewHandler(Options{Logger: discardLogger}), ReadyPath); w.Code != http.StatusOK {
			t.Errorf("status = %d, want 200", w.Code)
		}
	})

	// The answer says "unavailable"; only the logs say which dependency and why.
	t.Run("a dependency is down", func(t *testing.T) {
		var logs bytes.Buffer
		h := NewHandler(Options{Logger: newTestLogger(&logs), Ready: []ReadyCheck{ok, down}})

		w := getPath(t, h, ReadyPath)

		wantError(t, w, http.StatusServiceUnavailable, domain.CodeServiceUnavailable)
		if w.Header().Get("Retry-After") != "5" {
			t.Errorf("Retry-After = %q", w.Header().Get("Retry-After"))
		}
		if body := w.Body.String(); strings.Contains(body, "minio") || strings.Contains(body, "10.0.0.7") {
			t.Errorf("the answer names the failing dependency: %s", body)
		}
		if !strings.Contains(logs.String(), "minio: dial tcp") {
			t.Errorf("the logs do not say what failed: %s", logs.String())
		}
	})

	t.Run("shutting down", func(t *testing.T) {
		called := false
		h := NewHandler(Options{
			Logger:   discardLogger,
			Draining: func() bool { return true },
			Ready:    []ReadyCheck{{Name: "sqlite", Check: func(context.Context) error { called = true; return nil }}},
		})
		wantError(t, getPath(t, h, ReadyPath), http.StatusServiceUnavailable, domain.CodeServiceUnavailable)
		if called {
			t.Error("the dependencies were probed while shutting down")
		}
	})

	// A dependency that hangs must not hang the probe: the Docker healthcheck
	// gives it 3 seconds.
	t.Run("a dependency hangs", func(t *testing.T) {
		hang := ReadyCheck{Name: "minio", Check: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}}
		h := NewHandler(Options{Logger: discardLogger, Ready: []ReadyCheck{hang, hang}})
		start := time.Now()

		w := getPath(t, h, ReadyPath)

		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("status = %d, want 503", w.Code)
		}
		if took := time.Since(start); took > ReadyTimeout+time.Second {
			t.Errorf("the probe took %s: the checks must run together within %s", took, ReadyTimeout)
		}
	})

	// Liveness never depends on anything.
	t.Run("live while not ready", func(t *testing.T) {
		h := NewHandler(Options{Logger: discardLogger, Ready: []ReadyCheck{down}, Draining: func() bool { return true }})
		if w := getPath(t, h, LivePath); w.Code != http.StatusOK {
			t.Errorf("live: status = %d, want 200", w.Code)
		}
	})
}

// The readiness of the real service follows its object storage.
func TestReadyFollowsTheStorage(t *testing.T) {
	var api *testAPI
	api = newTestAPI(t, func(o *Options) {
		o.Ready = []ReadyCheck{
			{Name: "sqlite", Check: func(ctx context.Context) error { return api.store.Ping(ctx) }},
			{Name: "minio", Check: func(ctx context.Context) error { return api.objects.Ping(ctx) }},
		}
	})

	if w := getPath(t, api.handler, ReadyPath); w.Code != http.StatusOK {
		t.Fatalf("ready: status = %d, body = %s", w.Code, w.Body)
	}
	api.objects.SetUnavailable(true)
	if w := getPath(t, api.handler, ReadyPath); w.Code != http.StatusServiceUnavailable {
		t.Errorf("storage down: status = %d, want 503", w.Code)
	}
	api.objects.SetUnavailable(false)
	if w := getPath(t, api.handler, ReadyPath); w.Code != http.StatusOK {
		t.Errorf("storage back: status = %d, want 200", w.Code)
	}
}

// scrape returns the metrics page.
func scrape(t *testing.T, h http.Handler) string {
	t.Helper()
	w := getPath(t, h, MetricsPath)
	if w.Code != http.StatusOK {
		t.Fatalf("metrics: status = %d", w.Code)
	}
	return w.Body.String()
}

func wantMetric(t *testing.T, page, line string) {
	t.Helper()
	for l := range strings.SplitSeq(page, "\n") {
		if l == line {
			return
		}
	}
	t.Errorf("metrics do not contain %q", line)
}

func TestMetricsFollowTheRequests(t *testing.T) {
	info := buildinfo.Get()
	m := metrics.New(metrics.Build{Version: info.Version, GoVersion: info.GoVersion})
	api := newTestAPI(t, func(o *Options) { o.Metrics = m })

	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	api.do(uploadRequest(t, assetQuery("1"), "text/markdown", markdownDoc)) // replay: no new bytes
	api.get(t, http.MethodGet, contentPath(stored.FileID, companyA), nil)
	api.get(t, http.MethodGet, api.link(t, stored.FileID), nil)
	api.get(t, http.MethodGet, downloadPath(stored.FileID), nil)                                                           // 401
	api.get(t, http.MethodGet, downloadPath(stored.FileID), bearer(api.userJWT(t, userA, companyA, "platform_admin")))     // 403
	api.get(t, http.MethodGet, downloadPath(stored.FileID), bearer(api.userJWT(t, userB, companyB, "marketing_user")))     // 404
	api.get(t, http.MethodGet, referencePath(stored.FileID, companyA), http.Header{"X-Forwarded-For": {"203.0.113.7"}})    // refused
	api.get(t, http.MethodGet, "/no/such/route/"+stored.FileID, nil)                                                       // unmatched
	api.deleteCount(t, deletePath(url.Values{"companyId": {companyA}, "taskId": {taskPost}, "run": {"1"}}), http.StatusOK) // compensation

	page := scrape(t, api.handler)
	size := "72"
	for _, line := range []string{
		`fs_http_requests_total{method="POST",route="/internal/v1/files",status="201"} 1`,
		`fs_http_requests_total{method="POST",route="/internal/v1/files",status="200"} 1`,
		`fs_http_requests_total{method="GET",route="/api/v1/files/{fileId}/download",status="401"} 1`,
		`fs_http_requests_total{method="GET",route="unmatched",status="404"} 1`,
		`fs_bytes_uploaded_total{kind="asset"} ` + size,
		`fs_bytes_downloaded_total{kind="asset"} 144`, // content + download
		`fs_files_deleted_total{reason="COMPENSATION"} 1`,
		`fs_security_events_total{type="invalid_token"} 1`,
		`fs_security_events_total{type="insufficient_role"} 1`,
		`fs_security_events_total{type="download_not_found"} 1`,
		`fs_security_events_total{type="internal_route_forwarded"} 1`,
		`fs_janitor_runs_total{result="ok"} 0`,
		`fs_build_info{goversion="` + info.GoVersion + `",version="` + info.Version + `"} 1`,
	} {
		wantMetric(t, page, line)
	}
	// Two uploads and one deletion share the route path.
	if !strings.Contains(page, `fs_http_request_duration_seconds_count{route="/internal/v1/files"} 3`) {
		t.Error("request durations are not recorded per route")
	}
	// No identifier may become a label value.
	for _, id := range []string{stored.FileID, companyA, userA, taskPost} {
		if strings.Contains(page, id) {
			t.Errorf("the metrics contain the identifier %q", id)
		}
	}
}

// Without metrics the service works and has no /metrics route.
func TestWithoutMetrics(t *testing.T) {
	api := newTestAPI(t)
	api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	if w := getPath(t, api.handler, MetricsPath); w.Code != http.StatusNotFound {
		t.Errorf("metrics route without metrics: status = %d, want 404", w.Code)
	}
}

// Probes are quiet when they pass and visible when they fail.
func TestProbesAreLoggedAtDebugUnlessTheyFail(t *testing.T) {
	var logs bytes.Buffer
	failing := ReadyCheck{Name: "minio", Check: func(context.Context) error { return storage.ErrUnavailable }}
	h := NewHandler(Options{Logger: newTestLogger(&logs), Ready: []ReadyCheck{failing}})

	getPath(t, h, ReadyPath)

	if line := accessLine(t, &logs); line["level"] != "ERROR" || line["status"] != float64(503) {
		t.Errorf("failed probe logged as %v with status %v", line["level"], line["status"])
	}
}
