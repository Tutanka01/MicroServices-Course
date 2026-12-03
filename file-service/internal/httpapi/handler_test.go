package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"uuid"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// logLines parses the JSON log lines written to buf.
func logLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for raw := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		if raw == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", raw, err)
		}
		lines = append(lines, m)
	}
	return lines
}

// accessLine returns the access log line, failing if there is not exactly one.
func accessLine(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	var found []map[string]any
	for _, l := range logLines(t, buf) {
		if l["msg"] == "http request" {
			found = append(found, l)
		}
	}
	if len(found) != 1 {
		t.Fatalf("got %d access log lines, want 1: %s", len(found), buf)
	}
	return found[0]
}

func TestHealthLive(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		t.Run(method, func(t *testing.T) {
			var logs bytes.Buffer
			h := NewHandler(Options{Logger: newTestLogger(&logs)})
			w := httptest.NewRecorder()

			h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, "/health/live", nil))

			if w.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", w.Code)
			}
			if method == http.MethodGet && strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
				t.Errorf("body = %q", w.Body)
			}
			if w.Header().Get(HeaderCorrelationID) == "" {
				t.Error("every response must carry X-Correlation-ID")
			}
		})
	}
}

func TestCorrelationID(t *testing.T) {
	tests := []struct {
		name     string
		header   string
		wantEcho bool
	}{
		{"echoed", "c0a8-41f2-job_789", true},
		{"uuid echoed", "3f1c2b8e-9d4a-4c1e-8f7a-2b6d9e0c1a55", true},
		{"max length echoed", strings.Repeat("a", 128), true},
		{"generated when absent", "", false},
		{"replaced when too long", strings.Repeat("a", 129), false},
		{"replaced when it has spaces", "job 789", false},
		{"replaced when it has a newline", "job\n{\"level\":\"ERROR\"}", false},
		{"replaced when it has markup", "<script>", false},
		{"replaced when not ascii", "corrélation", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			var seen string
			inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = CorrelationID(r.Context())
			})
			h := withMiddlewares(inner, newTestLogger(&logs), nil)
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			if tt.header != "" {
				r.Header.Set(HeaderCorrelationID, tt.header)
			}
			w := httptest.NewRecorder()

			h.ServeHTTP(w, r)

			got := w.Header().Get(HeaderCorrelationID)
			if tt.wantEcho {
				if got != tt.header {
					t.Errorf("X-Correlation-ID = %q, want the received %q", got, tt.header)
				}
			} else if _, err := uuid.Parse(got); err != nil {
				t.Errorf("X-Correlation-ID = %q, want a generated UUID", got)
			}
			if seen != got {
				t.Errorf("context correlation ID = %q, want %q", seen, got)
			}
			if line := accessLine(t, &logs); line["correlationId"] != got {
				t.Errorf("access log correlationId = %v, want %q", line["correlationId"], got)
			}
			if tt.header != "" && !tt.wantEcho && strings.Contains(logs.String(), tt.header) {
				t.Errorf("the rejected value must not be logged: %s", logs.String())
			}
		})
	}
}

func TestCorrelationIDIsUniquePerRequest(t *testing.T) {
	h := NewHandler(Options{Logger: newTestLogger(&bytes.Buffer{})})
	seen := map[string]bool{}
	for range 20 {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/health/live", nil))
		id := w.Header().Get(HeaderCorrelationID)
		if seen[id] {
			t.Fatalf("correlation ID %q generated twice", id)
		}
		seen[id] = true
	}
}

func TestPanicBecomesInternalError(t *testing.T) {
	var logs bytes.Buffer
	mux := http.NewServeMux()
	mux.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) {
		panic("nil map in handler")
	})
	h := withMiddlewares(router{mux: mux}, newTestLogger(&logs), nil)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/boom", nil)
	r.Header.Set(HeaderCorrelationID, "corr-panic")
	w := httptest.NewRecorder()

	h.ServeHTTP(w, r)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	env := decodeEnvelope(t, w.Body.Bytes())
	if env.Error.Code != domain.CodeInternal || env.Error.Message != domain.ErrInternal.Message || env.CorrelationID != "corr-panic" {
		t.Errorf("body = %+v, want the generic INTERNAL_ERROR envelope", env)
	}
	if strings.Contains(w.Body.String(), "nil map") {
		t.Errorf("the panic value must not reach the client: %s", w.Body)
	}
	if !strings.Contains(logs.String(), `"msg":"panic recovered"`) || !strings.Contains(logs.String(), "nil map in handler") {
		t.Errorf("the panic should be logged with its value: %s", logs.String())
	}
	line := accessLine(t, &logs)
	if line["status"] != float64(500) || line["route"] != "/boom" || line["level"] != "ERROR" {
		t.Errorf("access log = %v, want status 500 on /boom at ERROR", line)
	}
}

// A panic after the response started cannot change the status: no envelope is appended.
func TestPanicAfterWrite(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("partial"))
		panic("too late")
	})
	var logs bytes.Buffer
	h := withMiddlewares(inner, newTestLogger(&logs), nil)

	// The response has started: the connection must be aborted, so that the
	// client cannot take the short body for a complete one.
	defer func() {
		err, _ := recover().(error)
		if !errors.Is(err, http.ErrAbortHandler) {
			t.Errorf("recovered %v, want http.ErrAbortHandler", err)
		}
		for _, want := range []string{`"panic":"too late"`, `"msg":"http request"`} {
			if !strings.Contains(logs.String(), want) {
				t.Errorf("logs should contain %s: %s", want, logs.String())
			}
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
}

func TestAbortHandlerPanicIsPropagated(t *testing.T) {
	inner := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	h := withMiddlewares(inner, newTestLogger(&bytes.Buffer{}), nil)

	defer func() {
		err, _ := recover().(error)
		if !errors.Is(err, http.ErrAbortHandler) {
			t.Errorf("recovered %v, want http.ErrAbortHandler", err)
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
}

func TestAccessLogHasNoQueryStringOrHeaders(t *testing.T) {
	var logs bytes.Buffer
	h := NewHandler(Options{Logger: newTestLogger(&logs)})
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/health/live?token=dl-token-secret-value&companyId=c1", nil)
	r.Header.Set("Authorization", "Bearer user-jwt-secret-value")
	w := httptest.NewRecorder()

	h.ServeHTTP(w, r)

	for _, leak := range []string{"dl-token-secret-value", "token=", "companyId=c1", "user-jwt-secret-value", "Bearer", "?"} {
		if strings.Contains(logs.String(), leak) {
			t.Errorf("logs contain %q: %s", leak, logs.String())
		}
	}
	line := accessLine(t, &logs)
	want := map[string]any{
		"method":  "GET",
		"route":   "/health/live",
		"status":  float64(200),
		"level":   "DEBUG", // a successful probe: not worth an info line every few seconds
		"service": "file-service",
	}
	for k, v := range want {
		if line[k] != v {
			t.Errorf("access log %s = %v, want %v", k, line[k], v)
		}
	}
	for _, k := range []string{"durationMs", "correlationId", "timestamp"} {
		if _, ok := line[k]; !ok {
			t.Errorf("access log has no %s: %v", k, line)
		}
	}
}

func TestUnknownRouteAndMethod(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		wantStatus int
		wantCode   domain.Code
		wantAllow  string
	}{
		{"unknown path", http.MethodGet, "/nope", 404, domain.CodeNotFound, ""},
		{"unknown path under a known prefix", http.MethodGet, "/health/live/extra", 404, domain.CodeNotFound, ""},
		{"unclean unknown path", http.MethodGet, "/a/../nope", 404, domain.CodeNotFound, ""},
		{"wrong method", http.MethodPost, "/health/live", 405, codeMethodNotAllowed, "GET, HEAD"},
		{"delete on health", http.MethodDelete, "/health/live", 405, codeMethodNotAllowed, "GET, HEAD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			h := NewHandler(Options{Logger: newTestLogger(&logs)})
			w := httptest.NewRecorder()

			h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil))

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			if got := w.Header().Get("Allow"); got != tt.wantAllow {
				t.Errorf("Allow = %q, want %q", got, tt.wantAllow)
			}
			env := decodeEnvelope(t, w.Body.Bytes())
			if env.Error.Code != tt.wantCode || env.CorrelationID != w.Header().Get(HeaderCorrelationID) {
				t.Errorf("body = %+v, want code %s and the response correlation ID", env, tt.wantCode)
			}
			if line := accessLine(t, &logs); line["route"] != routeUnmatched || line["status"] != float64(tt.wantStatus) {
				t.Errorf("access log = %v, want route %q and status %d", line, routeUnmatched, tt.wantStatus)
			}
		})
	}
}
