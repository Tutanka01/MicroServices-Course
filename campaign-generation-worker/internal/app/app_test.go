package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

func example(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", name))
	require.NoError(t, err)
	return raw
}

func TestDefaultHandlers(t *testing.T) {
	h := DefaultHandlers()
	tests := []struct {
		name     string
		taskType domain.TaskType
		body     []byte
		code     domain.Code
	}{
		{"valid text task", domain.TaskTypeText, example(t, "campaign.generation.requested.json"), domain.CodeInternalError},
		{"valid package task", domain.TaskTypePackaging, example(t, "campaign.package.requested.json"), domain.CodeInternalError},
		{"invalid text task", domain.TaskTypeText, []byte(`{"taskType":"TEXT_GENERATION"}`), domain.CodeInvalidMessage},
		{"invalid package task", domain.TaskTypePackaging, []byte(`{}`), domain.CodeInvalidMessage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assets, err := h[tt.taskType].Handle(context.Background(), tt.body)
			assert.Nil(t, assets)
			te, ok := errors.AsType[*domain.TaskError](err)
			require.True(t, ok)
			assert.Equal(t, tt.code, te.Code)
			assert.False(t, te.Retryable, "never retried: a retry cannot help")
		})
	}
}

type fakeAcknowledger struct {
	acks     int
	nacks    []bool // requeue flag of each nack
	multiple bool
}

func (f *fakeAcknowledger) Ack(_ uint64, multiple bool) error {
	f.acks++
	f.multiple = f.multiple || multiple
	return nil
}

func (f *fakeAcknowledger) Nack(_ uint64, multiple, requeue bool) error {
	f.nacks = append(f.nacks, requeue)
	f.multiple = f.multiple || multiple
	return nil
}

func (f *fakeAcknowledger) Reject(uint64, bool) error { return errors.New("not used") }

func TestDeliveryAck(t *testing.T) {
	f := &fakeAcknowledger{}
	a := deliveryAck{amqp.Delivery{Acknowledger: f, DeliveryTag: 7}}
	require.NoError(t, a.Ack())
	require.NoError(t, a.Nack(true))
	require.NoError(t, a.Nack(false))
	assert.Equal(t, 1, f.acks)
	assert.Equal(t, []bool{true, false}, f.nacks)
	assert.False(t, f.multiple, "a delivery is always settled alone")
}
