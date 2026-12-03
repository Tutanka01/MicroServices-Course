package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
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

// packageTask returns the example package task with the given assets.
func packageTask(t *testing.T, taskID string, assets ...map[string]any) []byte {
	t.Helper()
	var msg map[string]any
	require.NoError(t, json.Unmarshal(example(t, "campaign.package.requested.json"), &msg))
	msg["taskId"] = taskID
	msg["input"].(map[string]any)["assets"] = assets
	body, err := json.Marshal(msg)
	require.NoError(t, err)
	return body
}

// packageAsset is an asset of a package task: delivered when fileID is set.
func packageAsset(taskID string, taskType domain.TaskType, c domain.Channel, k domain.AssetKind, fileID, contentType string) map[string]any {
	a := map[string]any{
		"taskId": taskID, "taskType": taskType, "channel": c, "assetKind": k, "guidelineVersion": "v2", "status": "FAILED",
		"error": map[string]any{"code": "AI_PROVIDER_TIMEOUT", "message": "The generation provider did not respond in time."},
	}
	if fileID != "" {
		delete(a, "error")
		a["status"], a["fileId"], a["contentType"], a["sizeBytes"] = "SUCCEEDED", fileID, contentType, 1
	}
	return a
}

// openPackage returns the entries of a stored ZIP, by name.
func openPackage(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	out := map[string][]byte{}
	for _, f := range r.File {
		rc, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		out[f.Name] = b
	}
	return out
}

// Step 4.3 with the dev stubs: two text assets generated by the text handler
// and one image stored by a "media worker" are packaged with one failed asset
// and one delivered asset whose file is gone: 3 files and 2 missing.
func TestPackageHandlerWithDevStubs(t *testing.T) {
	stub, url := devStubs(t)
	m := metrics.New(metrics.Build{}, nil)
	handlers, err := newHandlers(handlerConfig(t, url), quietLogger, m)
	require.NoError(t, err)

	post, err := handlers[domain.TaskTypeText].Handle(t.Context(), textTask(t, "task_789_linkedin_post", map[string]any{}))
	require.NoError(t, err)
	article, err := handlers[domain.TaskTypeText].Handle(t.Context(),
		textTask(t, "task_789_linkedin_article", map[string]any{"assetKind": domain.KindArticle}))
	require.NoError(t, err)
	files, err := client.NewFileService(url, client.Options{})
	require.NoError(t, err)
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 100)...)
	image, err := files.Upload(t.Context(), client.Upload{
		CompanyID: "company_001", CampaignID: "cmp_123", TaskID: "task_789_linkedin_image", Run: 1,
		Kind: client.FileKindAsset, ContentType: "image/png", Body: bytes.NewReader(png), Size: int64(len(png)),
	})
	require.NoError(t, err)

	h := handlers[domain.TaskTypePackaging]
	body := packageTask(t, "task_789_package",
		packageAsset("task_789_linkedin_post", domain.TaskTypeText, domain.ChannelLinkedIn, domain.KindPost, post[0].FileID, "text/markdown"),
		packageAsset("task_789_linkedin_article", domain.TaskTypeText, domain.ChannelLinkedIn, domain.KindArticle, article[0].FileID, "text/markdown"),
		packageAsset("task_789_linkedin_image", domain.TaskTypeMedia, domain.ChannelLinkedIn, "IMAGE", image.FileID, "image/png"),
		packageAsset("task_789_tiktok_video", domain.TaskTypeMedia, domain.ChannelTikTok, "VIDEO", "", ""),
		packageAsset("task_789_web_blog_article", domain.TaskTypeText, domain.ChannelWeb, domain.KindBlogArticle,
			"file_aaaaaaaaaaaaaaaaaaaaaaaaaa", "text/markdown"), // never stored
	)
	assets, err := h.Handle(t.Context(), body)
	require.NoError(t, err)
	require.Len(t, assets, 1)
	assert.Equal(t, domain.KindPackage, assets[0].Kind)
	assert.Equal(t, "application/zip", assets[0].ContentType)

	var stored devstubs.FileInfo
	for _, f := range stub.Files() {
		if f.FileID == assets[0].FileID {
			stored = f
		}
	}
	assert.Equal(t, "package", stored.Kind)
	assert.Equal(t, "package_cmp_123_job_789.zip", stored.Filename)
	data, ok := stub.Content(assets[0].FileID)
	require.True(t, ok)
	entries := openPackage(t, data)
	require.Len(t, entries, 4, "3 files and the manifest")
	postContent, _ := stub.Content(post[0].FileID)
	assert.Equal(t, postContent, entries["linkedin/post.md"])
	assert.Equal(t, png, entries["linkedin/image.png"])
	assert.Contains(t, entries, "linkedin/article.md")

	var manifest task.Manifest
	require.NoError(t, json.Unmarshal(entries["manifest.json"], &manifest))
	assert.Equal(t, task.PackagePartiallySucceeded, manifest.Status)
	assert.Len(t, manifest.Delivered, 3)
	require.Len(t, manifest.Missing, 2)
	assert.Equal(t, "AI_PROVIDER_TIMEOUT", manifest.Missing[0].Error.Code)
	assert.Equal(t, "INPUT_NOT_FOUND", manifest.Missing[1].Error.Code)

	// A redelivery of the same run gets the package stored first.
	again, err := h.Handle(t.Context(), body)
	require.NoError(t, err)
	assert.Equal(t, assets, again)
	assert.Contains(t, scrapeMetrics(t, m), "gw_package_size_bytes_count 2")

	// All failed: a manifest-only package.
	failedOnly, err := h.Handle(t.Context(), packageTask(t, "task_790_package",
		packageAsset("task_790_tiktok_video", domain.TaskTypeMedia, domain.ChannelTikTok, "VIDEO", "", "")))
	require.NoError(t, err)
	data, _ = stub.Content(failedOnly[0].FileID)
	entries = openPackage(t, data)
	require.Len(t, entries, 1)
	require.NoError(t, json.Unmarshal(entries["manifest.json"], &manifest))
	assert.Equal(t, task.PackageFailed, manifest.Status)
}

func scrapeMetrics(t *testing.T, m *metrics.Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

func TestPackageHandlerRefusesInvalidTasks(t *testing.T) {
	handlers, err := newHandlers(handlerConfig(t, "http://file-service:8080"), quietLogger, nil)
	require.NoError(t, err)
	_, err = handlers[domain.TaskTypePackaging].Handle(context.Background(), []byte(`{}`))
	te, ok := errors.AsType[*domain.TaskError](err)
	require.True(t, ok)
	assert.Equal(t, domain.CodeInvalidMessage, te.Code)
	assert.False(t, te.Retryable)
}

func TestOpenAIProviderWired(t *testing.T) {
	cfg := handlerConfig(t, "http://file-service:8080")
	cfg.LLM.Provider = config.ProviderOpenAI
	_, err := newProvider(cfg, quietLogger)
	require.Error(t, err, "no key, no model")

	cfg.OpenAI.APIKey, cfg.OpenAI.Model = "sk-test-not-a-key", "gpt-test" // gitleaks:allow (fake key)
	p, err := newProvider(cfg, quietLogger)
	require.NoError(t, err)
	assert.Equal(t, "openai", p.Name())
	handlers, err := newHandlers(cfg, quietLogger, nil)
	require.NoError(t, err)
	assert.Len(t, handlers, 2)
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
