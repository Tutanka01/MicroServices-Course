package messaging_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/messaging"
)

func TestTasks(t *testing.T) {
	var tasks messaging.Tasks
	select {
	case <-tasks.Idle():
	default:
		t.Fatal("idle when no task ever ran")
	}

	release := make(chan struct{})
	started := make(chan struct{})
	tasks.Go(func() { close(started); <-release })
	<-started
	idle := tasks.Idle()
	assert.Equal(t, 1, tasks.Running())

	// A task may start while someone waits (two consumers share one Tasks).
	waited := make(chan struct{})
	go func() { tasks.Wait(); close(waited) }()
	second := make(chan struct{})
	tasks.Go(func() { <-second })
	assert.Equal(t, 2, tasks.Running())

	close(release)
	select {
	case <-idle:
		t.Fatal("not idle while the second task runs")
	default:
	}
	close(second)
	<-waited
	<-idle
	assert.Zero(t, tasks.Running())

	// Reusable after being idle.
	done := make(chan struct{})
	tasks.Go(func() { close(done) })
	<-done
	tasks.Wait()
}
