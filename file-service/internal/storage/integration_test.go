//go:build integration

// Integration tests against the dev MinIO (make dev-up). They connect as the
// file-service user, so they also check its policy (D14). Run with:
//
//	make dev-up && make test-integration
//
// which reads the generated deploy/minio/dev.env and sets:
//
//	FS_TEST_MINIO_ENDPOINT      host:port of MinIO, plain HTTP (e.g. 127.0.0.1:9000)
//	FS_TEST_MINIO_ACCESS_KEY    access key of the file-service user
//	FS_TEST_MINIO_SECRET_KEY    its secret key
//	FS_TEST_MINIO_BUCKET        optional, default brightfield-files
//	FS_TEST_MINIO_OTHER_BUCKET  optional, default brightfield-other (created by the dev init only)
package storage_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/encrypt"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
)

func testConfig(t *testing.T) storage.MinIOConfig {
	t.Helper()
	cfg := storage.MinIOConfig{
		Endpoint:  os.Getenv("FS_TEST_MINIO_ENDPOINT"),
		AccessKey: os.Getenv("FS_TEST_MINIO_ACCESS_KEY"),
		SecretKey: os.Getenv("FS_TEST_MINIO_SECRET_KEY"),
		Bucket:    envOr("FS_TEST_MINIO_BUCKET", "brightfield-files"),
		UseTLS:    false, // like inside the Docker network (§7.1 FS_MINIO_USE_TLS=false)
	}
	if cfg.Endpoint == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		t.Skip("FS_TEST_MINIO_ENDPOINT, FS_TEST_MINIO_ACCESS_KEY or FS_TEST_MINIO_SECRET_KEY not set: run make dev-up, then make test-integration")
	}
	return cfg
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func newStore(t *testing.T, cfg storage.MinIOConfig) *storage.MinIO {
	t.Helper()
	s, err := storage.NewMinIO(cfg)
	if err != nil {
		t.Fatalf("NewMinIO: %v", err)
	}
	return s
}

// rawClient is a plain minio-go client with the service user's credentials, to
// do what the adapter never does (write without SSE, create a bucket...).
func rawClient(t *testing.T, cfg storage.MinIOConfig) *minio.Client {
	t.Helper()
	c, err := minio.New(cfg.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: cfg.UseTLS,
		Region: "us-east-1",
	})
	if err != nil {
		t.Fatalf("minio.New: %v", err)
	}
	return c
}

func TestIntegrationContract(t *testing.T) {
	cfg := testConfig(t)
	runContract(t, newStore(t, cfg), uniquePrefix("integration"))
}

// Plan step 1.3: SSE-S3 must work over plain HTTP between the service and
// MinIO (no TLS inside the Docker network). minio-go refuses only SSE-C
// without TLS; this checks that the server accepts SSE-S3 and reports it (E7).
func TestIntegrationSSES3OverPlainHTTP(t *testing.T) {
	cfg := testConfig(t)
	if cfg.UseTLS {
		t.Fatal("this test must use plain HTTP")
	}
	s := newStore(t, cfg)
	ctx := context.Background()
	key := uniquePrefix("sse") + "/object"
	data := []byte("encrypted at rest")
	if err := s.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "text/plain"); err != nil {
		t.Fatalf("Put with SSE-S3 over plain HTTP: %v", err)
	}
	t.Cleanup(func() { _ = s.Remove(context.Background(), key) })

	info, err := s.Stat(ctx, key)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Encryption != storage.EncryptionSSES3 {
		t.Fatalf("Encryption = %q, want %q", info.Encryption, storage.EncryptionSSES3)
	}
	rc, openInfo, err := s.Open(ctx, key)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	closeOrFail(t, rc)
	if openInfo.Encryption != storage.EncryptionSSES3 {
		t.Errorf("Open reports Encryption = %q, want %q", openInfo.Encryption, storage.EncryptionSSES3)
	}
	if got := readAll(t, s, key); got != string(data) {
		t.Errorf("content = %q, want %q", got, data)
	}
}

// D13 second layer: an object written without the SSE header (a forgotten
// option) is still encrypted, by the bucket default encryption of the init.
func TestIntegrationBucketDefaultEncryption(t *testing.T) {
	cfg := testConfig(t)
	c := rawClient(t, cfg)
	ctx := context.Background()
	key := uniquePrefix("default-sse") + "/object"
	data := []byte("no SSE header on this request")
	_, err := c.PutObject(ctx, cfg.Bucket, key, bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{ContentType: "text/plain"})
	if err != nil {
		t.Fatalf("PutObject without SSE: %v", err)
	}
	t.Cleanup(func() { _ = c.RemoveObject(context.Background(), cfg.Bucket, key, minio.RemoveObjectOptions{}) })

	info, err := c.StatObject(ctx, cfg.Bucket, key, minio.StatObjectOptions{})
	if err != nil {
		t.Fatalf("StatObject: %v", err)
	}
	if got := info.Metadata.Get(encrypt.SseGenericHeader); got != storage.EncryptionSSES3 {
		t.Errorf("SSE of an object written without header = %q, want %q (bucket default encryption)", got, storage.EncryptionSSES3)
	}
}

// D14: the service user may only read, write, delete and list its own bucket.
func TestIntegrationServiceUserLeastPrivilege(t *testing.T) {
	cfg := testConfig(t)
	c := rawClient(t, cfg)
	ctx := context.Background()
	other := envOr("FS_TEST_MINIO_OTHER_BUCKET", "brightfield-other")
	key := uniquePrefix("denied") + "/object"
	data := []byte("x")

	_, putErr := c.PutObject(ctx, other, key, bytes.NewReader(data), 1, minio.PutObjectOptions{})
	_, statErr := c.StatObject(ctx, other, key, minio.StatObjectOptions{})
	var listErr error
	for obj := range c.ListObjects(ctx, other, minio.ListObjectsOptions{MaxKeys: 1}) {
		listErr = obj.Err
		break
	}
	checks := map[string]error{
		"put in another bucket":          putErr,
		"stat in another bucket":         statErr,
		"list another bucket":            listErr,
		"delete in another bucket":       c.RemoveObject(ctx, other, key, minio.RemoveObjectOptions{}),
		"create a bucket":                c.MakeBucket(ctx, "brightfield-it-"+uniqueSuffix(), minio.MakeBucketOptions{}),
		"remove the bucket encryption":   c.RemoveBucketEncryption(ctx, cfg.Bucket),
		"delete its own bucket":          c.RemoveBucket(ctx, cfg.Bucket),
		"change its own bucket's policy": c.SetBucketPolicy(ctx, cfg.Bucket, ""),
	}
	for name, err := range checks {
		if code := minio.ToErrorResponse(err).Code; code != minio.AccessDenied {
			t.Errorf("%s: error %v (code %q), want AccessDenied", name, err, code)
		}
	}

	// The adapter pointed at another bucket is not ready.
	cfg.Bucket = other
	if err := newStore(t, cfg).Ping(ctx); !errors.Is(err, storage.ErrUnavailable) {
		t.Errorf("Ping on another bucket = %v, want ErrUnavailable", err)
	}
}

func TestIntegrationPingFailsCleanly(t *testing.T) {
	cfg := testConfig(t)
	ctx := context.Background()

	tests := map[string]func(*storage.MinIOConfig){
		"wrong endpoint": func(c *storage.MinIOConfig) { c.Endpoint = "127.0.0.1:1" },
		"wrong secret":   func(c *storage.MinIOConfig) { c.SecretKey = "not-the-secret-key" },
		"missing bucket": func(c *storage.MinIOConfig) { c.Bucket = "brightfield-missing-" + uniqueSuffix() },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			bad := cfg
			change(&bad)
			bad.PingTimeout = 2 * time.Second
			start := time.Now()
			err := newStore(t, bad).Ping(ctx)
			if !errors.Is(err, storage.ErrUnavailable) {
				t.Errorf("Ping = %v, want ErrUnavailable", err)
			}
			if d := time.Since(start); d > bad.PingTimeout+time.Second {
				t.Errorf("Ping took %v, want at most the ping timeout (%v)", d, bad.PingTimeout)
			}
		})
	}
}

func uniqueSuffix() string { return strconv.FormatInt(time.Now().UnixNano(), 10) }
