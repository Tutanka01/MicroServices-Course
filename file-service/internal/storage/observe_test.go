package storage_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
)

func TestWithErrorHookReportsUnavailableCallsOnly(t *testing.T) {
	ctx := context.Background()
	mem := storage.NewMemory()
	var reported []storage.Op
	s := storage.WithErrorHook(mem, func(op storage.Op) { reported = append(reported, op) })

	// Working calls and a missing object are not storage failures.
	if err := s.Put(ctx, "k", strings.NewReader("abc"), 3, "text/plain"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(ctx, "missing"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("Stat of a missing object: %v", err)
	}
	if _, _, err := s.Open(ctx, "missing"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("Open of a missing object: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Remove(cancelled, "k"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Remove with a cancelled context: %v", err)
	}
	if len(reported) != 0 {
		t.Fatalf("reported %v, want nothing", reported)
	}

	mem.SetUnavailable(true)
	_ = s.Put(ctx, "k2", strings.NewReader("abc"), 3, "text/plain")
	_, _, _ = s.Open(ctx, "k")
	_, _ = s.Stat(ctx, "k")
	_ = s.Remove(ctx, "k")
	_ = s.Ping(ctx)

	want := []storage.Op{storage.OpPut, storage.OpOpen, storage.OpStat, storage.OpRemove, storage.OpPing}
	if !slices.Equal(reported, want) {
		t.Errorf("reported %v, want %v", reported, want)
	}
}

func TestWithErrorHookWithoutHook(t *testing.T) {
	mem := storage.NewMemory()
	if got := storage.WithErrorHook(mem, nil); got != storage.ObjectStore(mem) {
		t.Error("a nil hook must return the store unchanged")
	}
}
