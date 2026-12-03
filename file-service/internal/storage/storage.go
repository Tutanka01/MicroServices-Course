// Package storage holds the object storage used for the bytes of the files
// (D4, D7): the ObjectStore interface, the MinIO adapter and an in-memory fake
// for the tests of the upper layers.
//
// Objects are always streamed (D2): Put reads its source while sending it, and
// Open returns a reader that fetches the bytes on demand, so a 200 MiB package
// is never held in memory.
package storage

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

// Errors returned by every ObjectStore. Test them with errors.Is.
var (
	// ErrNotFound means the object does not exist.
	ErrNotFound = errors.New("storage: object not found")
	// ErrUnavailable means the storage could not be used: network error,
	// timeout, server error, missing bucket or refused credentials. The caller
	// answers 503 and may retry later.
	ErrUnavailable = errors.New("storage: unavailable")
)

// EncryptionSSES3 is the value of ObjectInfo.Encryption for an object
// encrypted by the server with SSE-S3 (D13).
const EncryptionSSES3 = "AES256"

// DefaultContentType is stored when Put receives an empty content type.
const DefaultContentType = "application/octet-stream"

// ObjectInfo describes a stored object.
type ObjectInfo struct {
	Key         string
	Size        int64
	ContentType string
	ModTime     time.Time
	// Encryption is the server-side encryption reported by the storage
	// ("AES256" for SSE-S3), empty when the object is stored in clear.
	Encryption string
}

// Encrypted reports whether the storage says the object is encrypted at rest (E7).
func (i ObjectInfo) Encrypted() bool { return i.Encryption != "" }

// ObjectStore stores the bytes of the files. Keys come from domain.ObjectKey.
//
// Errors: ErrNotFound when the object does not exist, ErrUnavailable when the
// storage cannot be used. When the caller's context ends, the error wraps the
// context error instead (the caller gave up: not a storage problem). When the
// source of Put fails, the error wraps the source error as is (for example
// *http.MaxBytesError), so the caller can map it to the right answer.
type ObjectStore interface {
	// Put stores exactly size bytes read from r under key, encrypted at rest,
	// replacing any previous object. It streams r and never buffers the whole
	// object. If r ends before size bytes, Put fails with io.ErrUnexpectedEOF
	// and nothing is stored. Bytes after size are not read.
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error

	// Open returns a reader on the object, with its size and modification
	// time, ready for http.ServeContent (Range, HEAD). The reader is bound to
	// ctx and must be closed.
	Open(ctx context.Context, key string) (io.ReadSeekCloser, ObjectInfo, error)

	// Stat returns the description of the object.
	Stat(ctx context.Context, key string) (ObjectInfo, error)

	// Remove deletes the object. Removing a missing object is not an error.
	Remove(ctx context.Context, key string) error

	// Ping checks that the bucket is reachable with the configured credentials
	// (readiness probe).
	Ping(ctx context.Context) error
}

// errSourceClosed is returned by a sourceReader read after close.
var errSourceClosed = errors.New("storage: source closed")

// sourceReader wraps the source of a Put. It turns an early end of the source
// into io.ErrUnexpectedEOF and remembers the first source error, so Put can
// return it instead of a storage error.
//
// The HTTP transport may still be reading the source when the storage call
// returns (the server answered an error before the whole body was sent). Put
// therefore calls close before it returns: after that the source is never
// read again, so the caller is free to reuse or close it.
type sourceReader struct {
	mu     sync.Mutex
	r      io.Reader
	size   int64
	n      int64
	err    error
	closed bool
}

func (s *sourceReader) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, errSourceClosed
	}
	n, err := s.r.Read(p)
	s.n += int64(n)
	if errors.Is(err, io.EOF) && s.n < s.size {
		err = io.ErrUnexpectedEOF
	}
	if err != nil && !errors.Is(err, io.EOF) && s.err == nil {
		s.err = err
	}
	return n, err
}

// close stops every later read and returns the first source error, if any.
// It waits for a read in progress, so no read is running when it returns.
func (s *sourceReader) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return s.err
}
