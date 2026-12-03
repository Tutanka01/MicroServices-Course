package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/encrypt"
)

// Default timeouts of the short MinIO calls (§7). Put and Open are bound to
// the caller's context (the HTTP request) instead.
const (
	DefaultOpTimeout   = 5 * time.Second // Stat, Remove
	DefaultPingTimeout = 2 * time.Second // readiness
)

// defaultRegion is the region of a MinIO server without MINIO_SITE_REGION.
// Setting it saves a GetBucketLocation call, which the least-privilege policy
// of the service user (D14) does not allow.
const defaultRegion = "us-east-1"

// maxRetries bounds the retries of minio-go on network errors (its default is
// 10). A request body is never retried anyway: it cannot be rewound.
const maxRetries = 3

// MinIOConfig configures the MinIO adapter.
type MinIOConfig struct {
	Endpoint  string // host:port, without scheme (e.g. minio:9000)
	AccessKey string
	SecretKey string
	Bucket    string // must already exist: the adapter never creates it (D14)
	UseTLS    bool
	Region    string // optional, default us-east-1

	OpTimeout   time.Duration // optional, default DefaultOpTimeout
	PingTimeout time.Duration // optional, default DefaultPingTimeout
}

// MinIO is the ObjectStore backed by a MinIO (S3) bucket. Every object is
// written with SSE-S3 (D13). It is safe for concurrent use.
type MinIO struct {
	client      *minio.Client
	bucket      string
	opTimeout   time.Duration
	pingTimeout time.Duration
}

var _ ObjectStore = (*MinIO)(nil)

// NewMinIO returns a MinIO adapter. It does not contact the server: use Ping.
func NewMinIO(cfg MinIOConfig) (*MinIO, error) {
	switch {
	case cfg.Endpoint == "":
		return nil, errors.New("storage: minio endpoint is required")
	case cfg.AccessKey == "" || cfg.SecretKey == "":
		return nil, errors.New("storage: minio access key and secret key are required")
	case cfg.Bucket == "":
		return nil, errors.New("storage: minio bucket is required")
	}
	if cfg.Region == "" {
		cfg.Region = defaultRegion
	}
	if cfg.OpTimeout <= 0 {
		cfg.OpTimeout = DefaultOpTimeout
	}
	if cfg.PingTimeout <= 0 {
		cfg.PingTimeout = DefaultPingTimeout
	}

	client, err := minio.New(cfg.Endpoint, &minio.Options{
		Creds:      credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:     cfg.UseTLS,
		Region:     cfg.Region,
		MaxRetries: maxRetries,
	})
	if err != nil {
		return nil, fmt.Errorf("storage: minio client: %w", err)
	}
	return &MinIO{
		client:      client,
		bucket:      cfg.Bucket,
		opTimeout:   cfg.OpTimeout,
		pingTimeout: cfg.PingTimeout,
	}, nil
}

// Put streams size bytes of r to the bucket with SSE-S3. Objects up to 16 MiB
// go in one request; larger ones are sent as a multipart upload, so the memory
// used is at most one part (16 MiB) per upload, whatever the object size.
func (m *MinIO) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if size < 0 {
		return errors.New("storage: put: the size must be known")
	}
	if contentType == "" {
		contentType = DefaultContentType
	}
	// The wrapper also hides io.ReaderAt and io.Seeker: minio-go then reads the
	// source sequentially, one part at a time.
	src := &sourceReader{r: io.LimitReader(r, size), size: size}
	_, err := m.client.PutObject(ctx, m.bucket, key, src, size, minio.PutObjectOptions{
		ContentType:          contentType,
		ServerSideEncryption: encrypt.NewSSE(),
	})
	// Stop the transport from reading r once Put has returned (see sourceReader).
	srcErr := src.close()
	if err == nil {
		return nil
	}
	if srcErr != nil {
		return fmt.Errorf("storage: put %s: read source: %w", key, srcErr)
	}
	return m.fail(ctx, "put", key, err)
}

// Open fetches the object description, then returns a reader that downloads
// the bytes on demand; Seek turns the next Read into a ranged GET.
func (m *MinIO) Open(ctx context.Context, key string) (io.ReadSeekCloser, ObjectInfo, error) {
	obj, err := m.client.GetObject(ctx, m.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, ObjectInfo{}, m.fail(ctx, "open", key, err)
	}
	info, err := obj.Stat() // first request: fails here if the object is missing
	if err != nil {
		_ = obj.Close()
		return nil, ObjectInfo{}, m.fail(ctx, "open", key, err)
	}
	return obj, toObjectInfo(info), nil
}

// Stat returns the object description, with a short timeout.
func (m *MinIO) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	tctx, cancel := context.WithTimeout(ctx, m.opTimeout)
	defer cancel()
	info, err := m.client.StatObject(tctx, m.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return ObjectInfo{}, m.fail(ctx, "stat", key, err)
	}
	return toObjectInfo(info), nil
}

// Remove deletes the object, with a short timeout. S3 answers 204 for a
// missing key; a NoSuchKey answer is accepted too.
func (m *MinIO) Remove(ctx context.Context, key string) error {
	tctx, cancel := context.WithTimeout(ctx, m.opTimeout)
	defer cancel()
	err := m.client.RemoveObject(tctx, m.bucket, key, minio.RemoveObjectOptions{})
	if err == nil {
		return nil
	}
	err = m.fail(ctx, "remove", key, err)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Ping checks that the bucket exists and that the credentials may list it.
func (m *MinIO) Ping(ctx context.Context) error {
	tctx, cancel := context.WithTimeout(ctx, m.pingTimeout)
	defer cancel()
	ok, err := m.client.BucketExists(tctx, m.bucket)
	if err != nil {
		return m.fail(ctx, "ping", m.bucket, err)
	}
	if !ok {
		return fmt.Errorf("storage: ping %s: %w: bucket does not exist", m.bucket, ErrUnavailable)
	}
	return nil
}

// fail classifies a MinIO error. ctx is the caller's context, not the one with
// the short timeout: when our own timeout expires, MinIO is too slow, which is
// ErrUnavailable; when the caller's context ends, it is not a storage problem.
func (m *MinIO) fail(ctx context.Context, op, key string, err error) error {
	switch {
	case isNotFound(err):
		return fmt.Errorf("storage: %s %s: %w", op, key, ErrNotFound)
	case ctx.Err() != nil:
		return fmt.Errorf("storage: %s %s: %w", op, key, context.Cause(ctx))
	default:
		return fmt.Errorf("storage: %s %s: %w: %w", op, key, ErrUnavailable, err)
	}
}

// isNotFound reports whether MinIO answered that the object does not exist. A
// missing bucket is a configuration problem, not a missing object.
func isNotFound(err error) bool {
	var resp minio.ErrorResponse
	if !errors.As(err, &resp) {
		return false
	}
	return resp.Code == minio.NoSuchKey ||
		(resp.StatusCode == http.StatusNotFound && resp.Code != minio.NoSuchBucket)
}

func toObjectInfo(info minio.ObjectInfo) ObjectInfo {
	sse := info.Metadata.Get(encrypt.SseGenericHeader)
	if sse == "" {
		sse = info.Headers.Get(encrypt.SseGenericHeader)
	}
	return ObjectInfo{
		Key:         info.Key,
		Size:        info.Size,
		ContentType: info.ContentType,
		ModTime:     info.LastModified,
		Encryption:  sse,
	}
}
