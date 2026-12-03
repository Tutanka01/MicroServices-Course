package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
)

var discardLogger = slog.New(slog.DiscardHandler)

// testContext returns a cancellable context carrying a silent logger.
func testContext(t *testing.T) (context.Context, context.CancelFunc) {
	return context.WithCancel(logging.WithLogger(t.Context(), discardLogger))
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return ln
}

// get sends a GET request and returns the status and body.
func get(ctx context.Context, url string, header http.Header) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, "", err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), err
}

func TestNewServerSettings(t *testing.T) {
	srv := NewServer(":8080", http.NotFoundHandler(), discardLogger)

	if srv.Addr != ":8080" || srv.ReadHeaderTimeout != 5*time.Second || srv.IdleTimeout != 60*time.Second ||
		srv.MaxHeaderBytes != 16<<10 || srv.ErrorLog == nil {
		t.Errorf("unexpected server settings: %+v", srv)
	}
	if srv.ReadTimeout != 0 || srv.WriteTimeout != 0 {
		t.Error("global read/write timeouts would cut long uploads and downloads")
	}
}

func TestServerRejectsHugeHeaders(t *testing.T) {
	ln := listen(t)
	srv := NewServer("", NewHandler(Options{Logger: discardLogger}), discardLogger)
	ctx, cancel := testContext(t)
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, srv, ln, time.Second) }()
	defer func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("Serve() = %v", err)
		}
	}()
	url := "http://" + ln.Addr().String() + "/health/live"

	status, _, err := get(t.Context(), url, nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("normal request: status %d, err %v", status, err)
	}
	huge := http.Header{"X-Padding": {strings.Repeat("a", 32<<10)}}
	status, _, err = get(t.Context(), url, huge)
	if err != nil || status != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("32 KiB header: status %d, err %v, want 431", status, err)
	}
}

// SIGTERM must let an in-flight request finish while refusing new connections.
func TestServeGracefulShutdown(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		_, _ = io.WriteString(w, "done")
	})
	srv := NewServer("", h, discardLogger)
	shuttingDown := make(chan struct{})
	srv.RegisterOnShutdown(func() { close(shuttingDown) })
	ln := listen(t)
	addr := ln.Addr().String()

	ctx, cancel := testContext(t)
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, srv, ln, 5*time.Second) }()

	type result struct {
		status int
		body   string
		err    error
	}
	inFlight := make(chan result, 1)
	go func() {
		status, body, err := get(context.Background(), "http://"+addr+"/", nil)
		inFlight <- result{status, body, err}
	}()

	<-entered
	cancel() // what SIGTERM does in main
	<-shuttingDown

	var d net.Dialer
	if conn, err := d.DialContext(t.Context(), "tcp", addr); err == nil {
		_ = conn.Close()
		t.Error("a new connection was accepted during shutdown")
	}
	select {
	case err := <-served:
		t.Fatalf("Serve() returned %v before the in-flight request finished", err)
	default:
	}

	close(release)
	if r := <-inFlight; r.err != nil || r.status != http.StatusOK || r.body != "done" {
		t.Errorf("in-flight request: %d %q %v, want 200 \"done\"", r.status, r.body, r.err)
	}
	if err := <-served; err != nil {
		t.Errorf("Serve() = %v, want nil after a clean shutdown", err)
	}
}

func TestServeGracePeriodExpires(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	})
	srv := NewServer("", h, discardLogger)
	ln := listen(t)

	ctx, cancel := testContext(t)
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, srv, ln, time.Millisecond) }()
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		_, _, _ = get(context.Background(), "http://"+ln.Addr().String()+"/", nil)
	}()

	<-entered
	cancel()

	if err := <-served; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Serve() = %v, want a deadline error", err)
	}
	<-clientDone // the connection was cut by Close
}

func TestServeReportsListenerFailure(t *testing.T) {
	ln := listen(t)
	_ = ln.Close()

	err := Serve(t.Context(), NewServer("", http.NotFoundHandler(), discardLogger), ln, time.Second)

	if err == nil {
		t.Error("Serve() on a closed listener should fail")
	}
}

// The process can wait for the handlers that Shutdown gave up on.
func TestInFlightWaitsForHandlers(t *testing.T) {
	var inFlight InFlight
	release := make(chan struct{})
	started := make(chan struct{})
	h := inFlight.Wrap(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	}))

	if !inFlight.Wait(time.Second) {
		t.Fatal("Wait with no request must return at once")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	}()
	<-started

	if inFlight.Wait(20 * time.Millisecond) {
		t.Error("Wait returned true while a handler was running")
	}
	close(release)
	<-done
	if !inFlight.Wait(time.Second) {
		t.Error("Wait returned false after the handler finished")
	}
}
