package storage

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
)

func TestNewMinIOValidatesConfig(t *testing.T) {
	valid := MinIOConfig{Endpoint: "minio:9000", AccessKey: "file-service", SecretKey: "s", Bucket: "b"}
	tests := map[string]func(*MinIOConfig){
		"no endpoint":     func(c *MinIOConfig) { c.Endpoint = "" },
		"no access key":   func(c *MinIOConfig) { c.AccessKey = "" },
		"no secret key":   func(c *MinIOConfig) { c.SecretKey = "" },
		"no bucket":       func(c *MinIOConfig) { c.Bucket = "" },
		"endpoint is url": func(c *MinIOConfig) { c.Endpoint = "http://minio:9000/path" },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := valid
			change(&cfg)
			if _, err := NewMinIO(cfg); err == nil {
				t.Error("NewMinIO succeeded, want an error")
			}
		})
	}

	m, err := NewMinIO(valid)
	if err != nil {
		t.Fatalf("NewMinIO: %v", err)
	}
	if m.opTimeout != DefaultOpTimeout || m.pingTimeout != DefaultPingTimeout {
		t.Errorf("timeouts = %v, %v; want the defaults", m.opTimeout, m.pingTimeout)
	}
}

func TestFailClassifiesErrors(t *testing.T) {
	m := &MinIO{bucket: "b"}
	live := context.Background()
	canceled, cancel := context.WithCancel(live)
	cancel()

	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want error
	}{
		{"no such key", live, minio.ErrorResponse{Code: minio.NoSuchKey, StatusCode: 404}, ErrNotFound},
		{"head 404", live, minio.ErrorResponse{StatusCode: http.StatusNotFound}, ErrNotFound},
		{"no such bucket", live, minio.ErrorResponse{Code: minio.NoSuchBucket, StatusCode: 404}, ErrUnavailable},
		{"access denied", live, minio.ErrorResponse{Code: minio.AccessDenied, StatusCode: 403}, ErrUnavailable},
		{"server error", live, minio.ErrorResponse{Code: "InternalError", StatusCode: 500}, ErrUnavailable},
		{"network", live, &net.OpError{Op: "dial", Err: errors.New("connection refused")}, ErrUnavailable},
		{"own timeout", live, context.DeadlineExceeded, ErrUnavailable},
		{"caller canceled", canceled, errors.New("request canceled"), context.Canceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := m.fail(tt.ctx, "stat", "companies/c/asset/f", tt.err)
			if !errors.Is(got, tt.want) {
				t.Errorf("fail = %v, want %v", got, tt.want)
			}
		})
	}

	// The original error stays in the chain for the logs.
	denied := minio.ErrorResponse{Code: minio.AccessDenied, StatusCode: 403}
	var resp minio.ErrorResponse
	if !errors.As(m.fail(live, "put", "k", denied), &resp) || resp.Code != minio.AccessDenied {
		t.Error("the MinIO error is not kept in the chain")
	}
}

func TestToObjectInfo(t *testing.T) {
	mod := time.Date(2026, 12, 2, 10, 15, 0, 0, time.UTC)
	in := minio.ObjectInfo{
		Key: "k", Size: 42, ContentType: "image/png", LastModified: mod,
		Metadata: http.Header{"X-Amz-Server-Side-Encryption": {"AES256"}},
	}
	got := toObjectInfo(in)
	want := ObjectInfo{Key: "k", Size: 42, ContentType: "image/png", ModTime: mod, Encryption: "AES256"}
	if got != want {
		t.Errorf("toObjectInfo = %+v, want %+v", got, want)
	}

	in.Metadata = nil
	in.Headers = http.Header{"X-Amz-Server-Side-Encryption": {"AES256"}}
	if got := toObjectInfo(in); !got.Encrypted() {
		t.Error("encryption from the raw headers was not read")
	}

	in.Headers = nil
	if got := toObjectInfo(in); got.Encrypted() {
		t.Errorf("object without SSE header reported encrypted: %+v", got)
	}
}

// slowSource is an endless source that counts its reads.
type slowSource struct{ reads atomic.Int64 }

func (s *slowSource) Read(p []byte) (int, error) {
	s.reads.Add(1)
	time.Sleep(time.Millisecond)
	n := min(len(p), 1024)
	clear(p[:n])
	return n, nil
}

// When the server answers an error before it has read the whole body, the
// HTTP transport is still sending it when PutObject returns. Put must not let
// it read the source (the request body of the caller) after it has returned.
func TestPutStopsReadingSourceWhenItReturns(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		// Reading the start of the body makes the client send it (the upload
		// uses "Expect: 100-continue"); the rest is left unread.
		if _, err := io.CopyN(io.Discard, r.Body, 16<<10); err != nil {
			t.Errorf("fake server: read the start of the body: %v", err)
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>denied</Message></Error>`)
	}))
	defer srv.Close()
	m, err := NewMinIO(MinIOConfig{
		Endpoint: strings.TrimPrefix(srv.URL, "http://"), AccessKey: "file-service", SecretKey: "s", Bucket: "bucket",
	})
	if err != nil {
		t.Fatalf("NewMinIO: %v", err)
	}

	for range 5 {
		const size = 4 << 20 // one request, sent slowly
		src := &slowSource{}
		if err := m.Put(context.Background(), "k", src, size, "image/png"); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("Put = %v, want ErrUnavailable", err)
		}
		after := src.reads.Load()
		if after == 0 || requests.Load() == 0 {
			t.Fatalf("the upload did not reach the server (%d reads, %d requests): the test proves nothing", after, requests.Load())
		}
		time.Sleep(50 * time.Millisecond)
		if got := src.reads.Load(); got != after {
			t.Fatalf("the source was read %d times after Put returned", got-after)
		}
	}
}

func TestSourceReaderClose(t *testing.T) {
	src := &sourceReader{r: strings.NewReader("abc"), size: 5}
	if _, err := io.ReadAll(src); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short source: %v, want io.ErrUnexpectedEOF", err)
	}
	if err := src.close(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("close = %v, want the first source error", err)
	}
	if n, err := src.Read(make([]byte, 1)); n != 0 || !errors.Is(err, errSourceClosed) {
		t.Errorf("read after close = %d, %v", n, err)
	}
}
