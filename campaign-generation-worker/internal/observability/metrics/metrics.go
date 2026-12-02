// Package metrics holds the worker's Prometheus metrics (prefix gw_), on its
// own registry: no global state, so tests can build as many as they need.
//
// Labels never carry a companyId, a taskId or any other unbounded value. Each
// metric is added in the step that creates the behaviour it measures
// (implementation plan §8.2); this file holds those of step 1.4.
package metrics

import (
	"net/http"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// DurationBuckets are the buckets of task durations, in seconds (plan §8.2).
// They cover the demo (TIME_SCALE=60) and real-world durations.
var DurationBuckets = []float64{0.25, 0.5, 1, 2, 3, 5, 10, 20, 30, 60, 90, 120, 180, 300}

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

	tasks    *prometheus.CounterVec
	duration *prometheus.HistogramVec
	inFlight *prometheus.GaugeVec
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
		inFlight: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gw_tasks_in_flight",
			Help: "Task handlers running now.",
		}, []string{"task_type"}),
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

	reg.MustRegister(m.tasks, m.duration, m.inFlight, buildInfo, connected)

	// Export the series of every task type from the start (at 0), so that
	// dashboards and rate() see them before the first task.
	for _, t := range knownTaskTypes {
		m.duration.WithLabelValues(string(t))
		m.inFlight.WithLabelValues(string(t))
	}
	return m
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

// label returns the task type as a bounded label value.
func label(t domain.TaskType) string {
	if slices.Contains(knownTaskTypes, t) {
		return string(t)
	}
	return unknownTaskType
}
