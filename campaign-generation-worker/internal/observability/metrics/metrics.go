// Package metrics holds the worker's Prometheus metrics (prefix gw_), on its
// own registry: no global state, so tests can build as many as they need.
//
// Labels never carry a companyId, a taskId or any other unbounded value. Each
// metric is added in the step that creates the behaviour it measures
// (implementation plan §8.2): tasks and RabbitMQ (step 1.4), internal HTTP
// calls (step 2.2), attempts and publish failures (step 3.2), circuit breaker
// (step 3.3), RabbitMQ reconnections (step 3.4), package sizes (step 4.3),
// queue wait (step 5.1).
package metrics

import (
	"net/http"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// HTTPDurationBuckets are the buckets of internal HTTP calls, in seconds.
// Calls are bounded by the response header timeout (5 s) or, for file
// transfers, by the transfer timeout (20 s).
var HTTPDurationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 20}

// DurationBuckets are the buckets of task durations, in seconds (plan §8.2).
// They cover the demo (TIME_SCALE=60) and real-world durations.
var DurationBuckets = []float64{0.25, 0.5, 1, 2, 3, 5, 10, 20, 30, 60, 90, 120, 180, 300}

// QueueWaitBuckets are the buckets of gw_task_queue_wait_seconds (plan §8.2):
// from the demo (TIME_SCALE=60) to real-world waits.
var QueueWaitBuckets = []float64{0.1, 0.5, 1, 5, 10, 30, 60, 120, 300, 600, 1800}

// PackageSizeBuckets are the buckets of gw_package_size_bytes: 4 KiB (a
// manifest-only ZIP) to 256 MiB (above the 200 MiB limit), ×4 each.
var PackageSizeBuckets = prometheus.ExponentialBuckets(4<<10, 4, 9)

// AttemptBuckets are the buckets of gw_task_attempts: one per attempt (1 to 4).
var AttemptBuckets = []float64{1, 2, 3, 4, 5}

// publishKinds are the kinds of gw_publish_failures_total (task.Publish*).
var publishKinds = []string{"started", "result", "retry"}

// breakerStates are the states of the circuit breaker, as label values of
// gw_circuit_breaker_transitions_total (llm.BreakerState.String).
var breakerStates = []string{"closed", "open", "half-open"}

// unknownTaskType replaces a task type the worker does not handle, so that a
// malformed message cannot create new label values.
const unknownTaskType = "unknown"

// knownTaskTypes are the task types consumed by this worker.
var knownTaskTypes = []domain.TaskType{domain.TaskTypeText, domain.TaskTypePackaging}

// Build describes the running binary (gw_build_info).
type Build struct {
	Version   string
	GoVersion string
}

// Metrics holds the worker's metrics. It implements task.Observer.
type Metrics struct {
	registry *prometheus.Registry

	tasks           *prometheus.CounterVec
	duration        *prometheus.HistogramVec
	queueWait       *prometheus.HistogramVec
	inFlight        *prometheus.GaugeVec
	attempts        *prometheus.HistogramVec
	publishFailures *prometheus.CounterVec

	httpRequests *prometheus.CounterVec
	httpDuration *prometheus.HistogramVec

	breakerTransitions *prometheus.CounterVec
	amqpReconnects     prometheus.Counter
	packageSize        prometheus.Histogram
	// breakerState returns the gauge value of the breaker state; nil until
	// WatchBreaker (0, closed).
	breakerState atomic.Pointer[func() float64]
}

// New registers the metrics on a new registry. amqpConnected is called at
// each scrape to set gw_amqp_connected, so that the gauge cannot drift from
// the connection state.
func New(build Build, amqpConnected func() bool) *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		registry: reg,
		tasks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gw_tasks_total",
			Help: "Task deliveries settled, by task type, outcome (status) and error code.",
		}, []string{"task_type", "status", "error_code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gw_task_duration_seconds",
			Help:    "Duration of the task handler (one attempt), in seconds.",
			Buckets: DurationBuckets,
		}, []string{"task_type"}),
		queueWait: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gw_task_queue_wait_seconds",
			Help:    "Time a task waited in its queue before its first attempt (AMQP timestamp to delivery), in seconds.",
			Buckets: QueueWaitBuckets,
		}, []string{"task_type"}),
		inFlight: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gw_tasks_in_flight",
			Help: "Task handlers running now.",
		}, []string{"task_type"}),
		attempts: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gw_task_attempts",
			Help:    "Attempt that ended each task run (success or final failure).",
			Buckets: AttemptBuckets,
		}, []string{"task_type"}),
		publishFailures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gw_publish_failures_total",
			Help: "Publishes not confirmed by the broker, by kind (started, result, retry). Each try counts.",
		}, []string{"kind"}),
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gw_http_client_requests_total",
			Help: "Calls to internal services, by dependency and status class (error: no answer).",
		}, []string{"dependency", "code_class"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gw_http_client_duration_seconds",
			Help:    "Duration of calls to internal services until the response headers, in seconds.",
			Buckets: HTTPDurationBuckets,
		}, []string{"dependency"}),
		amqpReconnects: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gw_amqp_reconnects_total",
			Help: "Successful RabbitMQ connections after a lost one.",
		}),
		breakerTransitions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gw_circuit_breaker_transitions_total",
			Help: "State changes of the LLM circuit breaker, by new state.",
		}, []string{"to"}),
		packageSize: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "gw_package_size_bytes",
			Help:    "Size of the campaign packages stored, in bytes.",
			Buckets: PackageSizeBuckets,
		}),
	}

	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "gw_build_info",
		Help: "Always 1; the labels describe the running binary.",
	}, []string{"version", "go_version"})
	buildInfo.WithLabelValues(build.Version, build.GoVersion).Set(1)

	connected := prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "gw_amqp_connected",
		Help: "1 when the RabbitMQ connection is open, else 0.",
	}, func() float64 {
		if amqpConnected != nil && amqpConnected() {
			return 1
		}
		return 0
	})

	breakerState := prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "gw_circuit_breaker_state",
		Help: "State of the LLM circuit breaker: 0 closed, 1 open, 2 half-open.",
	}, func() float64 {
		if f := m.breakerState.Load(); f != nil {
			return (*f)()
		}
		return 0
	})

	reg.MustRegister(m.tasks, m.duration, m.queueWait, m.inFlight, m.attempts, m.publishFailures,
		m.httpRequests, m.httpDuration, m.breakerTransitions, m.amqpReconnects, m.packageSize,
		buildInfo, connected, breakerState)

	// Export the series of every task type from the start (at 0), so that
	// dashboards and rate() see them before the first task.
	for _, t := range knownTaskTypes {
		m.duration.WithLabelValues(string(t))
		m.queueWait.WithLabelValues(string(t))
		m.inFlight.WithLabelValues(string(t))
		m.attempts.WithLabelValues(string(t))
	}
	for _, k := range publishKinds {
		m.publishFailures.WithLabelValues(k)
	}
	for _, st := range breakerStates {
		m.breakerTransitions.WithLabelValues(st)
	}
	return m
}

// TaskWaited records the queue wait of a first attempt (task.Observer).
func (m *Metrics) TaskWaited(taskType domain.TaskType, d time.Duration) {
	m.queueWait.WithLabelValues(label(taskType)).Observe(d.Seconds())
}

// PackageStored records the size of a package stored (task.PackageObserver).
func (m *Metrics) PackageStored(sizeBytes int64) { m.packageSize.Observe(float64(sizeBytes)) }

// AMQPReconnected counts a successful reconnection to RabbitMQ.
func (m *Metrics) AMQPReconnected() { m.amqpReconnects.Inc() }

// WatchBreaker makes gw_circuit_breaker_state follow state, called at each
// scrape (so an open breaker whose open time is over shows as half-open).
func (m *Metrics) WatchBreaker(state func() float64) {
	m.breakerState.Store(&state)
}

// BreakerStateChanged counts a state change of the circuit breaker; to is
// "closed", "open" or "half-open" (else counted as "other").
func (m *Metrics) BreakerStateChanged(to string) {
	if !slices.Contains(breakerStates, to) {
		to = "other"
	}
	m.breakerTransitions.WithLabelValues(to).Inc()
}

// Handler serves the metrics in the Prometheus exposition format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{Registry: m.registry})
}

// Registry is the registry of these metrics (tests, later steps).
func (m *Metrics) Registry() *prometheus.Registry { return m.registry }

// HandlerStarted counts a task handler as running.
func (m *Metrics) HandlerStarted(taskType domain.TaskType) {
	m.inFlight.WithLabelValues(label(taskType)).Inc()
}

// HandlerFinished counts a task handler as done and records how long it ran.
func (m *Metrics) HandlerFinished(taskType domain.TaskType, d time.Duration) {
	t := label(taskType)
	m.inFlight.WithLabelValues(t).Dec()
	m.duration.WithLabelValues(t).Observe(d.Seconds())
}

// DeliveryDone counts a settled delivery. outcome is how it was settled
// (succeeded, failed, retried…); code is empty when there is no error.
func (m *Metrics) DeliveryDone(taskType domain.TaskType, outcome string, code domain.Code) {
	m.tasks.WithLabelValues(label(taskType), outcome, string(code)).Inc()
}

// TaskEnded records the attempt that ended a task run (task.Observer).
func (m *Metrics) TaskEnded(taskType domain.TaskType, attempt int) {
	m.attempts.WithLabelValues(label(taskType)).Observe(float64(attempt))
}

// PublishFailed counts a publish the broker did not confirm (task.Observer).
// An unexpected kind is counted as "other", so that labels stay bounded.
func (m *Metrics) PublishFailed(kind string) {
	m.publishFailures.WithLabelValues(publishKind(kind)).Inc()
}

// publishKind returns kind as a bounded label value.
func publishKind(kind string) string {
	if slices.Contains(publishKinds, kind) {
		return kind
	}
	return "other"
}

// label returns the task type as a bounded label value.
func label(t domain.TaskType) string {
	if slices.Contains(knownTaskTypes, t) {
		return string(t)
	}
	return unknownTaskType
}

// HTTPRequestDone records one call to an internal service (client.Observer).
// dependency is a fixed service name; status is the HTTP status, 0 when no
// answer was received.
func (m *Metrics) HTTPRequestDone(dependency string, status int, d time.Duration) {
	m.httpRequests.WithLabelValues(dependency, codeClass(status)).Inc()
	m.httpDuration.WithLabelValues(dependency).Observe(d.Seconds())
}

// codeClass returns "2xx", "4xx"… for a status, "error" when there was no answer.
func codeClass(status int) string {
	if status < 100 || status > 599 {
		return "error"
	}
	return strconv.Itoa(status/100) + "xx"
}
