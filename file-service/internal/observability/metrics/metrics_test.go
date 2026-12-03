package metrics_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/metrics"
)

func page(t *testing.T, m *metrics.Metrics) string {
	t.Helper()
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	return w.Body.String()
}

func TestMetricsAreExposed(t *testing.T) {
	m := metrics.New(metrics.Build{Version: "v1.2.3", GoVersion: "go1.27.4"})
	m.HTTPRequest("/internal/v1/files", "POST", 201, 120*time.Millisecond)
	m.BytesUploaded("asset", 1834)
	m.BytesDownloaded("package", 4096)
	m.FilesDeleted("RETENTION", 3)
	m.StorageError("put")
	m.SecurityEvent(metrics.SecurityInvalidToken)
	m.JanitorRun(metrics.JanitorPartial)

	got := page(t, m)
	for _, want := range []string{
		`fs_build_info{goversion="go1.27.4",version="v1.2.3"} 1`,
		`fs_http_requests_total{method="POST",route="/internal/v1/files",status="201"} 1`,
		`fs_http_request_duration_seconds_bucket{route="/internal/v1/files",le="0.25"} 1`,
		`fs_bytes_uploaded_total{kind="asset"} 1834`,
		`fs_bytes_downloaded_total{kind="package"} 4096`,
		`fs_files_deleted_total{reason="RETENTION"} 3`,
		`fs_storage_errors_total{op="put"} 1`,
		`fs_security_events_total{type="invalid_token"} 1`,
		`fs_janitor_runs_total{result="partial"} 1`,
		// Present at zero from the start, so an alert can tell "none" from "no data".
		`fs_security_events_total{type="internal_route_forwarded"} 0`,
		`fs_janitor_runs_total{result="error"} 0`,
	} {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("metrics do not contain %q", want)
		}
	}
	// Only our metrics: no Go runtime or process collector on this registry.
	if strings.Contains(got, "go_goroutines") {
		t.Error("the registry exposes the Go runtime collector")
	}
}

// Zero and negative amounts create no series.
func TestMetricsIgnoreEmptyAmounts(t *testing.T) {
	m := metrics.New(metrics.Build{})
	m.BytesUploaded("asset", 0)
	m.BytesDownloaded("asset", -1)
	m.FilesDeleted("RETENTION", 0)

	got := page(t, m)
	for _, absent := range []string{"fs_bytes_uploaded_total{", "fs_bytes_downloaded_total{", "fs_files_deleted_total{"} {
		if strings.Contains(got, absent) {
			t.Errorf("metrics contain a %s series for an empty amount", absent)
		}
	}
}

// Components record without checking that metrics are configured.
func TestNilMetricsRecordNothing(t *testing.T) {
	var m *metrics.Metrics
	m.HTTPRequest("/health/live", "GET", 200, time.Millisecond)
	m.BytesUploaded("asset", 1)
	m.BytesDownloaded("asset", 1)
	m.FilesDeleted("RETENTION", 1)
	m.StorageError("put")
	m.SecurityEvent(metrics.SecurityInvalidToken)
	m.JanitorRun(metrics.JanitorOK)
}

// A client cannot create series by inventing HTTP methods.
func TestUnknownMethodsShareOneSeries(t *testing.T) {
	m := metrics.New(metrics.Build{})
	for _, method := range []string{"AAAA1", "AAAA2", "PROPFIND", "get"} {
		m.HTTPRequest("unmatched", method, 405, time.Millisecond)
	}
	m.HTTPRequest("unmatched", "DELETE", 405, time.Millisecond)

	got := page(t, m)
	for _, want := range []string{
		`fs_http_requests_total{method="other",route="unmatched",status="405"} 4`,
		`fs_http_requests_total{method="DELETE",route="unmatched",status="405"} 1`,
	} {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("metrics do not contain %q", want)
		}
	}
	if strings.Contains(got, "AAAA") || strings.Contains(got, "PROPFIND") {
		t.Error("an unknown method became a label value")
	}
}
