package store_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/store"
)

func openLog(t *testing.T, path string, opts ...store.Option) *store.TaskLog {
	t.Helper()
	l, err := store.Open(context.Background(), path, opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func newLog(t *testing.T, opts ...store.Option) *store.TaskLog {
	t.Helper()
	return openLog(t, filepath.Join(t.TempDir(), "generation.db"), opts...)
}

func env(attempt int) domain.Envelope {
	return domain.Envelope{TaskID: "task_1", Run: 1, Attempt: attempt, TaskType: domain.TaskTypeText}
}

func TestOpenRejectsURIPaths(t *testing.T) {
	for _, p := range []string{"", "/data/x.db?mode=ro", "/data/x#y"} {
		_, err := store.Open(context.Background(), p)
		assert.Error(t, err, p)
	}
}

func TestBeginDelivery(t *testing.T) {
	ctx := context.Background()
	l := newLog(t)

	e, err := l.BeginDelivery(ctx, env(1))
	require.NoError(t, err)
	assert.Equal(t, domain.StateInProgress, e.State)
	assert.Equal(t, 1, e.Attempt)
	assert.Equal(t, 1, e.Deliveries)
	assert.Equal(t, domain.TaskTypeText, e.TaskType)

	// Redelivery of the same attempt.
	e, err = l.BeginDelivery(ctx, env(1))
	require.NoError(t, err)
	assert.Equal(t, 2, e.Deliveries)

	// The attempt fails and is retried: the next attempt starts a new count.
	require.NoError(t, l.RecordRetryScheduled(ctx, "task_1", 1, 1))
	require.NoError(t, l.MarkRetryPublished(ctx, "task_1", 1, 1))
	e, err = l.BeginDelivery(ctx, env(2))
	require.NoError(t, err)
	assert.Equal(t, domain.LogEntry{
		TaskID: "task_1", Run: 1, TaskType: domain.TaskTypeText, Attempt: 2,
		State: domain.StateInProgress, Deliveries: 1, RetryPublished: false, UpdatedAt: e.UpdatedAt,
	}, e)

	// A stale copy of attempt 1 does not change the entry.
	stale, err := l.BeginDelivery(ctx, env(1))
	require.NoError(t, err)
	assert.Equal(t, 2, stale.Attempt)
	assert.Equal(t, 1, stale.Deliveries)

	// A final entry is returned unchanged, with its result.
	require.NoError(t, l.RecordFinal(ctx, "task_1", 1, 2, domain.StateSucceeded, []byte(`{"ok":true}`)))
	e, err = l.BeginDelivery(ctx, env(2))
	require.NoError(t, err)
	assert.Equal(t, domain.StateSucceeded, e.State)
	assert.Equal(t, 1, e.Deliveries)
	assert.JSONEq(t, `{"ok":true}`, string(e.Result))

	// A new run is a new entry.
	next := env(1)
	next.Run = 2
	e, err = l.BeginDelivery(ctx, next)
	require.NoError(t, err)
	assert.Equal(t, domain.StateInProgress, e.State)
	assert.Empty(t, e.Result)
}

func TestRecordConflicts(t *testing.T) {
	ctx := context.Background()
	l := newLog(t)
	_, err := l.BeginDelivery(ctx, env(1))
	require.NoError(t, err)

	require.NoError(t, l.RecordFinal(ctx, "task_1", 1, 1, domain.StateFailedFinal, []byte(`{}`)))
	assert.ErrorIs(t, l.RecordFinal(ctx, "task_1", 1, 1, domain.StateSucceeded, []byte(`{}`)), domain.ErrLogConflict)
	assert.ErrorIs(t, l.RecordRetryScheduled(ctx, "task_1", 1, 1), domain.ErrLogConflict)
	assert.ErrorIs(t, l.MarkRetryPublished(ctx, "task_1", 1, 1), domain.ErrLogConflict)
	assert.ErrorIs(t, l.RecordFinal(ctx, "task_9", 1, 1, domain.StateSucceeded, []byte(`{}`)), domain.ErrLogConflict)

	assert.Error(t, l.RecordFinal(ctx, "task_1", 1, 1, domain.StateInProgress, []byte(`{}`)), "not a final state")
	assert.Error(t, l.RecordFinal(ctx, "task_1", 1, 1, domain.StateSucceeded, nil), "empty result")
}

func TestRecordDeferral(t *testing.T) {
	ctx := context.Background()
	l := newLog(t)
	_, err := l.BeginDelivery(ctx, env(1))
	require.NoError(t, err)
	_, err = l.BeginDelivery(ctx, env(1))
	require.NoError(t, err)

	require.NoError(t, l.RecordDeferral(ctx, "task_1", 1, 1))
	e, _, err := l.Get(ctx, "task_1", 1)
	require.NoError(t, err)
	assert.Equal(t, 1, e.Deliveries, "the deferred delivery is no longer counted")
	assert.Equal(t, domain.StateInProgress, e.State, "the state does not change")

	require.NoError(t, l.RecordDeferral(ctx, "task_1", 1, 1))
	require.ErrorIs(t, l.RecordDeferral(ctx, "task_1", 1, 1), domain.ErrLogConflict, "never below zero")
	require.ErrorIs(t, l.RecordDeferral(ctx, "task_1", 1, 2), domain.ErrLogConflict, "another attempt")

	_, err = l.BeginDelivery(ctx, env(1))
	require.NoError(t, err)
	require.NoError(t, l.RecordFinal(ctx, "task_1", 1, 1, domain.StateSucceeded, []byte(`{}`)))
	require.ErrorIs(t, l.RecordDeferral(ctx, "task_1", 1, 1), domain.ErrLogConflict, "final run")
}

func TestPrune(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	l := newLog(t, store.WithClock(func() time.Time { return now }))

	_, err := l.BeginDelivery(ctx, env(1))
	require.NoError(t, err)
	n, err := l.Prune(ctx, now)
	require.NoError(t, err)
	assert.Zero(t, n, "an entry updated at the cutoff is kept")

	n, err = l.Prune(ctx, now.Add(time.Millisecond))
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	_, found, err := l.Get(ctx, "task_1", 1)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestPing(t *testing.T) {
	assert.NoError(t, newLog(t).Ping(context.Background()))
}

func TestWALMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generation.db")
	l := openLog(t, path)
	_, err := l.BeginDelivery(context.Background(), env(1))
	require.NoError(t, err)
	assert.FileExists(t, path+"-wal", "journal_mode(WAL) must be applied")
}

// Two handles on the same file stand for two replicas: concurrent deliveries
// are serialised, none is lost.
func TestSharedFileConcurrentDeliveries(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "generation.db")
	replicas := []*store.TaskLog{openLog(t, path), openLog(t, path)}

	const perReplica = 25
	var wg sync.WaitGroup
	for _, l := range replicas {
		for range perReplica {
			wg.Go(func() {
				_, err := l.BeginDelivery(ctx, env(1))
				assert.NoError(t, err)
			})
		}
	}
	wg.Wait()

	e, found, err := replicas[1].Get(ctx, "task_1", 1)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 2*perReplica, e.Deliveries)

	// Only one replica can record the final outcome.
	var wins int
	var mu sync.Mutex
	for i, l := range replicas {
		wg.Go(func() {
			err := l.RecordFinal(ctx, "task_1", 1, 1, domain.StateSucceeded, []byte{byte('0' + i)})
			if err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
				return
			}
			assert.ErrorIs(t, err, domain.ErrLogConflict)
		})
	}
	wg.Wait()
	assert.Equal(t, 1, wins)
}
