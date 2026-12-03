package client_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/client"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

const fileID = "file_k3j5mfrggzdfmztwq2lknnwg23"

func markdownUpload(doc string) client.Upload {
	sum := sha256.Sum256([]byte(doc))
	return client.Upload{
		CompanyID:   "company_001",
		CampaignID:  "cmp_123",
		TaskID:      "task_789_linkedin_post",
		Run:         2,
		Kind:        client.FileKindAsset,
		Filename:    "linkedin_post.md",
		ContentType: "text/markdown",
		Body:        strings.NewReader(doc),
		Size:        int64(len(doc)),
		SHA256:      hex.EncodeToString(sum[:]),
	}
}

// storeServer checks an upload as file-service does and answers status with
// the stored file; edit changes the answer before it is sent.
func storeServer(t *testing.T, status int, edit func(map[string]any)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkInternalRequest(t, r)
		q := r.URL.Query()
		if r.Method != http.MethodPost || r.URL.Path != "/internal/v1/files" {
			http.NotFound(w, r)
			return
		}
		assert.Equal(t, "company_001", q.Get("companyId"))
		assert.Equal(t, "asset", q.Get("kind"))
		assert.Equal(t, "cmp_123", q.Get("campaignId"))
		assert.Equal(t, "task_789_linkedin_post", q.Get("taskId"))
		assert.Equal(t, "2", q.Get("run"))
		assert.Equal(t, "linkedin_post.md", q.Get("filename"))
		assert.Equal(t, "text/markdown", r.Header.Get("Content-Type"))
		assert.Empty(t, r.TransferEncoding, "raw body with a Content-Length, never chunked")
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.Equal(t, int64(len(body)), r.ContentLength)
		sum := sha256.Sum256(body)
		assert.Equal(t, hex.EncodeToString(sum[:]), r.Header.Get("X-Content-SHA256"))

		answer := map[string]any{
			"fileId": fileID, "companyId": q.Get("companyId"), "kind": q.Get("kind"),
			"contentType": "text/markdown", "sizeBytes": len(body), "sha256": hex.EncodeToString(sum[:]),
			"createdAt": "2026-12-03T10:15:00Z",
		}
		if edit != nil {
			edit(answer)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		require.NoError(t, json.NewEncoder(w).Encode(answer))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestUpload(t *testing.T) {
	for _, tt := range []struct {
		status   int
		replayed bool
	}{
		{http.StatusCreated, false},
		{http.StatusOK, true}, // idempotent replay: the file stored first
	} {
		t.Run(strconv.Itoa(tt.status), func(t *testing.T) {
			c, err := client.NewFileService(storeServer(t, tt.status, nil).URL, testOptions(nil))
			require.NoError(t, err)
			ctx, logs := taskContext(t)
			doc := "# Title\n\nBody of the post.\n"
			stored, err := c.Upload(ctx, markdownUpload(doc))
			require.NoError(t, err)
			sum := sha256.Sum256([]byte(doc))
			assert.Equal(t, client.StoredFile{
				FileID: fileID, CompanyID: "company_001", Kind: "asset", ContentType: "text/markdown",
				SizeBytes: int64(len(doc)), SHA256: hex.EncodeToString(sum[:]), Replayed: tt.replayed,
			}, stored)
			assert.NotContains(t, logs.String(), "Body of the post", "file content is never logged")
			assert.NotContains(t, logs.String(), "linkedin_post.md", "file names are never logged")
		})
	}
}

func TestUploadAnswerChecks(t *testing.T) {
	tests := []struct {
		name string
		edit func(map[string]any)
		code domain.Code
	}{
		{"another company", func(a map[string]any) { a["companyId"] = "company_002" }, domain.CodeTenantMismatch},
		{"another kind", func(a map[string]any) { a["kind"] = "package" }, domain.CodeDependencyUnavailable},
		{"no fileId", func(a map[string]any) { delete(a, "fileId") }, domain.CodeDependencyUnavailable},
		{"no size", func(a map[string]any) { a["sizeBytes"] = 0 }, domain.CodeDependencyUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := client.NewFileService(storeServer(t, http.StatusCreated, tt.edit).URL, testOptions(nil))
			require.NoError(t, err)
			ctx, logs := taskContext(t)
			_, err = c.Upload(ctx, markdownUpload("# Title\n"))
			requireTaskError(t, err, tt.code, tt.code.Retryable())
			if tt.code == domain.CodeTenantMismatch {
				assert.Contains(t, logs.String(), `"event":"tenant_mismatch"`)
			}
		})
	}
}

// Uploads the worker must never make are refused before any call.
func TestUploadRefusedBeforeTheCall(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer srv.Close()
	c, err := client.NewFileService(srv.URL, testOptions(nil))
	require.NoError(t, err)
	ctx, _ := taskContext(t)

	tooLarge := markdownUpload("x")
	tooLarge.Size = client.MaxAssetBytes + 1
	_, err = c.Upload(ctx, tooLarge)
	requireTaskError(t, err, domain.CodeInputTooLarge, false)

	for name, edit := range map[string]func(*client.Upload){
		"empty":        func(u *client.Upload) { u.Size = 0 },
		"unknown kind": func(u *client.Upload) { u.Kind = "logo" },
		"no run":       func(u *client.Upload) { u.Run = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			u := markdownUpload("x")
			edit(&u)
			_, err := c.Upload(ctx, u)
			requireTaskError(t, err, domain.CodeInternalError, false)
		})
	}
	assert.Zero(t, calls)
}

// contentServer serves fileID with the given ownership headers and body.
func contentServer(t *testing.T, header map[string]string, body string, chunked bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkInternalRequest(t, r)
		if r.Method != http.MethodGet || r.URL.Path != "/internal/v1/files/"+fileID+"/content" ||
			r.URL.Query().Get("companyId") != "company_001" {
			http.NotFound(w, r)
			return
		}
		for k, v := range header {
			w.Header().Set(k, v)
		}
		if !chunked {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var assetHeaders = map[string]string{
	"Content-Type":     "text/markdown",
	"X-Company-Id":     "company_001",
	"X-Campaign-Id":    "cmp_123",
	"X-Task-Id":        "task_789_linkedin_post",
	"X-Content-SHA256": strings.Repeat("ab", 32),
}

var assetOwner = client.Owner{CompanyID: "company_001", CampaignID: "cmp_123", TaskID: "task_789_linkedin_post"}

func TestDownload(t *testing.T) {
	c, err := client.NewFileService(contentServer(t, assetHeaders, "# Post\n", false).URL, testOptions(nil))
	require.NoError(t, err)
	ctx, _ := taskContext(t)

	content, err := c.Download(ctx, fileID, assetOwner, client.MaxAssetBytes)
	require.NoError(t, err)
	defer func() { _ = content.Body.Close() }()
	data, err := io.ReadAll(content.Body)
	require.NoError(t, err)
	assert.Equal(t, "# Post\n", string(data))
	assert.Equal(t, "text/markdown", content.ContentType)
	assert.Equal(t, int64(7), content.Size)
	assert.Equal(t, strings.Repeat("ab", 32), content.SHA256)
}

func TestDownloadOwnership(t *testing.T) {
	for _, header := range []string{"X-Company-Id", "X-Campaign-Id", "X-Task-Id"} {
		for name, value := range map[string]string{"another": "other_1", "missing": ""} {
			t.Run(header+"/"+name, func(t *testing.T) {
				h := map[string]string{}
				for k, v := range assetHeaders {
					h[k] = v
				}
				h[header] = value
				c, err := client.NewFileService(contentServer(t, h, "# Post\n", false).URL, testOptions(nil))
				require.NoError(t, err)
				ctx, logs := taskContext(t)
				_, err = c.Download(ctx, fileID, assetOwner, client.MaxAssetBytes)
				requireTaskError(t, err, domain.CodeTenantMismatch, false)
				assert.Contains(t, logs.String(), `"event":"tenant_mismatch"`)
			})
		}
	}

	// Campaign and task are only checked when the caller knows them.
	h := map[string]string{"X-Company-Id": "company_001"}
	c, err := client.NewFileService(contentServer(t, h, "# Post\n", false).URL, testOptions(nil))
	require.NoError(t, err)
	ctx, _ := taskContext(t)
	content, err := c.Download(ctx, fileID, client.Owner{CompanyID: "company_001"}, client.MaxAssetBytes)
	require.NoError(t, err)
	require.NoError(t, content.Body.Close())
}

func TestDownloadOverLimit(t *testing.T) {
	body := strings.Repeat("a", 2048)
	for _, chunked := range []bool{false, true} {
		t.Run("chunked="+strconv.FormatBool(chunked), func(t *testing.T) {
			c, err := client.NewFileService(contentServer(t, assetHeaders, body, chunked).URL, testOptions(nil))
			require.NoError(t, err)
			ctx, _ := taskContext(t)
			content, err := c.Download(ctx, fileID, assetOwner, 1024)
			if err == nil { // no Content-Length: found while reading
				_, err = io.ReadAll(content.Body)
				_ = content.Body.Close()
			}
			requireTaskError(t, err, domain.CodeInputTooLarge, false)
		})
	}
}
