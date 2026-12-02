package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var example = filepath.Join("..", "..", "contracts", "examples", "campaign.generation.requested.json")

func TestPrepare(t *testing.T) {
	body, msg, err := prepare(example, "task_dev_1", 3, 2)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(body, &decoded))
	assert.Equal(t, "task_dev_1", decoded["taskId"])
	assert.InDelta(t, 3, decoded["run"], 0)
	assert.InDelta(t, 2, decoded["attempt"], 0)
	assert.True(t, strings.HasPrefix(decoded["messageId"].(string), "msg_dev_"))
	assert.Equal(t, decoded["input"], msg["input"], "the rest of the message is kept")

	q, err := queueOf(msg)
	require.NoError(t, err)
	assert.Equal(t, "campaign.generation", q)
}

func TestRunUsageErrors(t *testing.T) {
	t.Setenv("GW_PUBLISH_AMQP_URL", "")
	var stdout, stderr bytes.Buffer
	assert.Equal(t, 2, run(nil, &stdout, &stderr))
	assert.Contains(t, stderr.String(), "-file is required")

	stderr.Reset()
	assert.Equal(t, 2, run([]string{"-file", example}, &stdout, &stderr))
	assert.Contains(t, stderr.String(), "GW_PUBLISH_AMQP_URL")
}

func TestQueueOfUnknownType(t *testing.T) {
	_, err := queueOf(map[string]any{"taskType": "BRIEF_ANALYSIS"})
	assert.Error(t, err)
	_, _, err = prepare(filepath.Join(t.TempDir(), "missing.json"), "", 0, 0)
	assert.ErrorIs(t, err, os.ErrNotExist)
}
