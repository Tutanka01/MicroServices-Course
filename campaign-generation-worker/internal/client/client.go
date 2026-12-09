// Package client holds the HTTP clients of the internal services the worker
// calls (docs/design.md §3.2): best-practices (channel guidelines),
// auth-company (brand profiles) and file-service (store and read files).
//
// Every call goes through one base client that:
//   - never follows a redirect and never uses a proxy;
//   - bounds the connection, the wait for the response headers and the whole
//     call (Options);
//   - limits the size of every answer it reads;
//   - sends X-Correlation-ID (from the task context) and never X-Forwarded-*
//     (the internal routes answer 404 to them);
//   - escapes every path segment and query value;
//   - maps every failure to a *domain.TaskError (INPUT_NOT_FOUND,
//     INPUT_TOO_LARGE, DEPENDENCY_UNAVAILABLE, TENANT_MISMATCH…), except a
//     cancelled context, returned as an error wrapping context.Canceled.
//
// Logs carry the dependency, the route template, the status and the duration:
// never a body, a header value or a query string.
//
// The package imports domain and the logging helpers only; app adapts the
// file-service client to task.Files.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
)

// Dependency names, used in logs and as the dependency label of the metrics.
const (
	DependencyBestPractices = "best-practices"
	DependencyAuthCompany   = "auth-company"
	DependencyFileService   = "file-service"
)

// Limits of the answers (implementation plan §7).
const (
	// MaxJSONBytes bounds every JSON answer.
	MaxJSONBytes = 1 << 20
	// MaxAssetBytes bounds an asset, uploaded or downloaded (file-service limit of kind asset).
	MaxAssetBytes = 100 << 20
	// MaxPackageBytes bounds a package upload (file-service limit of kind package).
	MaxPackageBytes = 200 << 20
)

// Default timeouts (implementation plan §3), used when an Options field is zero.
const (
	DefaultConnectTimeout        = 2 * time.Second
	DefaultResponseHeaderTimeout = 5 * time.Second
	DefaultTransferTimeout       = 20 * time.Second
)

// userAgent names the worker in the access logs of the services.
const userAgent = "generation-worker"

// Observer is told about every call (metrics). status is 0 when no answer was
// received; d runs until the response headers.
type Observer interface {
	HTTPRequestDone(dependency string, status int, d time.Duration)
}

// Options configures a client. Zero durations take their default.
type Options struct {
	// ConnectTimeout bounds the TCP connection.
	ConnectTimeout time.Duration
	// ResponseHeaderTimeout bounds the wait for the response headers, and a
	// JSON call or the upload of a text asset end to end.
	ResponseHeaderTimeout time.Duration
	// TransferTimeout bounds the upload of a package or the download of one
	// file, end to end.
	TransferTimeout time.Duration
	// Observer is told about every call. Nil means none.
	Observer Observer
}

// base is the HTTP client shared by the service clients.
type base struct {
	dependency      string
	baseURL         string // without trailing slash
	http            *http.Client
	callTimeout     time.Duration
	transferTimeout time.Duration
	observer        Observer
}

func newBase(dependency, baseURL string, opts Options) (*base, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%s: invalid base URL", dependency)
	}
	connect := orDefault(opts.ConnectTimeout, DefaultConnectTimeout)
	header := orDefault(opts.ResponseHeaderTimeout, DefaultResponseHeaderTimeout)
	transport := &http.Transport{
		Proxy:                 nil, // internal network only: never a proxy, whatever the environment says
		DialContext:           (&net.Dialer{Timeout: connect, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   connect,
		ResponseHeaderTimeout: header,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
	}
	return &base{
		dependency: dependency,
		baseURL:    strings.TrimRight(u.String(), "/"),
		http: &http.Client{
			Transport: transport,
			// A redirect is answered as is: it ends as an unexpected status.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		callTimeout:     header,
		transferTimeout: orDefault(opts.TransferTimeout, DefaultTransferTimeout),
		observer:        opts.Observer,
	}, nil
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// request describes one call.
type request struct {
	method string
	// route is the route template, e.g. "GET /internal/v1/guidelines/{channel}":
	// it names the call in logs and errors, without any ID.
	route string
	// segments are the path segments, escaped one by one.
	segments []string
	query    url.Values
	header   http.Header
	body     io.Reader
	size     int64 // Content-Length of body
	// transfer selects the transfer timeout instead of the call timeout.
	transfer bool
	// ok lists the accepted statuses.
	ok []int
	// retryable lists more statuses that mean "try again later"
	// (DEPENDENCY_UNAVAILABLE), e.g. 409 for an upload in progress elsewhere.
	retryable []int
	// retryableCodes lists error codes of the answer (error.code of the shared
	// error envelope) that make a 4xx mean "send again", e.g. CHECKSUM_MISMATCH:
	// the body was damaged on the way.
	retryableCodes []string
	// notFound is the code of a 404 (default INPUT_NOT_FOUND).
	notFound domain.Code
}

// response is an accepted answer. Close must be called: it releases the
// connection and the timeout of the call.
type response struct {
	*http.Response
	cancel context.CancelFunc
}

func (r *response) Close() {
	_ = r.Body.Close()
	r.cancel()
}

// send makes the call and returns the answer when its status is accepted.
// Any other outcome is returned as an error (see the package doc).
func (b *base) send(ctx context.Context, r request) (*response, error) {
	path, err := escapePath(r.segments)
	if err != nil {
		return nil, programError("%s: %w", r.route, err)
	}
	target := b.baseURL + path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}

	timeout := b.callTimeout
	if r.transfer {
		timeout = b.transferTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	req, err := http.NewRequestWithContext(callCtx, r.method, target, r.body)
	if err != nil {
		cancel()
		return nil, programError("%s: cannot build the request", r.route)
	}
	for k, vs := range r.header {
		req.Header[k] = vs
	}
	if r.body != nil {
		req.ContentLength = r.size
	}
	req.Header.Set("User-Agent", userAgent)
	if id := logging.CorrelationID(ctx); domain.ValidCorrelationID(id) {
		req.Header.Set("X-Correlation-ID", id)
	}

	start := time.Now()
	resp, err := b.http.Do(req)
	elapsed := time.Since(start)
	log := logging.FromContext(ctx).With(
		slog.String("dependency", b.dependency),
		slog.String("route", r.route),
		slog.Int64(logging.KeyDurationMs, elapsed.Milliseconds()),
	)
	if err != nil {
		cancel()
		b.observe(0, elapsed)
		terr := b.transportError(ctx, r.route, err)
		log.Warn("internal call failed", logging.Err(terr))
		return nil, terr
	}
	b.observe(resp.StatusCode, elapsed)
	log = log.With(slog.Int("status", resp.StatusCode))

	if slices.Contains(r.ok, resp.StatusCode) {
		log.Debug("internal call")
		return &response{Response: resp, cancel: cancel}, nil
	}
	// Drain a little so that the connection can be reused. The body is only
	// read for its error code, and only when the call has retryable codes.
	head, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
	_ = resp.Body.Close()
	cancel()
	var code string
	if len(r.retryableCodes) > 0 {
		code = errorCode(head)
	}
	serr := statusError(r, resp, code)
	log.Warn("internal call failed", logging.Err(serr))
	return nil, serr
}

// maxErrorBytes is how much of a refused answer is read.
const maxErrorBytes = 4 << 10

// errorCode returns error.code of the shared error envelope
// ({"error": {"code": …, "message": …}, "correlationId": …}), "" when the body
// is not one.
func errorCode(body []byte) string {
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return ""
	}
	return envelope.Error.Code
}

func (b *base) observe(status int, d time.Duration) {
	if b.observer != nil {
		b.observer.HTTPRequestDone(b.dependency, status, d)
	}
}

// statusError maps a status that the call does not accept. errorCode is the
// error code of the answer ("" when it was not read).
func statusError(r request, resp *http.Response, errorCode string) *domain.TaskError {
	detail := fmt.Errorf("%s: status %d", r.route, resp.StatusCode)
	switch s := resp.StatusCode; {
	case s == http.StatusNotFound:
		code := r.notFound
		if code == "" {
			code = domain.CodeInputNotFound
		}
		return domain.NewError(code, detail)
	case s == http.StatusRequestEntityTooLarge:
		return domain.NewError(domain.CodeInputTooLarge, detail)
	case s == http.StatusRequestTimeout, s == http.StatusTooManyRequests, s >= 500, slices.Contains(r.retryable, s):
		te := domain.NewError(domain.CodeDependencyUnavailable, detail)
		te.RetryAfter = retryAfter(resp.Header.Get("Retry-After"))
		return te
	case s >= 400 && errorCode != "" && slices.Contains(r.retryableCodes, errorCode):
		// The code is one of ours (r.retryableCodes): safe to keep in the detail.
		return domain.NewError(domain.CodeDependencyUnavailable, fmt.Errorf("%s: status %d %s", r.route, s, errorCode))
	default:
		// 3xx (redirects are not followed) and other 4xx: the same request
		// would get the same answer, so it is not retried.
		te := domain.NewError(domain.CodeInternalError, fmt.Errorf("%s: unexpected status %d", r.route, s))
		te.Retryable = false
		return te
	}
}

// maxRetryAfter caps the wait asked by a service (the longest retry tier).
const maxRetryAfter = 300 * time.Second

// retryAfter reads a Retry-After header given in seconds; 0 when absent or invalid.
func retryAfter(v string) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return 0
	}
	return min(time.Duration(n)*time.Second, maxRetryAfter)
}

// transportError maps an error of the call itself (no answer, or the answer
// broke while being read). ctx is the caller's context: when it was
// cancelled, the error wraps context.Canceled so that the task is requeued.
func (b *base) transportError(ctx context.Context, route string, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return fmt.Errorf("%s: %w", route, context.Canceled)
	}
	var reason string
	var nerr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &nerr) && nerr.Timeout():
		reason = "timeout"
	default:
		// url.Error repeats the URL (IDs in the query): keep the cause only.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		reason = err.Error()
	}
	return domain.NewError(domain.CodeDependencyUnavailable, fmt.Errorf("%s %s: %s", b.dependency, route, reason))
}

// escapePath returns "/a/b/…" with every segment escaped. Empty, "." and ".."
// segments are refused: they would change the route.
func escapePath(segments []string) (string, error) {
	var sb strings.Builder
	for _, s := range segments {
		if s == "" || s == "." || s == ".." {
			return "", fmt.Errorf("invalid path segment %.64q", s)
		}
		sb.WriteByte('/')
		sb.WriteString(url.PathEscape(s))
	}
	return sb.String(), nil
}

// readAll reads the body of an accepted answer, at most limit bytes.
func (b *base) readAll(ctx context.Context, route string, resp *response, limit int64) ([]byte, error) {
	if resp.ContentLength > limit {
		return nil, domain.NewError(domain.CodeInputTooLarge,
			fmt.Errorf("%s: answer of %d bytes, limit is %d", route, resp.ContentLength, limit))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, b.transportError(ctx, route, err)
	}
	if int64(len(data)) > limit {
		return nil, domain.NewError(domain.CodeInputTooLarge, fmt.Errorf("%s: answer over %d bytes", route, limit))
	}
	return data, nil
}

// getJSON makes a call whose answer is a JSON object, and decodes it into
// out. Unknown fields are ignored (forward compatible).
func (b *base) getJSON(ctx context.Context, r request, out any) error {
	resp, err := b.send(ctx, r)
	if err != nil {
		return err
	}
	return b.decode(ctx, r.route, resp, out)
}

// decode reads the JSON answer of an accepted call into out, then releases
// the answer.
func (b *base) decode(ctx context.Context, route string, resp *response, out any) error {
	defer resp.Close()
	data, err := b.readAll(ctx, route, resp, MaxJSONBytes)
	if err != nil {
		return err
	}
	// The decoding error is not kept: it may quote the answer.
	if err := json.Unmarshal(data, out); err != nil {
		return invalidAnswer(b.dependency, route, "not the expected JSON object")
	}
	return nil
}

// invalidAnswer is the error of an accepted answer that cannot be used
// (malformed JSON, missing fields). The service is treated as unavailable:
// the attempt is retried within the retry budget.
func invalidAnswer(dependency, route, what string) *domain.TaskError {
	return domain.NewError(domain.CodeDependencyUnavailable, fmt.Errorf("%s %s: invalid answer: %s", dependency, route, what))
}

// tenantMismatch logs an object of another company or campaign (IDs never
// logged here: the context logger already has the task's) and returns the
// TENANT_MISMATCH error.
func tenantMismatch(ctx context.Context, dependency, route, object string) *domain.TaskError {
	logging.FromContext(ctx).Error("object of another company returned", logging.Event("tenant_mismatch"),
		slog.String("dependency", dependency), slog.String("route", route), slog.String("object", object))
	return domain.NewError(domain.CodeTenantMismatch, fmt.Errorf("%s %s: %s belongs to another tenant", dependency, route, object))
}

// programError reports a call the worker should never make (a bug): it is
// not retried.
func programError(format string, args ...any) *domain.TaskError {
	te := domain.NewError(domain.CodeInternalError, fmt.Errorf(format, args...))
	te.Retryable = false
	return te
}
