package storage_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
)

// bigSize crosses the 16 MiB part size of minio-go, so the MinIO adapter
// sends it as a multipart upload.
const bigSize = 20<<20 + 12345

// runContract checks the behaviour every ObjectStore must have. It runs against
// the in-memory fake (unit tests) and against MinIO (integration tests). Keys
// are prefixed so several runs can share a bucket.
func runContract(t *testing.T, s storage.ObjectStore, prefix string) {
	ctx := context.Background()
	key := func(name string) string { return prefix + "/" + name }

	t.Run("put then stat", func(t *testing.T) {
		k := key("stat")
		data := []byte("# Hello\n")
		mustPut(t, s, k, data, "text/markdown")

		info, err := s.Stat(ctx, k)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if info.Key != k || info.Size != int64(len(data)) || info.ContentType != "text/markdown" {
			t.Errorf("Stat = %+v, want key %q, size %d, type text/markdown", info, k, len(data))
		}
		if info.ModTime.IsZero() || time.Since(info.ModTime) > time.Hour {
			t.Errorf("ModTime = %v, want about now", info.ModTime)
		}
		if info.Encryption != storage.EncryptionSSES3 || !info.Encrypted() {
			t.Errorf("Encryption = %q, want %q (SSE-S3, D13)", info.Encryption, storage.EncryptionSSES3)
		}
	})

	t.Run("empty content type is stored as octet-stream", func(t *testing.T) {
		k := key("no-type")
		mustPut(t, s, k, []byte{1, 2, 3}, "")
		info, err := s.Stat(ctx, k)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if info.ContentType != storage.DefaultContentType {
			t.Errorf("ContentType = %q, want %q", info.ContentType, storage.DefaultContentType)
		}
	})

	t.Run("multi-megabyte stream round trip with seek", func(t *testing.T) {
		k := key("big")
		// The source is generated on the fly: nothing holds the whole object.
		if err := s.Put(ctx, k, newPattern(bigSize), bigSize, "application/zip"); err != nil {
			t.Fatalf("Put: %v", err)
		}

		rc, info, err := s.Open(ctx, k)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer closeOrFail(t, rc)
		if info.Size != bigSize || info.ModTime.IsZero() || !info.Encrypted() {
			t.Fatalf("Open info = %+v, want size %d, a modification time and SSE", info, bigSize)
		}

		h := sha256.New()
		if n, err := io.Copy(h, rc); err != nil || n != bigSize {
			t.Fatalf("read %d bytes, err %v; want %d", n, err, bigSize)
		}
		want := sha256.New()
		_, _ = io.Copy(want, newPattern(bigSize))
		if !bytes.Equal(h.Sum(nil), want.Sum(nil)) {
			t.Fatal("content read back differs from the content written")
		}

		// What http.ServeContent does: size by seeking to the end, then a range.
		if end, err := rc.Seek(0, io.SeekEnd); err != nil || end != bigSize {
			t.Fatalf("Seek end = %d, %v; want %d", end, err, bigSize)
		}
		const off, n = 17<<20 + 3, 4096
		if pos, err := rc.Seek(off, io.SeekStart); err != nil || pos != off {
			t.Fatalf("Seek = %d, %v; want %d", pos, err, off)
		}
		got := make([]byte, n)
		if _, err := io.ReadFull(rc, got); err != nil {
			t.Fatalf("read after seek: %v", err)
		}
		if !bytes.Equal(got, patternAt(off, n)) {
			t.Error("bytes after seek differ from the content written")
		}
	})

	t.Run("serve content with a range", func(t *testing.T) {
		k := key("range")
		data := []byte("0123456789abcdefghij")
		mustPut(t, s, k, data, "text/plain")

		rc, info, err := s.Open(ctx, k)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer closeOrFail(t, rc)
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/download", nil)
		req.Header.Set("Range", "bytes=10-14")
		rec := httptest.NewRecorder()
		http.ServeContent(rec, req, "", info.ModTime, rc)

		if rec.Code != http.StatusPartialContent || rec.Body.String() != "abcde" {
			t.Errorf("ServeContent = %d %q, want 206 %q", rec.Code, rec.Body.String(), "abcde")
		}
		if got := rec.Header().Get("Content-Range"); got != "bytes 10-14/20" {
			t.Errorf("Content-Range = %q, want %q", got, "bytes 10-14/20")
		}
	})

	t.Run("put replaces an existing object", func(t *testing.T) {
		k := key("replace")
		mustPut(t, s, k, []byte("first version"), "text/plain")
		mustPut(t, s, k, []byte("second"), "text/markdown")
		if got := readAll(t, s, k); got != "second" {
			t.Errorf("content = %q, want %q", got, "second")
		}
	})

	t.Run("missing object", func(t *testing.T) {
		k := key("missing")
		if _, err := s.Stat(ctx, k); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Stat error = %v, want ErrNotFound", err)
		}
		rc, _, err := s.Open(ctx, k)
		if !errors.Is(err, storage.ErrNotFound) || rc != nil {
			t.Errorf("Open = %v, %v; want nil, ErrNotFound", rc, err)
		}
		if err := s.Remove(ctx, k); err != nil {
			t.Errorf("Remove of a missing object = %v, want nil", err)
		}
	})

	t.Run("remove", func(t *testing.T) {
		k := key("remove")
		mustPut(t, s, k, []byte("bye"), "text/plain")
		if err := s.Remove(ctx, k); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		if _, err := s.Stat(ctx, k); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Stat after Remove = %v, want ErrNotFound", err)
		}
		if err := s.Remove(ctx, k); err != nil {
			t.Errorf("second Remove = %v, want nil", err)
		}
	})

	t.Run("short source stores nothing", func(t *testing.T) {
		k := key("short")
		err := s.Put(ctx, k, bytes.NewReader([]byte("only 10 b.")), 20, "text/plain")
		if !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, storage.ErrUnavailable) {
			t.Errorf("Put error = %v, want io.ErrUnexpectedEOF and not ErrUnavailable", err)
		}
		if _, err := s.Stat(ctx, k); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Stat after a failed Put = %v, want ErrNotFound", err)
		}
	})

	t.Run("source error is returned as is", func(t *testing.T) {
		k := key("source-error")
		boom := errors.New("body too large")
		src := io.MultiReader(bytes.NewReader([]byte("some bytes")), errReader{boom})
		err := s.Put(ctx, k, src, 100, "text/plain")
		if !errors.Is(err, boom) || errors.Is(err, storage.ErrUnavailable) {
			t.Errorf("Put error = %v, want the source error and not ErrUnavailable", err)
		}
		if _, err := s.Stat(ctx, k); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Stat after a failed Put = %v, want ErrNotFound", err)
		}
	})

	t.Run("bytes after size are not stored", func(t *testing.T) {
		k := key("longer")
		if err := s.Put(ctx, k, bytes.NewReader([]byte("0123456789")), 4, "text/plain"); err != nil {
			t.Fatalf("Put: %v", err)
		}
		if got := readAll(t, s, k); got != "0123" {
			t.Errorf("content = %q, want %q", got, "0123")
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		k := key("canceled")
		err := s.Put(cctx, k, bytes.NewReader([]byte("x")), 1, "text/plain")
		if !errors.Is(err, context.Canceled) || errors.Is(err, storage.ErrUnavailable) {
			t.Errorf("Put error = %v, want context.Canceled and not ErrUnavailable", err)
		}
		if _, err := s.Stat(cctx, k); !errors.Is(err, context.Canceled) {
			t.Errorf("Stat error = %v, want context.Canceled", err)
		}
	})

	t.Run("negative size is refused", func(t *testing.T) {
		if err := s.Put(ctx, key("negative"), bytes.NewReader(nil), -1, "text/plain"); err == nil {
			t.Error("Put with size -1 succeeded, want an error")
		}
	})

	t.Run("ping", func(t *testing.T) {
		if err := s.Ping(ctx); err != nil {
			t.Errorf("Ping: %v", err)
		}
	})

	for _, name := range []string{"stat", "no-type", "big", "range", "replace", "longer"} {
		if err := s.Remove(ctx, key(name)); err != nil {
			t.Errorf("cleanup %s: %v", name, err)
		}
	}
}

func mustPut(t *testing.T, s storage.ObjectStore, key string, data []byte, contentType string) {
	t.Helper()
	if err := s.Put(context.Background(), key, bytes.NewReader(data), int64(len(data)), contentType); err != nil {
		t.Fatalf("Put %s: %v", key, err)
	}
}

func readAll(t *testing.T, s storage.ObjectStore, key string) string {
	t.Helper()
	rc, _, err := s.Open(context.Background(), key)
	if err != nil {
		t.Fatalf("Open %s: %v", key, err)
	}
	defer closeOrFail(t, rc)
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	return string(b)
}

func closeOrFail(t *testing.T, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

// pattern is a reader of size deterministic bytes, generated on the fly.
type pattern struct{ off, size int64 }

func newPattern(size int64) io.Reader { return &pattern{size: size} }

func (p *pattern) Read(b []byte) (int, error) {
	if p.off >= p.size {
		return 0, io.EOF
	}
	n := min(int64(len(b)), p.size-p.off)
	for i := range n {
		b[i] = patternByte(p.off + i)
	}
	p.off += n
	return int(n), nil
}

func patternByte(i int64) byte { return byte(i*7 + i/251) }

func patternAt(off, n int64) []byte {
	b := make([]byte, n)
	for i := range n {
		b[i] = patternByte(off + i)
	}
	return b
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// uniquePrefix returns a key prefix that does not collide between test runs.
func uniquePrefix(name string) string {
	return fmt.Sprintf("tests/%s-%d", name, time.Now().UnixNano())
}
