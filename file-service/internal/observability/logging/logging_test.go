package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// decodeLines parses one JSON object per line.
func decodeLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for raw := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		if raw == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("invalid JSON line %q: %v", raw, err)
		}
		lines = append(lines, m)
	}
	return lines
}

func TestJSONShape(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&buf, Options{Level: slog.LevelInfo, Service: "file-service"})

	logger.Info("file stored",
		Event("file_stored"),
		slog.String(KeyFileID, "file_1"),
		slog.Int(KeyStatus, 201),
		Err(errors.New("boom")),
		slog.Group("details", slog.String("time", "nested keys are left alone")),
	)

	lines := decodeLines(t, &buf)
	if len(lines) != 1 {
		t.Fatalf("got %d lines, want 1", len(lines))
	}
	line := lines[0]

	want := map[string]any{
		"msg":     "file stored",
		"level":   "INFO",
		"service": "file-service",
		"event":   "file_stored",
		"fileId":  "file_1",
		"status":  float64(201),
		"error":   "boom",
	}
	for k, v := range want {
		if line[k] != v {
			t.Errorf("%s = %v, want %v", k, line[k], v)
		}
	}
	if _, ok := line["time"]; ok {
		t.Error(`the built-in "time" key should be renamed to "timestamp"`)
	}
	if details, _ := line["details"].(map[string]any); details["time"] != "nested keys are left alone" {
		t.Errorf("details = %v, nested keys must not be renamed", line["details"])
	}

	ts, ok := line["timestamp"].(string)
	if !ok {
		t.Fatalf("timestamp = %v, want a string", line["timestamp"])
	}
	if len(ts) != len("2006-01-02T15:04:05.000Z") || !strings.HasSuffix(ts, "Z") {
		t.Errorf("timestamp = %q, want UTC with millisecond precision", ts)
	}
	parsed, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		t.Fatalf("timestamp %q is not RFC 3339: %v", ts, err)
	}
	if d := time.Since(parsed); d < -time.Minute || d > time.Minute {
		t.Errorf("timestamp %s is not close to now", ts)
	}
}

func TestLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&buf, Options{Level: slog.LevelWarn, Service: "file-service"})

	logger.Info("hidden")
	logger.Warn("shown")

	lines := decodeLines(t, &buf)
	if len(lines) != 1 || lines[0]["msg"] != "shown" {
		t.Errorf("lines = %v, want only the warning", lines)
	}
}

func TestContextLogger(t *testing.T) {
	var buf bytes.Buffer
	base := New(&buf, Options{Level: slog.LevelInfo, Service: "file-service"})

	ctx := WithLogger(context.Background(), base)
	ctx, l := With(ctx, slog.String(KeyCorrelationID, "corr-1"))
	l.Info("first")
	FromContext(ctx).Info("second")

	lines := decodeLines(t, &buf)
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2", len(lines))
	}
	for _, line := range lines {
		if line["correlationId"] != "corr-1" || line["service"] != "file-service" {
			t.Errorf("line = %v, want correlationId and service", line)
		}
	}
}

func TestFromContextFallsBackToDefault(t *testing.T) {
	if FromContext(context.Background()) != slog.Default() {
		t.Error("FromContext() without a logger should return slog.Default()")
	}
}
