package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/httpapi"
)

const (
	// healthcheckTimeout bounds the whole probe. It is above the readiness
	// timeout of the server (2 s) and below the Docker HEALTHCHECK timeout (3 s).
	healthcheckTimeout = 2500 * time.Millisecond
	// defaultHTTPAddr is the default of FS_HTTP_ADDR (config.Config.HTTPAddr).
	defaultHTTPAddr = ":8080"
)

// healthcheck probes the readiness endpoint of the service running in the
// same container (the distroless image has no curl). It reads only
// FS_HTTP_ADDR: the probe must work even when the rest of the configuration
// is not readable by it.
//
// Readiness, not liveness (plan §7): a replica that cannot reach SQLite or
// MinIO is marked unhealthy, and the gateway stops sending it requests.
func healthcheck(httpAddr string, stderr io.Writer) int {
	url, err := readyURL(httpAddr)
	if err == nil {
		err = probe(context.Background(), url, healthcheckTimeout)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "healthcheck:", err)
		return exitError
	}
	return exitOK
}

// readyURL returns the URL of the local readiness probe for the listen address
// addr; a wildcard or empty host means the loopback address.
func readyURL(addr string) (string, error) {
	if addr == "" {
		addr = defaultHTTPAddr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("FS_HTTP_ADDR must be host:port, got %q", addr)
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + httpapi.ReadyPath, nil
}

// probe sends GET url and fails on anything but 200 within timeout.
func probe(ctx context.Context, url string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// The URL comes from FS_HTTP_ADDR, set by the operator, never from a request.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil) //nolint:gosec // G704: local probe, see above
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req) //nolint:gosec // G704: local probe, see above
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", url, resp.StatusCode)
	}
	return nil
}
