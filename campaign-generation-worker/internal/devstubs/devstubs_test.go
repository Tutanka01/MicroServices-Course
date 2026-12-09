package devstubs_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/client"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/devstubs"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// stub starts the stub and returns it with its URL.
func stub(t *testing.T) (*devstubs.Server, string) {
	t.Helper()
	s, err := devstubs.New(nil)
	require.NoError(t, err)
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, srv.URL
}

func requireCode(t *testing.T, err error, code domain.Code) {
	t.Helper()
	te, ok := errors.AsType[*domain.TaskError](err)
	require.True(t, ok, "want a *domain.TaskError, got %v", err)
	assert.Equal(t, code, te.Code, "error: %v", err)
}

// The worker's clients read every guideline of the fixtures, and get the
// errors of the plan for the others.
func TestGuidelines(t *testing.T) {
	_, url := stub(t)
	c, err := client.NewBestPractices(url, client.Options{})
	require.NoError(t, err)
	ctx := t.Context()

	for _, ch := range []domain.Channel{domain.ChannelLinkedIn, domain.ChannelInstagram, domain.ChannelTikTok, domain.ChannelWeb} {
		g, err := c.Guideline(ctx, ch, "v2")
		require.NoError(t, err, ch)
		assert.Equal(t, "v2", g.Version)
		assert.NotEmpty(t, g.Rules)
		assert.Len(t, g.Formats, 2, "limits for both text kinds of %s", ch)
	}
	g, err := c.Guideline(ctx, domain.ChannelLinkedIn, "v1")
	require.NoError(t, err, "an inactive version is still served")
	assert.Equal(t, 1300, g.Formats[domain.KindPost].MaxChars)

	_, err = c.Guideline(ctx, domain.ChannelLinkedIn, "v3")
	requireCode(t, err, domain.CodeInputNotFound)
	_, err = c.Guideline(ctx, domain.ChannelLinkedIn, "v9")
	requireCode(t, err, domain.CodeGuidelineVersionMismatch)
}

func TestProfiles(t *testing.T) {
	_, url := stub(t)
	c, err := client.NewAuthCompany(url, client.Options{})
	require.NoError(t, err)
	ctx := t.Context()

	p, err := c.Profile(ctx, "company_001", "brand_v3")
	require.NoError(t, err)
	assert.Equal(t, "Acme Pumps", p.Name)
	_, err = c.Profile(ctx, "company_001", "brand_v2")
	require.NoError(t, err, "an older version is still served")
	p, err = c.Profile(ctx, "company_002", "brand_v1")
	require.NoError(t, err)
	assert.Equal(t, "Northwind Coffee", p.Name)

	_, err = c.Profile(ctx, "company_002", "brand_v3")
	requireCode(t, err, domain.CodeInputNotFound)
	_, err = c.Profile(ctx, "company_404", "brand_v1")
	requireCode(t, err, domain.CodeInputNotFound)
	_, err = c.Profile(ctx, "company_003", "brand_v1")
	requireCode(t, err, domain.CodeTenantMismatch)
}

func upload(doc string) client.Upload {
	sum := sha256.Sum256([]byte(doc))
	return client.Upload{
		CompanyID: "company_001", CampaignID: "cmp_123", TaskID: "task_789_linkedin_post", Run: 1,
		Kind: client.FileKindAsset, Filename: "linkedin_post.md", ContentType: "text/markdown",
		Body: strings.NewReader(doc), Size: int64(len(doc)), SHA256: hex.EncodeToString(sum[:]),
	}
}

// Uploads are idempotent on (companyId, taskId, run, kind): a redelivered
// task gets the file stored first, and a new run stores a new file.
func TestUploadIsIdempotent(t *testing.T) {
	s, url := stub(t)
	c, err := client.NewFileService(url, client.Options{})
	require.NoError(t, err)
	ctx := t.Context()

	first, err := c.Upload(ctx, upload("# First\n"))
	require.NoError(t, err)
	assert.False(t, first.Replayed)
	assert.Regexp(t, `^file_[a-z2-7]{26}$`, first.FileID)

	again, err := c.Upload(ctx, upload("# Second, ignored\n"))
	require.NoError(t, err)
	assert.True(t, again.Replayed)
	assert.Equal(t, first.FileID, again.FileID)
	assert.Equal(t, first.SHA256, again.SHA256)

	nextRun := upload("# Run 2\n")
	nextRun.Run = 2
	other, err := c.Upload(ctx, nextRun)
	require.NoError(t, err)
	assert.NotEqual(t, first.FileID, other.FileID)

	files := s.Files()
	require.Len(t, files, 2)
	content, ok := s.Content(first.FileID)
	require.True(t, ok)
	assert.Equal(t, "# First\n", string(content))
	assert.Equal(t, "linkedin_post.md", files[0].Filename)
}

func TestDownload(t *testing.T) {
	_, url := stub(t)
	c, err := client.NewFileService(url, client.Options{})
	require.NoError(t, err)
	ctx := t.Context()
	stored, err := c.Upload(ctx, upload("# Post\n"))
	require.NoError(t, err)

	owner := client.Owner{CompanyID: "company_001", CampaignID: "cmp_123", TaskID: "task_789_linkedin_post"}
	content, err := c.Download(ctx, stored.FileID, owner, client.MaxAssetBytes)
	require.NoError(t, err)
	data, err := io.ReadAll(content.Body)
	require.NoError(t, err)
	require.NoError(t, content.Body.Close())
	assert.Equal(t, "# Post\n", string(data))
	assert.Equal(t, "text/markdown", content.ContentType)
	assert.Equal(t, stored.SHA256, content.SHA256)

	// The file of another company is "not found"; another task is a mismatch.
	_, err = c.Download(ctx, stored.FileID, client.Owner{CompanyID: "company_002"}, client.MaxAssetBytes)
	requireCode(t, err, domain.CodeInputNotFound)
	_, err = c.Download(ctx, stored.FileID, client.Owner{CompanyID: "company_001", TaskID: "task_other"}, client.MaxAssetBytes)
	requireCode(t, err, domain.CodeTenantMismatch)
	_, err = c.Download(ctx, "file_aaaaaaaaaaaaaaaaaaaaaaaaaa", owner, client.MaxAssetBytes)
	requireCode(t, err, domain.CodeInputNotFound)
}

// status sends a request to the stub and returns the status and the error code.
func status(t *testing.T, method, url string, header map[string]string, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	require.NoError(t, err)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	code := ""
	if i := strings.Index(string(raw), `"code":"`); i >= 0 {
		code = strings.SplitN(string(raw)[i+8:], `"`, 2)[0]
	}
	return resp.StatusCode, code
}

func TestFileServiceRules(t *testing.T) {
	_, url := stub(t)
	md := map[string]string{"Content-Type": "text/markdown"}
	asset := url + "/internal/v1/files?companyId=company_001&kind=asset&campaignId=cmp_1&taskId=task_1&run=1"
	tests := []struct {
		name   string
		url    string
		header map[string]string
		body   string
		status int
		code   string
	}{
		{"stored", asset, md, "# a", http.StatusCreated, ""},
		{"no run", strings.Replace(asset, "&run=1", "", 1), md, "# a", http.StatusBadRequest, "VALIDATION_ERROR"},
		{"unknown kind", strings.Replace(asset, "kind=asset", "kind=other", 1), md, "# a", http.StatusBadRequest, "VALIDATION_ERROR"},
		{"logo with labels", strings.Replace(asset, "kind=asset", "kind=logo", 1), map[string]string{"Content-Type": "image/png"}, "x", http.StatusBadRequest, "VALIDATION_ERROR"},
		{"type not allowed", strings.Replace(asset, "run=1", "run=2", 1), map[string]string{"Content-Type": "application/zip"}, "x", http.StatusUnsupportedMediaType, "UNSUPPORTED_FILE_TYPE"},
		{"empty", strings.Replace(asset, "run=1", "run=3", 1), md, "", http.StatusBadRequest, "VALIDATION_ERROR"},
		{
			"checksum", strings.Replace(asset, "run=1", "run=4", 1),
			map[string]string{"Content-Type": "text/markdown", "X-Content-SHA256": strings.Repeat("0", 64)}, "# a",
			http.StatusBadRequest, "CHECKSUM_MISMATCH",
		},
		{"forwarded", asset, map[string]string{"Content-Type": "text/markdown", "X-Forwarded-For": "10.0.0.1"}, "# a", http.StatusNotFound, "RESOURCE_NOT_FOUND"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, code := status(t, http.MethodPost, tt.url, tt.header, tt.body)
			assert.Equal(t, tt.status, got)
			assert.Equal(t, tt.code, code)
		})
	}

	got, code := status(t, http.MethodGet, url+"/internal/v1/guidelines/LINKEDIN?version=v2", map[string]string{"X-Forwarded-Host": "example.com"}, "")
	assert.Equal(t, http.StatusNotFound, got, "internal routes refuse requests that came through the gateway")
	assert.Equal(t, "RESOURCE_NOT_FOUND", code)
	got, _ = status(t, http.MethodGet, url+"/dev/files", nil, "")
	assert.Equal(t, http.StatusOK, got)
}
