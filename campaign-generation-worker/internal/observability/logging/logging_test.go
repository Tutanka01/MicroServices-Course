package logging_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
)

func newTestLogger(buf *bytes.Buffer, level slog.Level) *slog.Logger {
	return logging.New(buf, logging.Options{
		Level:   level,
		Service: "generation-worker",
		Replica: "worker-1",
		Version: "v0.1.0",
	})
}

// decodeLines parses one JSON object per line.
func decodeLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if raw == "" {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &m), raw)
		lines = append(lines, m)
	}
	return lines
}

func TestJSONShape(t *testing.T) {
	var buf bytes.Buffer
	logger := newTestLogger(&buf, slog.LevelInfo)

	logger.Info("task received",
		logging.Event("task_received"),
		slog.String(logging.KeyTaskID, "task_1"),
		slog.Int(logging.KeyAttempt, 2),
		logging.Err(errors.New("boom")),
		slog.Group("details", slog.String("msg", "nested keys are left alone")),
	)

	lines := decodeLines(t, &buf)
	require.Len(t, lines, 1)
	line := lines[0]

	assert.Equal(t, "task received", line["message"])
	assert.Equal(t, "INFO", line["level"])
	assert.Equal(t, "generation-worker", line["service"])
	assert.Equal(t, "worker-1", line["replica"])
	assert.Equal(t, "v0.1.0", line["version"])
	assert.Equal(t, "task_received", line["event"])
	assert.Equal(t, "task_1", line["taskId"])
	assert.InDelta(t, 2, line["attempt"], 0)
	assert.Equal(t, "boom", line["error"])
	assert.Equal(t, map[string]any{"msg": "nested keys are left alone"}, line["details"])

	assert.NotContains(t, line, "time")
	assert.NotContains(t, line, "msg")

	ts, ok := line["timestamp"].(string)
	require.True(t, ok, "timestamp must be a string")
	assert.True(t, strings.HasSuffix(ts, "Z"), "timestamp must be UTC: %s", ts)
	parsed, err := time.Parse(time.RFC3339, ts)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), parsed, time.Minute)
	assert.Len(t, ts, len("2006-01-02T15:04:05.000Z"), "millisecond precision")
}

func TestLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	logger := newTestLogger(&buf, slog.LevelWarn)

	logger.Info("hidden")
	logger.Warn("shown")

	lines := decodeLines(t, &buf)
	require.Len(t, lines, 1)
	assert.Equal(t, "shown", lines[0]["message"])
}

func TestContextLogger(t *testing.T) {
	var buf bytes.Buffer
	base := newTestLogger(&buf, slog.LevelInfo)

	ctx := logging.WithLogger(context.Background(), base)
	ctx, l := logging.With(ctx, slog.String(logging.KeyCorrelationID, "corr-1"))
	l.Info("first")
	logging.FromContext(ctx).Info("second")

	lines := decodeLines(t, &buf)
	require.Len(t, lines, 2)
	for _, line := range lines {
		assert.Equal(t, "corr-1", line["correlationId"])
		assert.Equal(t, "generation-worker", line["service"])
	}
}

func TestCorrelationID(t *testing.T) {
	assert.Empty(t, logging.CorrelationID(context.Background()))
	ctx := logging.WithCorrelationID(context.Background(), "c0a8-41f2-job_789")
	assert.Equal(t, "c0a8-41f2-job_789", logging.CorrelationID(ctx))
}

func TestFromContextFallsBackToDefault(t *testing.T) {
	assert.Same(t, slog.Default(), logging.FromContext(context.Background()))
}
