package task_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

// --- package fixtures (they extend contracts/examples/campaign.package.requested.json) ---

func delivered(taskID string, c domain.Channel, k domain.AssetKind, fileID, contentType string) map[string]any {
	taskType := domain.TaskTypeText
	if !domain.IsTextAsset(c, k) {
		taskType = domain.TaskTypeMedia
	}
	return map[string]any{
		"taskId": taskID, "taskType": taskType, "channel": c, "assetKind": k, "status": "SUCCEEDED",
		"fileId": fileID, "contentType": contentType, "sizeBytes": 100, "guidelineVersion": "v2",
	}
}

func failed(taskID string, c domain.Channel, k domain.AssetKind, errObj map[string]any) map[string]any {
	taskType := domain.TaskTypeText
	if !domain.IsTextAsset(c, k) {
		taskType = domain.TaskTypeMedia
	}
	m := map[string]any{
		"taskId": taskID, "taskType": taskType, "channel": c, "assetKind": k, "status": "FAILED",
		"guidelineVersion": "v4",
	}
	if errObj != nil {
		m["error"] = errObj
	}
	return m
}

// packageBody returns the package task fixture with the given assets.
func packageBody(t *testing.T, assets ...map[string]any) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", "campaign.package.requested.json"))
	require.NoError(t, err)
	m := decode(t, raw)
	m["input"].(map[string]any)["assets"] = assets
	out, err := json.Marshal(m)
	require.NoError(t, err)
	return out
}

// packageTask returns the decoded and validated package task with the given assets.
func packageTask(t *testing.T, assets ...map[string]any) domain.PackageTask {
	t.Helper()
	pt, err := domain.DecodePackageTask(packageBody(t, assets...))
	require.NoError(t, err)
	return pt
}

func timeoutError() map[string]any {
	return map[string]any{"code": "AI_PROVIDER_TIMEOUT", "message": "The generation provider did not respond in time."}
}

// --- tests ---

func TestPlanPackagePaths(t *testing.T) {
	pt := packageTask(t,
		delivered("task_789_linkedin_post", domain.ChannelLinkedIn, domain.KindPost, "file_1", "text/markdown"),
		delivered("task_789_tiktok_script", domain.ChannelTikTok, domain.KindVideoScript, "file_2", "text/markdown; charset=utf-8"),
		delivered("task_789_linkedin_image", domain.ChannelLinkedIn, "IMAGE", "file_3", "image/png"),
		delivered("task_789_tiktok_video", domain.ChannelTikTok, "VIDEO", "file_4", "video/mp4"),
		delivered("task_789_web_hero", domain.ChannelWeb, "IMAGE", "file_5", "IMAGE/JPEG"),
		delivered("task_789_web_hero_2", domain.ChannelWeb, "IMAGE", "file_6", "image/jpeg"),
		delivered("task_789_web_thumb", domain.ChannelWeb, "IMAGE", "file_7", "image/webp"),
		failed("task_789_insta_reel", domain.ChannelInstagram, "VIDEO", timeoutError()),
	)
	plan, err := task.PlanPackage(pt)
	require.NoError(t, err)
	require.Len(t, plan, 8)

	want := []struct{ path, contentType string }{
		{"linkedin/post.md", "text/markdown"},
		{"tiktok/video_script.md", "text/markdown"},
		{"linkedin/image.png", "image/png"},
		{"tiktok/video.mp4", "video/mp4"},
		{"web/image.jpg", "image/jpeg"},
		{"web/image_2.jpg", "image/jpeg"}, // same channel and kind: numbered in task order
		{"web/image.webp", "image/webp"},  // another extension: no clash
	}
	for i, w := range want {
		assert.Equal(t, w.path, plan[i].Path, "asset %d", i)
		assert.Equal(t, w.contentType, plan[i].ContentType, "asset %d", i)
		assert.Nil(t, plan[i].Missing, "asset %d", i)
		assert.Equal(t, pt.Input.Assets[i], plan[i].Asset)
	}
	assert.Empty(t, plan[7].Path, "a failed asset has no entry")
	require.NotNil(t, plan[7].Missing)
	assert.Equal(t, "AI_PROVIDER_TIMEOUT", plan[7].Missing.Error.Code)
}

func TestPlanPackageContentTypeNotAllowed(t *testing.T) {
	for _, ct := range []string{"application/zip", "text/html", "application/octet-stream", "not a type", "image/svg+xml"} {
		t.Run(ct, func(t *testing.T) {
			pt := packageTask(t, delivered("task_789_web_hero", domain.ChannelWeb, "IMAGE", "file_1", ct))
			plan, err := task.PlanPackage(pt)
			require.NoError(t, err)
			require.Len(t, plan, 1)
			assert.Empty(t, plan[0].Path)
			require.NotNil(t, plan[0].Missing)
			assert.Equal(t, &task.MissingError{
				Code:    string(domain.CodeUnsupportedAssetKind),
				Message: domain.CodeUnsupportedAssetKind.Message(),
			}, plan[0].Missing.Error)
		})
	}
}

func TestPlanPackageRefusesInconsistentTasks(t *testing.T) {
	tests := map[string][]map[string]any{
		"asset is the package task itself": {
			delivered("task_789_package", domain.ChannelLinkedIn, domain.KindPost, "file_1", "text/markdown"),
		},
		"two assets name the same file": {
			delivered("task_789_linkedin_post", domain.ChannelLinkedIn, domain.KindPost, "file_1", "text/markdown"),
			delivered("task_789_linkedin_article", domain.ChannelLinkedIn, domain.KindArticle, "file_1", "text/markdown"),
		},
	}
	for name, assets := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := task.PlanPackage(packageTask(t, assets...))
			te := taskErr(t, err)
			assert.Equal(t, domain.CodeInvalidMessage, te.Code)
			assert.False(t, te.Retryable)
		})
	}
}

func TestManifestStatus(t *testing.T) {
	post := delivered("task_789_linkedin_post", domain.ChannelLinkedIn, domain.KindPost, "file_1", "text/markdown")
	image := delivered("task_789_linkedin_image", domain.ChannelLinkedIn, "IMAGE", "file_2", "image/png")
	video := failed("task_789_tiktok_video", domain.ChannelTikTok, "VIDEO", timeoutError())
	caption := failed("task_789_insta_caption", domain.ChannelInstagram, domain.KindCaption, nil)

	tests := []struct {
		name          string
		assets        []map[string]any
		notFound      map[string]bool // delivered assets whose file is gone (404)
		want          task.PackageStatus
		wantDelivered int
		wantMissing   int
	}{
		{"every asset delivered", []map[string]any{post, image}, nil, task.PackageSucceeded, 2, 0},
		{"some failed", []map[string]any{post, video, image}, nil, task.PackagePartiallySucceeded, 2, 1},
		{"a file is gone", []map[string]any{post, image}, map[string]bool{"file_2": true}, task.PackagePartiallySucceeded, 1, 1},
		{"every asset failed", []map[string]any{video, caption}, nil, task.PackageFailed, 0, 2},
		{"failed and gone", []map[string]any{video, post}, map[string]bool{"file_1": true}, task.PackageFailed, 0, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pt := packageTask(t, tt.assets...)
			plan, err := task.PlanPackage(pt)
			require.NoError(t, err)
			b := task.NewManifestBuilder(pt, fixedNow)
			for _, p := range plan {
				switch {
				case p.Missing != nil:
					b.Miss(*p.Missing)
				case tt.notFound[p.Asset.FileID]:
					b.Miss(task.DemotedAsset(p.Asset, domain.CodeInputNotFound))
				default:
					b.Deliver(p, 42)
				}
			}
			m := b.Manifest()
			assert.Equal(t, tt.want, m.Status)
			assert.Len(t, m.Delivered, tt.wantDelivered)
			assert.Len(t, m.Missing, tt.wantMissing)
		})
	}
}

func TestManifestContent(t *testing.T) {
	pt := packageTask(t,
		delivered("task_789_linkedin_post", domain.ChannelLinkedIn, domain.KindPost, "file_1", "text/markdown"),
		failed("task_789_tiktok_video", domain.ChannelTikTok, "VIDEO", timeoutError()),
		delivered("task_789_linkedin_image", domain.ChannelLinkedIn, "IMAGE", "file_2", "image/png"),
		failed("task_789_insta_caption", domain.ChannelInstagram, domain.KindCaption, nil),
	)
	plan, err := task.PlanPackage(pt)
	require.NoError(t, err)
	b := task.NewManifestBuilder(pt, fixedNow)
	b.Deliver(plan[0], 1834)
	b.Miss(*plan[1].Missing)
	b.Miss(task.DemotedAsset(plan[2].Asset, domain.CodeInputNotFound)) // file gone
	b.Miss(*plan[3].Missing)

	data, err := b.Manifest().Encode()
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(string(data), "}\n"), "indented JSON ending with a newline")
	assert.JSONEq(t, `{
	  "schemaVersion": "1.0",
	  "campaign": {"id": "cmp_123", "name": "Product Launch"},
	  "job": {"id": "job_789"},
	  "generatedAt": "2026-12-02T10:15:30.123Z",
	  "brandProfileVersion": "brand_v3",
	  "status": "PARTIALLY_SUCCEEDED",
	  "delivered": [
	    {"path": "linkedin/post.md", "channel": "LINKEDIN", "assetKind": "POST", "taskId": "task_789_linkedin_post",
	     "guidelineVersion": "v2", "contentType": "text/markdown", "sizeBytes": 1834}
	  ],
	  "missing": [
	    {"channel": "TIKTOK", "assetKind": "VIDEO", "taskId": "task_789_tiktok_video", "guidelineVersion": "v4",
	     "error": {"code": "AI_PROVIDER_TIMEOUT", "message": "The generation provider did not respond in time."}},
	    {"channel": "LINKEDIN", "assetKind": "IMAGE", "guidelineVersion": "v2", "taskId": "task_789_linkedin_image",
	     "error": {"code": "INPUT_NOT_FOUND", "message": "A required input was not found."}},
	    {"channel": "INSTAGRAM", "assetKind": "CAPTION", "taskId": "task_789_insta_caption", "guidelineVersion": "v4"}
	  ]
	}`, string(data))
}

func TestManifestOnlyFailures(t *testing.T) {
	pt := packageTask(t, failed("task_789_tiktok_video", domain.ChannelTikTok, "VIDEO", timeoutError()))
	plan, err := task.PlanPackage(pt)
	require.NoError(t, err)
	b := task.NewManifestBuilder(pt, fixedNow)
	b.Miss(*plan[0].Missing)

	data, err := b.Manifest().Encode()
	require.NoError(t, err)
	m := decode(t, data)
	assert.Equal(t, "FAILED", m["status"])
	assert.Equal(t, []any{}, m["delivered"], "an empty list, never null")
	assert.Len(t, m["missing"], 1)
}

func TestManifestCapsTheReportedError(t *testing.T) {
	long := strings.Repeat("é", 600)
	pt := packageTask(t, failed("task_789_tiktok_video", domain.ChannelTikTok, "VIDEO", map[string]any{
		"code":    strings.Repeat("X", 100),
		"message": long + "\xff",
	}))
	plan, err := task.PlanPackage(pt)
	require.NoError(t, err)
	e := plan[0].Missing.Error
	require.NotNil(t, e)
	assert.Equal(t, 64, utf8.RuneCountInString(e.Code))
	assert.Equal(t, 500, utf8.RuneCountInString(e.Message))
	assert.True(t, utf8.ValidString(e.Message))
	assert.Equal(t, long[:1000], e.Message, "cut on a rune boundary")
}

func TestManifestHostileTextStaysData(t *testing.T) {
	// The campaign name and the reported error are message text: they are only
	// JSON-encoded in the manifest, never used in a path.
	raw := packageBody(t, failed("task_789_tiktok_video", domain.ChannelTikTok, "VIDEO",
		map[string]any{"code": "../../etc", "message": "<script>alert(1)</script>\n../../x"}))
	m := decode(t, raw)
	m["input"].(map[string]any)["campaignName"] = "../../evil\u0000name"
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	pt, err := domain.DecodePackageTask(raw)
	require.NoError(t, err)

	plan, err := task.PlanPackage(pt)
	require.NoError(t, err)
	b := task.NewManifestBuilder(pt, fixedNow)
	b.Miss(*plan[0].Missing)
	data, err := b.Manifest().Encode()
	require.NoError(t, err)
	assert.NotContains(t, string(data), "<script>", "HTML characters are escaped")
	assert.NotContains(t, string(data), "\x00")
	var back task.Manifest
	require.NoError(t, json.Unmarshal(data, &back))
	assert.Equal(t, "../../evil\u0000name", back.Campaign.Name, "kept as data")
}
