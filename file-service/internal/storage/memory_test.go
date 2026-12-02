package storage_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"testing"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
)

func TestMemoryContract(t *testing.T) {
	runContract(t, storage.NewMemory(), uniquePrefix("memory"))
}

func TestMemoryUnavailable(t *testing.T) {
	ctx := context.Background()
	m := storage.NewMemory()
	mustPut(t, m, "k", []byte("data"), "text/plain")

	m.SetUnavailable(true)
	_, _, openErr := m.Open(ctx, "k")
	_, statErr := m.Stat(ctx, "k")
	for name, err := range map[string]error{
		"put":    m.Put(ctx, "k2", bytes.NewReader([]byte("x")), 1, "text/plain"),
		"open":   openErr,
		"stat":   statErr,
		"remove": m.Remove(ctx, "k"),
		"ping":   m.Ping(ctx),
	} {
		if !errors.Is(err, storage.ErrUnavailable) {
			t.Errorf("%s while unavailable = %v, want ErrUnavailable", name, err)
		}
	}

	m.SetUnavailable(false)
	if err := m.Ping(ctx); err != nil {
		t.Errorf("Ping after recovery: %v", err)
	}
	if got := m.Keys(); !slices.Equal(got, []string{"k"}) {
		t.Errorf("Keys = %v, want [k]: nothing may change while unavailable", got)
	}
}

func TestMemoryFailNext(t *testing.T) {
	ctx := context.Background()
	m := storage.NewMemory()
	boom := errors.New("boom")
	m.FailNext(storage.OpPut, nil)
	m.FailNext(storage.OpPut, boom)

	src := bytes.NewReader([]byte("data"))
	if err := m.Put(ctx, "k", src, 4, "text/plain"); !errors.Is(err, storage.ErrUnavailable) {
		t.Errorf("first Put = %v, want ErrUnavailable (nil means ErrUnavailable)", err)
	}
	if src.Len() != 4 {
		t.Errorf("an injected Put failure read %d bytes of the source, want 0", 4-src.Len())
	}
	if err := m.Put(ctx, "k", src, 4, "text/plain"); !errors.Is(err, boom) {
		t.Errorf("second Put = %v, want the injected error", err)
	}
	if err := m.Put(ctx, "k", src, 4, "text/plain"); err != nil {
		t.Errorf("third Put = %v, want nil: failures are one-shot", err)
	}

	// A failure is consumed only by its own operation.
	m.FailNext(storage.OpRemove, nil)
	if _, err := m.Stat(ctx, "k"); err != nil {
		t.Errorf("Stat = %v, want nil: the failure was injected for remove", err)
	}
	if err := m.Remove(ctx, "k"); !errors.Is(err, storage.ErrUnavailable) {
		t.Errorf("Remove = %v, want ErrUnavailable", err)
	}
	if got, ok := m.Bytes("k"); !ok || string(got) != "data" {
		t.Errorf("Bytes = %q, %v; want the object kept after a failed Remove", got, ok)
	}
}

func TestMemoryOpenReaders(t *testing.T) {
	ctx := context.Background()
	m := storage.NewMemory()
	mustPut(t, m, "k", []byte("data"), "text/plain")

	r1, _, err := m.Open(ctx, "k")
	if err != nil {
		t.Fatal(err)
	}
	r2, _, err := m.Open(ctx, "k")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.OpenReaders(); got != 2 {
		t.Fatalf("OpenReaders = %d, want 2", got)
	}
	closeOrFail(t, r1)
	closeOrFail(t, r1) // a second Close does not count twice
	if got := m.OpenReaders(); got != 1 {
		t.Errorf("OpenReaders = %d, want 1", got)
	}
	closeOrFail(t, r2)
	if got := m.OpenReaders(); got != 0 {
		t.Errorf("OpenReaders = %d, want 0", got)
	}
}

// A reader keeps the content it was opened on, even if the object changes.
func TestMemoryReaderIsASnapshot(t *testing.T) {
	ctx := context.Background()
	m := storage.NewMemory()
	mustPut(t, m, "k", []byte("old"), "text/plain")
	r, _, err := m.Open(ctx, "k")
	if err != nil {
		t.Fatal(err)
	}
	defer closeOrFail(t, r)

	mustPut(t, m, "k", []byte("new content"), "text/plain")
	if err := m.Remove(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(r); string(got) != "old" {
		t.Errorf("read %q, want %q", got, "old")
	}
}

func TestMemoryBytesIsACopy(t *testing.T) {
	m := storage.NewMemory()
	mustPut(t, m, "k", []byte("data"), "text/plain")
	b, _ := m.Bytes("k")
	b[0] = 'X'
	if again, _ := m.Bytes("k"); string(again) != "data" {
		t.Errorf("stored content changed to %q through Bytes", again)
	}
	if _, ok := m.Bytes("missing"); ok {
		t.Error("Bytes of a missing key reported ok")
	}
}

// Run with -race: concurrent puts, reads and removes on shared keys.
func TestMemoryConcurrentUse(t *testing.T) {
	ctx := context.Background()
	m := storage.NewMemory()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			key := fmt.Sprintf("k%d", i%4)
			data := []byte(fmt.Sprintf("content %d", i))
			if err := m.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "text/plain"); err != nil {
				t.Errorf("Put: %v", err)
				return
			}
			if r, _, err := m.Open(ctx, key); err == nil {
				_, _ = io.Copy(io.Discard, r)
				_ = r.Close()
			}
			_, _ = m.Stat(ctx, key)
			_ = m.Keys()
			if i%5 == 0 {
				_ = m.Remove(ctx, key)
			}
		})
	}
	wg.Wait()
	if got := m.OpenReaders(); got != 0 {
		t.Errorf("OpenReaders = %d, want 0", got)
	}
}
