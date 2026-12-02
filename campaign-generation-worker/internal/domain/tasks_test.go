package domain_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// fixture returns a contract example (contracts/examples) after applying edit to its JSON tree.
func fixture(t *testing.T, name string, edit func(msg, input map[string]any)) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", name))
	require.NoError(t, err)
	if edit == nil {
		return raw
	}
	var msg map[string]any
	require.NoError(t, json.Unmarshal(raw, &msg))
	edit(msg, msg["input"].(map[string]any))
	out, err := json.Marshal(msg)
	require.NoError(t, err)
	return out
}

func requireCode(t *testing.T, err error, want domain.Code) *domain.TaskError {
	t.Helper()
	te, ok := errors.AsType[*domain.TaskError](err)
	require.Truef(t, ok, "want *TaskError, got %T: %v", err, err)
	assert.Equal(t, want, te.Code, te.Error())
	return te
}

func TestDecodeEnvelope(t *testing.T) {
	e, err := domain.DecodeEnvelope(fixture(t, "campaign.generation.requested.json", nil))
	require.NoError(t, err)
	assert.Equal(t, domain.Envelope{
		MessageID:     "msg_001",
		MessageType:   "campaign.generation.requested",
		SchemaVersion: "1.1",
		JobID:         "job_789",
		TaskID:        "task_789_linkedin_post",
		CampaignID:    "cmp_123",
		CompanyID:     "company_001",
		TaskType:      domain.TaskTypeText,
		Run:           1,
		Attempt:       1,
		CorrelationID: "c0a8-41f2-job_789",
	}, e)
}

func TestDecodeEnvelopeMalformed(t *testing.T) {
	tests := map[string][]byte{
		"not json":      []byte("not json"),
		"json array":    []byte(`[1, 2]`),
		"too large":     []byte(`{"pad":"` + strings.Repeat("a", domain.MaxBodyBytes) + `"}`),
		"run as string": fixture(t, "campaign.generation.requested.json", func(m, _ map[string]any) { m["run"] = "1" }),
		"no taskId":     fixture(t, "campaign.generation.requested.json", func(m, _ map[string]any) { delete(m, "taskId") }),
		"bad companyId": fixture(t, "campaign.generation.requested.json", func(m, _ map[string]any) { m["companyId"] = "../other" }),
		"long jobId":    fixture(t, "campaign.generation.requested.json", func(m, _ map[string]any) { m["jobId"] = strings.Repeat("j", 65) }),
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := domain.DecodeEnvelope(body)
			require.ErrorIs(t, err, domain.ErrMalformed)
		})
	}
}

func TestDecodeTextTask(t *testing.T) {
	task, err := domain.DecodeTextTask(fixture(t, "campaign.generation.requested.json", nil))
	require.NoError(t, err)
	assert.Equal(t, "task_789_linkedin_post", task.TaskID)
	assert.Equal(t, domain.ChannelLinkedIn, task.Input.Channel)
	assert.Equal(t, domain.KindPost, task.Input.AssetKind)
	assert.Equal(t, "brand_v3", task.Input.BrandProfileVersion)
	assert.Equal(t, "v2", task.Input.GuidelineVersion)
	require.NotNil(t, task.Input.Analysis)
	assert.Equal(t, []string{"30% lower energy use", "Drop-in replacement for the X100"}, task.Input.Analysis.KeyMessages)
}

func TestDecodeTextTaskAcceptsForwardCompatibleMessages(t *testing.T) {
	body := fixture(t, "campaign.generation.requested.json", func(m, in map[string]any) {
		m["schemaVersion"] = "1.2"
		m["futureField"] = true
		in["analysis"].(map[string]any)["newField"] = "x"
		delete(in["analysis"].(map[string]any), "tone")
	})
	_, err := domain.DecodeTextTask(body)
	require.NoError(t, err)
}

func TestDecodeTextTaskInvalid(t *testing.T) {
	tests := []struct {
		name string
		edit func(msg, input map[string]any)
		want domain.Code
	}{
		{"wrong task type", func(m, _ map[string]any) { m["taskType"] = "PACKAGING" }, domain.CodeInvalidMessage},
		{"schema version 2", func(m, _ map[string]any) { m["schemaVersion"] = "2.0" }, domain.CodeInvalidMessage},
		{"no messageId", func(m, _ map[string]any) { delete(m, "messageId") }, domain.CodeInvalidMessage},
		{"run 0", func(m, _ map[string]any) { m["run"] = 0 }, domain.CodeInvalidMessage},
		{"attempt 0", func(m, _ map[string]any) { m["attempt"] = 0 }, domain.CodeInvalidMessage},
		{"attempt 5", func(m, _ map[string]any) { m["attempt"] = 5 }, domain.CodeInvalidMessage},
		{"unknown channel", func(_, in map[string]any) { in["channel"] = "MYSPACE" }, domain.CodeInvalidMessage},
		{"kind of another channel", func(_, in map[string]any) { in["assetKind"] = "HASHTAGS" }, domain.CodeUnsupportedAssetKind},
		{"media kind", func(_, in map[string]any) { in["assetKind"] = "IMAGE" }, domain.CodeUnsupportedAssetKind},
		{"no guideline version", func(_, in map[string]any) { delete(in, "guidelineVersion") }, domain.CodeInvalidMessage},
		{"bad brand version", func(_, in map[string]any) { in["brandProfileVersion"] = "v3/../x" }, domain.CodeInvalidMessage},
		{"no analysis", func(_, in map[string]any) { delete(in, "analysis") }, domain.CodeInvalidMessage},
		{"blank summary", func(_, in map[string]any) { in["analysis"].(map[string]any)["summary"] = "  " }, domain.CodeInvalidMessage},
		{"no key messages", func(_, in map[string]any) { in["analysis"].(map[string]any)["keyMessages"] = []any{} }, domain.CodeInvalidMessage},
		{"wrong field type", func(_, in map[string]any) { in["channel"] = 3 }, domain.CodeInvalidMessage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := domain.DecodeTextTask(fixture(t, "campaign.generation.requested.json", tt.edit))
			te := requireCode(t, err, tt.want)
			assert.False(t, te.Retryable)
		})
	}
}

func TestDecodePackageTask(t *testing.T) {
	task, err := domain.DecodePackageTask(fixture(t, "campaign.package.requested.json", nil))
	require.NoError(t, err)
	assert.Equal(t, "Product Launch", task.Input.CampaignName)
	require.Len(t, task.Input.Assets, 2)

	delivered := task.Input.Assets[0]
	assert.Equal(t, domain.AssetSucceeded, delivered.Status)
	assert.Equal(t, "file_900", delivered.FileID)
	assert.Equal(t, int64(1834), delivered.SizeBytes)

	failed := task.Input.Assets[1]
	assert.Equal(t, domain.AssetFailed, failed.Status)
	require.NotNil(t, failed.Error)
	assert.Equal(t, "AI_PROVIDER_TIMEOUT", failed.Error.Code)
}

func TestDecodePackageTaskInvalid(t *testing.T) {
	asset := func(in map[string]any, i int) map[string]any {
		return in["assets"].([]any)[i].(map[string]any)
	}
	tests := map[string]func(msg, input map[string]any){
		"wrong task type":  func(m, _ map[string]any) { m["taskType"] = "TEXT_GENERATION" },
		"no campaign name": func(_, in map[string]any) { in["campaignName"] = "" },
		"long campaign name": func(_, in map[string]any) {
			in["campaignName"] = strings.Repeat("é", 201)
		},
		"no assets": func(_, in map[string]any) { in["assets"] = []any{} },
		"too many assets": func(_, in map[string]any) {
			assets := make([]any, domain.MaxPackageAssets+1)
			for i := range assets {
				a := map[string]any{}
				for k, v := range asset(in, 1) {
					a[k] = v
				}
				a["taskId"] = "task_" + strings.Repeat("x", i+1)
				assets[i] = a
			}
			in["assets"] = assets
		},
		"duplicate taskId": func(_, in map[string]any) { asset(in, 1)["taskId"] = asset(in, 0)["taskId"] },
		"bad asset taskId": func(_, in map[string]any) { asset(in, 0)["taskId"] = "../x" },
		"unknown status":   func(_, in map[string]any) { asset(in, 0)["status"] = "RUNNING" },
		"packaging asset":  func(_, in map[string]any) { asset(in, 0)["taskType"] = "PACKAGING" },
		"text kind not in catalogue": func(_, in map[string]any) {
			asset(in, 0)["assetKind"] = "VIDEO_SCRIPT"
		},
		"lowercase media kind":     func(_, in map[string]any) { asset(in, 1)["assetKind"] = "../video" },
		"succeeded without fileId": func(_, in map[string]any) { delete(asset(in, 0), "fileId") },
		"succeeded without size":   func(_, in map[string]any) { asset(in, 0)["sizeBytes"] = 0 },
		"succeeded without type":   func(_, in map[string]any) { delete(asset(in, 0), "contentType") },
		"no guideline version":     func(_, in map[string]any) { delete(asset(in, 1), "guidelineVersion") },
	}
	for name, edit := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := domain.DecodePackageTask(fixture(t, "campaign.package.requested.json", edit))
			_ = requireCode(t, err, domain.CodeInvalidMessage)
		})
	}
}

func TestValidCorrelationID(t *testing.T) {
	assert.True(t, domain.ValidCorrelationID("c0a8-41f2-job_789"))
	assert.True(t, domain.ValidCorrelationID("trace:1.2"))
	assert.False(t, domain.ValidCorrelationID(""))
	assert.False(t, domain.ValidCorrelationID("a b"))
	assert.False(t, domain.ValidCorrelationID(strings.Repeat("c", 129)))
}

func TestValidID(t *testing.T) {
	assert.True(t, domain.ValidID("file_k3j5ABC-9"))
	assert.False(t, domain.ValidID(""))
	assert.False(t, domain.ValidID("../etc"))
	assert.False(t, domain.ValidID(strings.Repeat("f", 65)))
}

func TestCatalogue(t *testing.T) {
	assert.True(t, domain.IsTextAsset(domain.ChannelTikTok, domain.KindCaption))
	assert.True(t, domain.IsTextAsset(domain.ChannelWeb, domain.KindMetaDescription))
	assert.False(t, domain.IsTextAsset(domain.ChannelWeb, domain.KindCaption))
	assert.False(t, domain.IsTextAsset("UNKNOWN", domain.KindPost))
	assert.False(t, domain.Channel("linkedin").Valid())
}
