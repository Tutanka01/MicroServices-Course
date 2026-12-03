package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/client"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/config"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/devstubs"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/metrics"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

func example(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", name))
	require.NoError(t, err)
	return raw
}

// handlerConfig is a configuration whose internal services are the dev stubs
// at stubURL, with a simulator that answers at once.
func handlerConfig(t *testing.T, stubURL string) config.Config {
	t.Helper()
	control := filepath.Join(t.TempDir(), "sim-control.json")
	require.NoError(t, os.WriteFile(control, []byte(`{"latencyMs": [0, 0]}`), 0o600))
	cfg, err := config.LoadFrom(map[string]string{
		"GW_AMQP_USER":          "generation-worker",
		"GW_AMQP_PASSWORD":      "amqp-pass-0123456789",
		"GW_BEST_PRACTICES_URL": stubURL,
		"GW_AUTH_COMPANY_URL":   stubURL,
		"GW_FILE_SERVICE_URL":   stubURL,
		"GW_SIM_CONTROL_FILE":   control,
	})
	require.NoError(t, err)
	return cfg
}

// devStubs starts the dev stubs of the internal services.
func devStubs(t *testing.T) (*devstubs.Server, string) {
	t.Helper()
	stub, err := devstubs.New(nil)
	require.NoError(t, err)
	srv := httptest.NewServer(stub)
	t.Cleanup(srv.Close)
	return stub, srv.URL
}

// textTask returns the example text task with the given fields of input replaced.
func textTask(t *testing.T, taskID string, input map[string]any) []byte {
	t.Helper()
	var msg map[string]any
	require.NoError(t, json.Unmarshal(example(t, "campaign.generation.requested.json"), &msg))
	msg["taskId"] = taskID
	in := msg["input"].(map[string]any)
	maps.Copy(in, input)
	body, err := json.Marshal(msg)
	require.NoError(t, err)
	return body
}

// Every text asset of the catalogue is generated with the dev stubs and the
// simulator, and stored once: the fixtures fit the simulator.
func TestTextHandlerWithDevStubs(t *testing.T) {
	stub, url := devStubs(t)
	handlers, err := newHandlers(handlerConfig(t, url), quietLogger, nil)
	require.NoError(t, err)
	h := handlers[domain.TaskTypeText]

	kinds := map[domain.Channel][]domain.AssetKind{
		domain.ChannelLinkedIn:  {domain.KindPost, domain.KindArticle},
		domain.ChannelInstagram: {domain.KindCaption, domain.KindHashtags},
		domain.ChannelTikTok:    {domain.KindVideoScript, domain.KindCaption},
		domain.ChannelWeb:       {domain.KindBlogArticle, domain.KindMetaDescription},
	}
	n := 0
	for channel, list := range kinds {
		for _, kind := range list {
			require.True(t, domain.IsTextAsset(channel, kind))
			t.Run(string(channel)+"/"+string(kind), func(t *testing.T) {
				taskID := strings.ToLower("task_789_" + string(channel) + "_" + string(kind))
				assets, err := h.Handle(t.Context(), textTask(t, taskID, map[string]any{"channel": channel, "assetKind": kind}))
				require.NoError(t, err)
				require.Len(t, assets, 1)
				assert.Equal(t, kind, assets[0].Kind)
				assert.Equal(t, "text/markdown", assets[0].ContentType)
				assert.Positive(t, assets[0].SizeBytes)

				content, ok := stub.Content(assets[0].FileID)
				require.True(t, ok, "the asset is stored in file-service")
				assert.Equal(t, assets[0].SizeBytes, int64(len(content)))
			})
			n++
		}
	}
	assert.Len(t, stub.Files(), n)

	// A redelivery of the same run gets the file stored first.
	body := textTask(t, "task_789_linkedin_post", map[string]any{})
	first, err := h.Handle(t.Context(), body)
	require.NoError(t, err)
	again, err := h.Handle(t.Context(), body)
	require.NoError(t, err)
	assert.Equal(t, first[0].FileID, again[0].FileID)
}

func TestTextHandlerErrorsWithDevStubs(t *testing.T) {
	_, url := devStubs(t)
	handlers, err := newHandlers(handlerConfig(t, url), quietLogger, nil)
	require.NoError(t, err)
	h := handlers[domain.TaskTypeText]

	tests := []struct {
		name  string
		input map[string]any
		code  domain.Code
	}{
		{"unknown brand profile version", map[string]any{"brandProfileVersion": "brand_v9"}, domain.CodeInputNotFound},
		{"unknown guideline version", map[string]any{"guidelineVersion": "v3"}, domain.CodeInputNotFound},
		{"guideline of another version", map[string]any{"guidelineVersion": "v9"}, domain.CodeGuidelineVersionMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := h.Handle(t.Context(), textTask(t, "task_789_errors", tt.input))
			te, ok := errors.AsType[*domain.TaskError](err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tt.code, te.Code)
		})
	}

	// company_003 is answered with the profile of company_002.
	var msg map[string]any
	require.NoError(t, json.Unmarshal(textTask(t, "task_789_tenant", map[string]any{"brandProfileVersion": "brand_v1"}), &msg))
	msg["companyId"] = "company_003"
	body, err := json.Marshal(msg)
	require.NoError(t, err)
	_, err = h.Handle(t.Context(), body)
	te, ok := errors.AsType[*domain.TaskError](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, domain.CodeTenantMismatch, te.Code)
}

// The text handler calls the provider through the circuit breaker, whose
// state and transitions are exported.
func TestBreakerWiredWithMetrics(t *testing.T) {
	_, url := devStubs(t)
	cfg := handlerConfig(t, url)
	require.NoError(t, os.WriteFile(cfg.LLM.SimControlFile, []byte(`{"latencyMs": [0, 0], "errorRate": 1, "errorType": "5xx"}`), 0o600))
	m := metrics.New(metrics.Build{}, nil)
	handlers, err := newHandlers(cfg, quietLogger, m)
	require.NoError(t, err)
	h := handlers[domain.TaskTypeText]

	for range llm.DefaultBreakerFailures {
		_, err := h.Handle(t.Context(), textTask(t, "task_789_breaker", map[string]any{}))
		te, ok := errors.AsType[*domain.TaskError](err)
		require.True(t, ok, "%v", err)
		require.Equal(t, domain.CodeAIProviderUnavailable, te.Code)
	}
	_, err = h.Handle(t.Context(), textTask(t, "task_789_breaker", map[string]any{}))
	te, ok := errors.AsType[*domain.TaskError](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, domain.CodeCircuitOpen, te.Code)

	families, err := m.Registry().Gather()
	require.NoError(t, err)
	seen := 0
	for _, f := range families {
		switch f.GetName() {
		case "gw_circuit_breaker_state":
			seen++
			assert.InDelta(t, 1, f.GetMetric()[0].GetGauge().GetValue(), 0, "open")
		case "gw_circuit_breaker_transitions_total":
			for _, mt := range f.GetMetric() {
				if mt.GetLabel()[0].GetValue() == "open" {
					seen++
					assert.InDelta(t, 1, mt.GetCounter().GetValue(), 0)
				}
			}
		}
	}
	assert.Equal(t, 2, seen)
}

func TestPackagingNotImplemented(t *testing.T) {
	handlers, err := newHandlers(handlerConfig(t, "http://file-service:8080"), quietLogger, nil)
	require.NoError(t, err)
	h := handlers[domain.TaskTypePackaging]
	tests := []struct {
		name string
		body []byte
		code domain.Code
	}{
		{"valid package task", example(t, "campaign.package.requested.json"), domain.CodeInternalError},
		{"invalid package task", []byte(`{}`), domain.CodeInvalidMessage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assets, err := h.Handle(context.Background(), tt.body)
			assert.Nil(t, assets)
			te, ok := errors.AsType[*domain.TaskError](err)
			require.True(t, ok)
			assert.Equal(t, tt.code, te.Code)
			assert.False(t, te.Retryable, "never retried: a retry cannot help")
		})
	}
}

func TestOpenAIProviderNotAvailableYet(t *testing.T) {
	cfg := handlerConfig(t, "http://file-service:8080")
	cfg.LLM.Provider = config.ProviderOpenAI
	_, err := newHandlers(cfg, quietLogger, nil)
	require.ErrorIs(t, err, errNotImplemented)
}

// The file kinds of task and client are the same strings.
func TestFileKinds(t *testing.T) {
	assert.Equal(t, client.FileKindAsset, string(task.FileKindAsset))
	assert.Equal(t, client.FileKindPackage, string(task.FileKindPackage))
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
