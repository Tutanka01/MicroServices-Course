package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/health"
)

const (
	// healthcheckTimeout bounds the whole probe (Docker HEALTHCHECK timeout: 2 s).
	healthcheckTimeout = 2 * time.Second
	// defaultHTTPAddr is the default of GW_HTTP_ADDR (config.Config.HTTPAddr).
	defaultHTTPAddr = ":8080"
)

// healthcheck probes the liveness endpoint of the worker running in the same
// container. It reads only GW_HTTP_ADDR: the probe must work even when the
// rest of the configuration is not readable by it.
func healthcheck(httpAddr string, stderr io.Writer) int {
	url, err := liveURL(httpAddr)
	if err == nil {
		err = probe(context.Background(), url, healthcheckTimeout)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "healthcheck:", err)
		return exitError
	}
	return exitOK
}

// liveURL returns the URL of the local liveness probe for the listen address
// addr; a wildcard or empty host means the loopback address.
func liveURL(addr string) (string, error) {
	if addr == "" {
		addr = defaultHTTPAddr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("GW_HTTP_ADDR must be host:port, got %q", addr)
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + health.LivePath, nil
}

// probe sends GET url and fails on anything but 200 within timeout.
func probe(ctx context.Context, url string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// The URL comes from GW_HTTP_ADDR, set by the operator, never from a message.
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
