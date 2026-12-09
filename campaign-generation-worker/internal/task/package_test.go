package task_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/store"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

// --- fakes ---

// sourceFile is a file held by fakeSource.
type sourceFile struct {
	content     []byte
	contentType string
	owner       task.FileOwner
	// sha256 is the X-Content-SHA256 header; "" means the real digest.
	sha256 string
	// unknownSize hides the Content-Length (-1).
	unknownSize bool
}

// fakeSource stands in for file-service downloads, with the checks of the
// client: owner (company → 404, campaign or task → TENANT_MISMATCH) and the
// announced size.
type fakeSource struct {
	mu     sync.Mutex
	files  map[string]sourceFile
	errs   map[string]error
	owners []task.FileOwner
	limits []int64
	open   int // bodies not closed yet
}

func newFakeSource() *fakeSource {
	return &fakeSource{files: map[string]sourceFile{}, errs: map[string]error{}}
}

// add stores a file of the fixture's company and campaign for taskID.
func (s *fakeSource) add(fileID, taskID, contentType string, content []byte) {
	s.files[fileID] = sourceFile{
		content: content, contentType: contentType,
		owner: task.FileOwner{CompanyID: "company_001", CampaignID: "cmp_123", TaskID: taskID},
	}
}

func (s *fakeSource) Download(ctx context.Context, fileID string, owner task.FileOwner, limit int64) (task.FileContent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.owners = append(s.owners, owner)
	s.limits = append(s.limits, limit)
	if err := ctx.Err(); err != nil {
		return task.FileContent{}, err
	}
	if err := s.errs[fileID]; err != nil {
		return task.FileContent{}, err
	}
	f, ok := s.files[fileID]
	if !ok || f.owner.CompanyID != owner.CompanyID {
		return task.FileContent{}, domain.NewError(domain.CodeInputNotFound, errors.New("status 404"))
	}
	if f.owner != owner {
		return task.FileContent{}, domain.NewError(domain.CodeTenantMismatch, errors.New("labels differ"))
	}
	size := int64(len(f.content))
	if size > limit && !f.unknownSize {
		return task.FileContent{}, domain.NewError(domain.CodeInputTooLarge, errors.New("too large"))
	}
	if f.unknownSize {
		size = -1
	}
	sum := f.sha256
	if sum == "" {
		d := sha256.Sum256(f.content)
		sum = hex.EncodeToString(d[:])
	}
	s.open++
	return task.FileContent{
		Body:        &closeCounter{Reader: bytes.NewReader(f.content), s: s},
		ContentType: f.contentType,
		Size:        size,
		SHA256:      sum,
	}, nil
}

type closeCounter struct {
	io.Reader
	s *fakeSource
}

func (c *closeCounter) Close() error {
	c.s.mu.Lock()
	c.s.open--
	c.s.mu.Unlock()
	return nil
}

type sizeRecorder struct{ sizes []int64 }

func (r *sizeRecorder) PackageStored(n int64) { r.sizes = append(r.sizes, n) }

// packageEnv is a package handler on fakes, writing its ZIP in tempDir.
type packageEnv struct {
	source  *fakeSource
	files   *fakeFiles
	sizes   *sizeRecorder
	tempDir string
}

func newPackageEnv(t *testing.T) *packageEnv {
	return &packageEnv{source: newFakeSource(), files: newFakeFiles(), sizes: &sizeRecorder{}, tempDir: t.TempDir()}
}

func (e *packageEnv) handler() task.PackageHandler {
	return task.PackageHandler{
		Files: e.files, Source: e.source, TempDir: e.tempDir, Observer: e.sizes,
		Now: func() time.Time { return fixedNow },
	}
}

// stored returns the uploaded ZIP and its manifest.
func (e *packageEnv) stored(t *testing.T) (map[string]*zip.File, task.Manifest) {
	t.Helper()
	e.files.mu.Lock()
	defer e.files.mu.Unlock()
	require.Len(t, e.files.bodies, 1, "one package uploaded")
	data := e.files.bodies[0]
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err, "the upload is a valid ZIP")
	files := map[string]*zip.File{}
	for _, f := range r.File {
		files[f.Name] = f
	}
	require.Contains(t, files, task.ManifestName)
	var m task.Manifest
	require.NoError(t, json.Unmarshal(entryContent(t, files[task.ManifestName]), &m))
	return files, m
}

var (
	postMD    = []byte("# Launch\n\nIs your plant paying too much for energy?\n")
	articleMD = []byte(strings.Repeat("A long article. ", 500))
	imagePNG  = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 4000)...)
)

// threeDelivered is the done-when of step 4.3: 3 delivered, 1 failed, 1
// delivered whose file is gone.
func threeDelivered(t *testing.T, e *packageEnv) []byte {
	e.source.add("file_post", "task_789_linkedin_post", "text/markdown", postMD)
	e.source.add("file_article", "task_789_linkedin_article", "text/markdown", articleMD)
	e.source.add("file_image", "task_789_linkedin_image", "image/png", imagePNG)
	return packageBody(t,
		delivered("task_789_linkedin_post", domain.ChannelLinkedIn, domain.KindPost, "file_post", "text/markdown"),
		delivered("task_789_linkedin_article", domain.ChannelLinkedIn, domain.KindArticle, "file_article", "text/markdown"),
		failed("task_789_tiktok_video", domain.ChannelTikTok, "VIDEO", timeoutError()),
		delivered("task_789_linkedin_image", domain.ChannelLinkedIn, "IMAGE", "file_image", "image/png"),
		delivered("task_789_web_blog_article", domain.ChannelWeb, domain.KindBlogArticle, "file_gone", "text/markdown"),
	)
}

// --- tests ---

func TestPackageHandlerPartialPackage(t *testing.T) {
	e := newPackageEnv(t)
	assets, err := e.handler().Handle(context.Background(), threeDelivered(t, e))
	require.NoError(t, err)

	files, m := e.stored(t)
	assert.Len(t, files, 4, "3 delivered files + the manifest")
	assert.Equal(t, postMD, entryContent(t, files["linkedin/post.md"]))
	assert.Equal(t, articleMD, entryContent(t, files["linkedin/article.md"]))
	assert.Equal(t, imagePNG, entryContent(t, files["linkedin/image.png"]))
	assert.Equal(t, zip.Deflate, files["linkedin/article.md"].Method)
	assert.Equal(t, zip.Store, files["linkedin/image.png"].Method, "media are stored as they are")

	assert.Equal(t, task.PackagePartiallySucceeded, m.Status)
	require.Len(t, m.Delivered, 3)
	for _, d := range m.Delivered {
		assert.Equal(t, int64(len(entryContent(t, files[d.Path]))), d.SizeBytes, d.Path)
	}
	require.Len(t, m.Missing, 2)
	assert.Equal(t, "task_789_tiktok_video", m.Missing[0].TaskID)
	assert.Equal(t, "AI_PROVIDER_TIMEOUT", m.Missing[0].Error.Code)
	assert.Equal(t, "task_789_web_blog_article", m.Missing[1].TaskID)
	assert.Equal(t, "INPUT_NOT_FOUND", m.Missing[1].Error.Code, "a file that is gone is demoted")

	u := e.files.uploads[0]
	assert.Equal(t, task.FileKindPackage, u.Kind)
	assert.Equal(t, "application/zip", u.ContentType)
	assert.Equal(t, "package_cmp_123_job_789.zip", u.Filename)
	assert.Equal(t, "task_789_package", u.TaskID)
	assert.Equal(t, 1, u.Run)
	assert.Equal(t, int64(len(e.files.bodies[0])), u.Size)
	sum := sha256.Sum256(e.files.bodies[0])
	assert.Equal(t, hex.EncodeToString(sum[:]), u.SHA256)

	require.Len(t, assets, 1)
	assert.Equal(t, domain.ResultAsset{
		FileID: "file_1", Kind: domain.KindPackage, ContentType: "application/zip", SizeBytes: u.Size,
	}, assets[0])
	assert.Equal(t, []int64{u.Size}, e.sizes.sizes)

	// Every file was asked for its company, campaign and own asset task.
	assert.Contains(t, e.source.owners, task.FileOwner{
		CompanyID: "company_001", CampaignID: "cmp_123", TaskID: "task_789_linkedin_image",
	})
	assert.Zero(t, e.source.open, "every download is closed")
	assert.Empty(t, tempFiles(t, e.tempDir), "temporary ZIP deleted")
}

func TestPackageHandlerAllFailed(t *testing.T) {
	e := newPackageEnv(t)
	body := packageBody(t,
		failed("task_789_tiktok_video", domain.ChannelTikTok, "VIDEO", timeoutError()),
		failed("task_789_linkedin_post", domain.ChannelLinkedIn, domain.KindPost, nil),
	)
	assets, err := e.handler().Handle(context.Background(), body)
	require.NoError(t, err)
	require.Len(t, assets, 1)

	files, m := e.stored(t)
	assert.Len(t, files, 1, "manifest-only ZIP (BR10)")
	assert.Equal(t, task.PackageFailed, m.Status)
	assert.Empty(t, m.Delivered)
	assert.Len(t, m.Missing, 2)
	assert.Empty(t, e.source.owners, "nothing downloaded")
}

func TestPackageHandlerLeavesOutFilesThatCannotBeTrusted(t *testing.T) {
	tests := map[string]struct {
		setup func(s *fakeSource)
		code  domain.Code
	}{
		"file of another campaign": {func(s *fakeSource) {
			f := s.files["file_image"]
			f.owner.CampaignID = "cmp_999"
			s.files["file_image"] = f
		}, domain.CodeTenantMismatch},
		"file of another task of the campaign": {func(s *fakeSource) {
			f := s.files["file_image"]
			f.owner.TaskID = "task_789_linkedin_post"
			s.files["file_image"] = f
		}, domain.CodeTenantMismatch},
		"file of another company": {func(s *fakeSource) {
			f := s.files["file_image"]
			f.owner.CompanyID = "company_002"
			s.files["file_image"] = f
		}, domain.CodeInputNotFound},
		"served with another content type": {func(s *fakeSource) {
			f := s.files["file_image"]
			f.contentType = "image/jpeg"
			s.files["file_image"] = f
		}, domain.CodeInvalidMessage},
		"announced over its limit": {func(s *fakeSource) {
			s.errs["file_image"] = domain.NewError(domain.CodeInputTooLarge, errors.New("Content-Length over limit"))
		}, domain.CodeInputTooLarge},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := newPackageEnv(t)
			e.source.add("file_post", "task_789_linkedin_post", "text/markdown", postMD)
			e.source.add("file_image", "task_789_linkedin_image", "image/png", imagePNG)
			tt.setup(e.source)
			body := packageBody(t,
				delivered("task_789_linkedin_post", domain.ChannelLinkedIn, domain.KindPost, "file_post", "text/markdown"),
				delivered("task_789_linkedin_image", domain.ChannelLinkedIn, "IMAGE", "file_image", "image/png"),
			)
			var logs bytes.Buffer
			ctx := logging.WithLogger(context.Background(), logging.New(&logs, logging.Options{}))
			_, err := e.handler().Handle(ctx, body)
			require.NoError(t, err, "the package still succeeds")

			files, m := e.stored(t)
			assert.NotContains(t, files, "linkedin/image.png", "never in the ZIP")
			assert.Len(t, files, 2)
			require.Len(t, m.Missing, 1)
			assert.Equal(t, string(tt.code), m.Missing[0].Error.Code)
			assert.Equal(t, tt.code.Message(), m.Missing[0].Error.Message)
			assert.Contains(t, logs.String(), `"assetTaskId":"task_789_linkedin_image"`)
			assert.Zero(t, e.source.open)
		})
	}
}

func TestPackageHandlerFailsTheAttempt(t *testing.T) {
	tests := map[string]struct {
		setup     func(e *packageEnv)
		code      domain.Code
		retryable bool
	}{
		"file-service unavailable": {func(e *packageEnv) {
			e.source.errs["file_image"] = domain.NewError(domain.CodeDependencyUnavailable, errors.New("status 503"))
		}, domain.CodeDependencyUnavailable, true},
		"download broken without a task error": {func(e *packageEnv) {
			e.source.errs["file_image"] = errors.New("connection reset")
		}, domain.CodeDependencyUnavailable, true},
		"bytes damaged on the way": {func(e *packageEnv) {
			f := e.source.files["file_image"]
			f.sha256 = strings.Repeat("0", 64)
			e.source.files["file_image"] = f
		}, domain.CodeDependencyUnavailable, true},
		"file over its limit while streaming": {func(e *packageEnv) {
			f := e.source.files["file_image"]
			f.unknownSize = true
			f.content = make([]byte, task.MaxPackageAssetBytes+1)
			e.source.files["file_image"] = f
		}, domain.CodeInputTooLarge, false},
		"upload refused": {func(e *packageEnv) {
			e.files.upload = func(context.Context, task.Upload) (task.StoredFile, error) {
				return task.StoredFile{}, domain.NewError(domain.CodeDependencyUnavailable, errors.New("status 409"))
			}
		}, domain.CodeDependencyUnavailable, true},
		"stored for another company": {func(e *packageEnv) {
			e.files.upload = func(_ context.Context, u task.Upload) (task.StoredFile, error) {
				return task.StoredFile{FileID: "file_x", CompanyID: "company_002", SizeBytes: u.Size}, nil
			}
		}, domain.CodeTenantMismatch, false},
		"invalid task": {func(e *packageEnv) {}, domain.CodeInvalidMessage, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := newPackageEnv(t)
			e.source.add("file_image", "task_789_linkedin_image", "image/png", imagePNG)
			tt.setup(e)
			body := packageBody(t, delivered("task_789_linkedin_image", domain.ChannelLinkedIn, "IMAGE", "file_image", "image/png"))
			if tt.code == domain.CodeInvalidMessage {
				body = []byte(`{"taskType": "PACKAGING"}`)
			}
			assets, err := e.handler().Handle(context.Background(), body)
			assert.Nil(t, assets)
			te := taskErr(t, err)
			assert.Equal(t, tt.code, te.Code)
			assert.Equal(t, tt.retryable, te.Retryable)
			assert.Zero(t, e.source.open, "every download is closed")
			assert.Empty(t, tempFiles(t, e.tempDir), "temporary ZIP deleted on failure too")
		})
	}
}

func TestPackageHandlerCancelled(t *testing.T) {
	e := newPackageEnv(t)
	body := threeDelivered(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := e.handler().Handle(ctx, body)
	require.ErrorIs(t, err, context.Canceled, "requeued, not failed")
	_, ok := errors.AsType[*domain.TaskError](err)
	assert.False(t, ok)
	assert.Zero(t, e.files.count(), "nothing uploaded")
	assert.Empty(t, tempFiles(t, e.tempDir))
}

func TestPackageHandlerReplayKeepsTheFirstFile(t *testing.T) {
	e := newPackageEnv(t)
	body := threeDelivered(t, e)
	first, err := e.handler().Handle(context.Background(), body)
	require.NoError(t, err)
	again, err := e.handler().Handle(context.Background(), body)
	require.NoError(t, err)
	assert.Equal(t, first, again, "same fileId on a redelivery (file-service idempotency)")
}

func TestPackageHandlerSizeBudget(t *testing.T) {
	e := newPackageEnv(t)
	e.source.add("file_post", "task_789_linkedin_post", "text/markdown", postMD)
	body := packageBody(t, delivered("task_789_linkedin_post", domain.ChannelLinkedIn, domain.KindPost, "file_post", "text/markdown"))
	_, err := e.handler().Handle(context.Background(), body)
	require.NoError(t, err)
	assert.Equal(t, []int64{task.MaxPackageAssetBytes}, e.source.limits, "one asset may use its whole limit")
}

// The package task processed end to end by the protocol: one task.succeeded
// with the PACKAGE asset, and no campaign name or asset error in the logs.
func TestPackageHandlerThroughTheProtocol(t *testing.T) {
	e := newPackageEnv(t)
	body := threeDelivered(t, e)
	m := decode(t, body)
	m["input"].(map[string]any)["campaignName"] = "Secret Launch Name"
	body, err := json.Marshal(m)
	require.NoError(t, err)

	l, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "generation.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	var logs bytes.Buffer
	pub := &fakePublisher{}
	proc := task.NewProcessor(task.Config{
		Log:       l,
		Publisher: pub,
		Handlers:  map[domain.TaskType]task.Handler{domain.TaskTypePackaging: e.handler()},
		Logger:    logging.New(&logs, logging.Options{Service: "generation-worker"}),
		Now:       func() time.Time { return fixedNow },
	})
	out := proc.Process(context.Background(), task.Delivery{Body: body, Ack: &fakeAck{}})
	require.Equal(t, task.OutcomeSucceeded, out)

	var result domain.Result
	require.NoError(t, json.Unmarshal(pub.results[len(pub.results)-1].msg.Body, &result))
	assert.Equal(t, domain.MessageTypeSucceeded, result.MessageType)
	require.Len(t, result.Assets, 1)
	assert.Equal(t, domain.KindPackage, result.Assets[0].Kind)
	assert.Contains(t, logs.String(), `"packageStatus":"PARTIALLY_SUCCEEDED"`)
	assert.NotContains(t, logs.String(), "Secret Launch Name")
	assert.NotContains(t, logs.String(), "did not respond in time", "asset errors stay in the manifest")
	assert.Empty(t, tempFiles(t, e.tempDir))
}
