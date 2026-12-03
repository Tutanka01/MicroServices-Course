package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"
)

// Op names an ObjectStore method, for failure injection in the Memory fake.
type Op string

// ObjectStore operations.
const (
	OpPut    Op = "put"
	OpOpen   Op = "open"
	OpStat   Op = "stat"
	OpRemove Op = "remove"
	OpPing   Op = "ping"
)

// Memory is an in-memory ObjectStore for tests. It follows the same contract as
// the MinIO adapter (objects are reported as SSE-S3 encrypted, modification
// times have a one-second precision like the HTTP Last-Modified header) and is
// safe for concurrent use.
//
// Failures can be injected with SetUnavailable and FailNext.
type Memory struct {
	mu          sync.Mutex
	objects     map[string]memObject
	unavailable bool
	failNext    map[Op][]error
	openReaders int
}

type memObject struct {
	data []byte // never modified once stored: readers share it
	info ObjectInfo
}

var _ ObjectStore = (*Memory)(nil)

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{objects: map[string]memObject{}, failNext: map[Op][]error{}}
}

// SetUnavailable makes every following call fail with ErrUnavailable (true)
// or work again (false), like a stopped and restarted MinIO.
func (m *Memory) SetUnavailable(down bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unavailable = down
}

// FailNext makes the next call of op fail with err (ErrUnavailable when err is
// nil), once. Several calls queue several failures. An injected Put failure
// happens before the source is read.
func (m *Memory) FailNext(op Op, err error) {
	if err == nil {
		err = ErrUnavailable
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failNext[op] = append(m.failNext[op], err)
}

// Keys returns the keys of the stored objects, sorted.
func (m *Memory) Keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := make([]string, 0, len(m.objects))
	for k := range m.objects {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Bytes returns a copy of the content of an object.
func (m *Memory) Bytes(key string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[key]
	return bytes.Clone(o.data), ok
}

// OpenReaders returns how many readers returned by Open are not closed yet.
func (m *Memory) OpenReaders() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.openReaders
}

// Put reads the whole source first, then stores the object, so a failed Put
// stores nothing (like MinIO).
func (m *Memory) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if size < 0 {
		return errors.New("storage: put: the size must be known")
	}
	if err := m.check(ctx, OpPut, key); err != nil {
		return err
	}
	if contentType == "" {
		contentType = DefaultContentType
	}

	src := &sourceReader{r: r, size: size}
	var buf bytes.Buffer
	_, err := io.CopyN(&buf, src, size)
	if srcErr := src.close(); srcErr != nil {
		return fmt.Errorf("storage: put %s: read source: %w", key, srcErr)
	}
	if err != nil {
		return fmt.Errorf("storage: put %s: read source: %w", key, err)
	}
	if err := ctx.Err(); err != nil { // the caller gave up during the transfer
		return fmt.Errorf("storage: put %s: %w", key, context.Cause(ctx))
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = memObject{
		data: buf.Bytes(),
		info: ObjectInfo{
			Key:         key,
			Size:        size,
			ContentType: contentType,
			ModTime:     time.Now().UTC().Truncate(time.Second),
			Encryption:  EncryptionSSES3,
		},
	}
	return nil
}

// Open returns a reader on a snapshot of the object.
func (m *Memory) Open(ctx context.Context, key string) (io.ReadSeekCloser, ObjectInfo, error) {
	if err := m.check(ctx, OpOpen, key); err != nil {
		return nil, ObjectInfo{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[key]
	if !ok {
		return nil, ObjectInfo{}, fmt.Errorf("storage: open %s: %w", key, ErrNotFound)
	}
	m.openReaders++
	return &memReader{Reader: bytes.NewReader(o.data), store: m}, o.info, nil
}

// Stat returns the object description.
func (m *Memory) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	if err := m.check(ctx, OpStat, key); err != nil {
		return ObjectInfo{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[key]
	if !ok {
		return ObjectInfo{}, fmt.Errorf("storage: stat %s: %w", key, ErrNotFound)
	}
	return o.info, nil
}

// Remove deletes the object; a missing object is not an error.
func (m *Memory) Remove(ctx context.Context, key string) error {
	if err := m.check(ctx, OpRemove, key); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}

// Ping fails only when a failure is injected.
func (m *Memory) Ping(ctx context.Context) error {
	return m.check(ctx, OpPing, "")
}

// check applies, in order: the caller's context, SetUnavailable, FailNext.
func (m *Memory) check(ctx context.Context, op Op, key string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("storage: %s %s: %w", op, key, context.Cause(ctx))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unavailable {
		return fmt.Errorf("storage: %s %s: %w", op, key, ErrUnavailable)
	}
	if queue := m.failNext[op]; len(queue) > 0 {
		m.failNext[op] = queue[1:]
		return fmt.Errorf("storage: %s %s: %w", op, key, queue[0])
	}
	return nil
}

// memReader is the reader returned by Memory.Open. Close is counted once.
type memReader struct {
	*bytes.Reader
	store  *Memory
	closed bool // guarded by store.mu
}

func (r *memReader) Close() error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if !r.closed {
		r.closed = true
		r.store.openReaders--
	}
	return nil
}
