package metrics_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/metrics"
)

// scrape returns the body of GET /metrics.
func scrape(t *testing.T, m *metrics.Metrics) string {
	t.Helper()
	srv := httptest.NewServer(m.Handler())
	defer srv.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(body)
}

func TestMetricsExposed(t *testing.T) {
	m := metrics.New(metrics.Build{Version: "v1.2.3", GoVersion: "go1.27.4"}, func() bool { return true })

	text := domain.TaskTypeText
	m.HandlerStarted(text)
	m.HandlerStarted(domain.TaskTypePackaging)
	m.HandlerFinished(text, 1500*time.Millisecond)
	m.DeliveryDone(text, "succeeded", "")
	m.DeliveryDone(text, "failed", domain.CodeInvalidMessage)
	m.DeliveryDone(text, "failed", domain.CodeInvalidMessage)

	body := scrape(t, m)
	for _, want := range []string{
		`gw_build_info{go_version="go1.27.4",version="v1.2.3"} 1`,
		`gw_amqp_connected 1`,
		`gw_tasks_total{error_code="",status="succeeded",task_type="TEXT_GENERATION"} 1`,
		`gw_tasks_total{error_code="INVALID_MESSAGE",status="failed",task_type="TEXT_GENERATION"} 2`,
		`gw_task_duration_seconds_bucket{task_type="TEXT_GENERATION",le="1"} 0`,
		`gw_task_duration_seconds_bucket{task_type="TEXT_GENERATION",le="2"} 1`,
		`gw_task_duration_seconds_bucket{task_type="TEXT_GENERATION",le="300"} 1`,
		`gw_task_duration_seconds_count{task_type="TEXT_GENERATION"} 1`,
		`gw_task_duration_seconds_count{task_type="PACKAGING"} 0`,
		`gw_tasks_in_flight{task_type="TEXT_GENERATION"} 0`,
		`gw_tasks_in_flight{task_type="PACKAGING"} 1`,
	} {
		assert.Contains(t, body, want)
	}
	for _, forbidden := range []string{"companyId", "company_id", "taskId", "task_id"} {
		assert.NotContains(t, body, forbidden, "no unbounded label")
	}
}

func TestDurationBuckets(t *testing.T) {
	assert.Equal(t, []float64{0.25, 0.5, 1, 2, 3, 5, 10, 20, 30, 60, 90, 120, 180, 300}, metrics.DurationBuckets)
}

func TestAMQPConnectedFollowsTheConnection(t *testing.T) {
	var connected atomic.Bool
	m := metrics.New(metrics.Build{}, connected.Load)

	assert.Contains(t, scrape(t, m), "gw_amqp_connected 0")
	assert.Contains(t, scrape(t, m), "gw_amqp_reconnects_total 0")
	m.AMQPReconnected()
	assert.Contains(t, scrape(t, m), "gw_amqp_reconnects_total 1")
	connected.Store(true)
	assert.Contains(t, scrape(t, m), "gw_amqp_connected 1")
	connected.Store(false)
	assert.Contains(t, scrape(t, m), "gw_amqp_connected 0")
}

func TestInFlightReturnsToZero(t *testing.T) {
	m := metrics.New(metrics.Build{}, nil)
	const n = 50
	done := make(chan struct{})
	for range n {
		go func() {
			m.HandlerStarted(domain.TaskTypeText)
			m.HandlerFinished(domain.TaskTypeText, time.Millisecond)
			done <- struct{}{}
		}()
	}
	for range n {
		<-done
	}

	body := scrape(t, m)
	assert.Contains(t, body, `gw_tasks_in_flight{task_type="TEXT_GENERATION"} 0`)
	assert.Contains(t, body, `gw_task_duration_seconds_count{task_type="TEXT_GENERATION"} 50`)
}

func TestUnknownTaskTypeIsBounded(t *testing.T) {
	m := metrics.New(metrics.Build{}, nil)
	m.DeliveryDone("attacker-chosen-value", "dead_lettered", domain.CodeInvalidMessage)
	m.DeliveryDone("", "dead_lettered", domain.CodeInvalidMessage)

	body := scrape(t, m)
	assert.Contains(t, body, `gw_tasks_total{error_code="INVALID_MESSAGE",status="dead_lettered",task_type="unknown"} 2`)
	assert.NotContains(t, body, "attacker-chosen-value")
}

func TestOwnRegistry(t *testing.T) {
	// Two instances must not collide (no global registry).
	a := metrics.New(metrics.Build{}, nil)
	b := metrics.New(metrics.Build{}, nil)
	a.DeliveryDone(domain.TaskTypeText, "succeeded", "")

	n, err := testutil.GatherAndCount(b.Registry(), "gw_tasks_total")
	require.NoError(t, err)
	assert.Zero(t, n)
	n, err = testutil.GatherAndCount(a.Registry(), "gw_tasks_total")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.True(t, strings.HasPrefix(scrape(t, a), "# HELP"))
}

func TestHTTPClientMetrics(t *testing.T) {
	m := metrics.New(metrics.Build{}, nil)
	m.HTTPRequestDone("file-service", 201, 30*time.Millisecond)
	m.HTTPRequestDone("file-service", 200, 30*time.Millisecond)
	m.HTTPRequestDone("auth-company", 404, time.Millisecond)
	m.HTTPRequestDone("best-practices", 503, time.Millisecond)
	m.HTTPRequestDone("best-practices", 0, 5*time.Second) // no answer

	body := scrape(t, m)
	for _, want := range []string{
		`gw_http_client_requests_total{code_class="2xx",dependency="file-service"} 2`,
		`gw_http_client_requests_total{code_class="4xx",dependency="auth-company"} 1`,
		`gw_http_client_requests_total{code_class="5xx",dependency="best-practices"} 1`,
		`gw_http_client_requests_total{code_class="error",dependency="best-practices"} 1`,
		`gw_http_client_duration_seconds_bucket{dependency="file-service",le="0.05"} 2`,
		`gw_http_client_duration_seconds_count{dependency="best-practices"} 2`,
	} {
		assert.Contains(t, body, want)
	}
}

func TestAttemptsAndPublishFailures(t *testing.T) {
	m := metrics.New(metrics.Build{}, nil)
	assert.Contains(t, scrape(t, m), `gw_publish_failures_total{kind="retry"} 0`, "exported from the start")

	m.TaskEnded(domain.TaskTypeText, 1)
	m.TaskEnded(domain.TaskTypeText, 4)
	m.PublishFailed("result")
	m.PublishFailed("result")
	m.PublishFailed("started")
	m.PublishFailed("attacker-chosen-value")

	body := scrape(t, m)
	for _, want := range []string{
		`gw_task_attempts_bucket{task_type="TEXT_GENERATION",le="1"} 1`,
		`gw_task_attempts_bucket{task_type="TEXT_GENERATION",le="3"} 1`,
		`gw_task_attempts_bucket{task_type="TEXT_GENERATION",le="4"} 2`,
		`gw_task_attempts_count{task_type="PACKAGING"} 0`,
		`gw_publish_failures_total{kind="result"} 2`,
		`gw_publish_failures_total{kind="started"} 1`,
		`gw_publish_failures_total{kind="retry"} 0`,
		`gw_publish_failures_total{kind="other"} 1`,
	} {
		assert.Contains(t, body, want)
	}
	assert.NotContains(t, body, "attacker-chosen-value")
}

func TestCircuitBreakerMetrics(t *testing.T) {
	m := metrics.New(metrics.Build{}, nil)
	body := scrape(t, m)
	assert.Contains(t, body, "gw_circuit_breaker_state 0", "closed until a breaker is watched")
	assert.Contains(t, body, `gw_circuit_breaker_transitions_total{to="open"} 0`)

	var state atomic.Int64
	m.WatchBreaker(func() float64 { return float64(state.Load()) })
	state.Store(1)
	m.BreakerStateChanged("open")
	m.BreakerStateChanged("open")
	m.BreakerStateChanged("half-open")
	m.BreakerStateChanged("attacker-chosen-value")

	body = scrape(t, m)
	for _, want := range []string{
		"gw_circuit_breaker_state 1",
		`gw_circuit_breaker_transitions_total{to="open"} 2`,
		`gw_circuit_breaker_transitions_total{to="half-open"} 1`,
		`gw_circuit_breaker_transitions_total{to="closed"} 0`,
		`gw_circuit_breaker_transitions_total{to="other"} 1`,
	} {
		assert.Contains(t, body, want)
	}
	state.Store(2)
	assert.Contains(t, scrape(t, m), "gw_circuit_breaker_state 2", "read at each scrape")
}

func TestPackageSize(t *testing.T) {
	m := metrics.New(metrics.Build{}, nil)
	assert.Contains(t, scrape(t, m), "gw_package_size_bytes_count 0")
	m.PackageStored(5000)
	body := scrape(t, m)
	assert.Contains(t, body, "gw_package_size_bytes_count 1")
	assert.Contains(t, body, `gw_package_size_bytes_bucket{le="4096"} 0`)
	assert.Contains(t, body, `gw_package_size_bytes_bucket{le="16384"} 1`)
	assert.InDelta(t, 256<<20, metrics.PackageSizeBuckets[len(metrics.PackageSizeBuckets)-1], 0, "above the 200 MiB limit")
}

func TestQueueWait(t *testing.T) {
	m := metrics.New(metrics.Build{}, nil)
	assert.Contains(t, scrape(t, m), `gw_task_queue_wait_seconds_count{task_type="PACKAGING"} 0`, "exported from the start")
	m.TaskWaited(domain.TaskTypeText, 2*time.Second)
	m.TaskWaited("BOGUS", time.Second)
	body := scrape(t, m)
	assert.Contains(t, body, `gw_task_queue_wait_seconds_bucket{task_type="TEXT_GENERATION",le="1"} 0`)
	assert.Contains(t, body, `gw_task_queue_wait_seconds_bucket{task_type="TEXT_GENERATION",le="5"} 1`)
	assert.Contains(t, body, `gw_task_queue_wait_seconds_count{task_type="unknown"} 1`)
	assert.Equal(t, []float64{0.1, 0.5, 1, 5, 10, 30, 60, 120, 300, 600, 1800}, metrics.QueueWaitBuckets)
}
