package client_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/client"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// guidelineV2 is an answer of best-practices (implementation plan §11), with
// a field the worker does not know.
const guidelineV2 = `{
  "channel": "LINKEDIN",
  "version": "v2",
  "active": false,
  "publishedAt": "2026-11-20T10:00:00Z",
  "rules": ["Open with a question", "One idea per paragraph"],
  "formatSpecifications": {
    "POST": {"maxChars": 3000, "minHashtags": 3, "maxHashtags": 5},
    "ARTICLE": {"minWords": 600, "maxWords": 1200}
  }
}`

// guidelineServer answers body to GET /internal/v1/guidelines/LINKEDIN?version=v2.
func guidelineServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkInternalRequest(t, r)
		if r.Method != http.MethodGet || r.URL.Path != "/internal/v1/guidelines/LINKEDIN" || r.URL.RawQuery != "version=v2" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGuideline(t *testing.T) {
	c, err := client.NewBestPractices(guidelineServer(t, guidelineV2).URL, testOptions(nil))
	require.NoError(t, err)
	ctx, logs := taskContext(t)

	g, err := c.Guideline(ctx, domain.ChannelLinkedIn, "v2")
	require.NoError(t, err, "an inactive (older) version is still served to a job that pinned it")
	assert.Equal(t, domain.Guideline{
		Channel: domain.ChannelLinkedIn,
		Version: "v2",
		Rules:   []string{"Open with a question", "One idea per paragraph"},
		Formats: map[domain.AssetKind]domain.FormatSpec{
			domain.KindPost:    {MaxChars: 3000, MinHashtags: 3, MaxHashtags: 5},
			domain.KindArticle: {MinWords: 600, MaxWords: 1200},
		},
	}, g)
	assert.NotContains(t, logs.String(), "Open with a question", "guideline content is never logged")
}

func TestGuidelineAnswerChecks(t *testing.T) {
	tests := []struct {
		name string
		body string
		code domain.Code
	}{
		{"another version", strings.Replace(guidelineV2, `"version": "v2"`, `"version": "v1"`, 1), domain.CodeGuidelineVersionMismatch},
		{"another channel", strings.Replace(guidelineV2, `"LINKEDIN"`, `"WEB"`, 1), domain.CodeGuidelineVersionMismatch},
		{"no version", strings.Replace(guidelineV2, `"version": "v2",`, ``, 1), domain.CodeGuidelineVersionMismatch},
		{"negative limit", strings.Replace(guidelineV2, `"maxChars": 3000`, `"maxChars": -1`, 1), domain.CodeDependencyUnavailable},
		{"inverted limits", strings.Replace(guidelineV2, `"minWords": 600`, `"minWords": 1600`, 1), domain.CodeDependencyUnavailable},
		{"not an integer", strings.Replace(guidelineV2, `"maxChars": 3000`, `"maxChars": "3000"`, 1), domain.CodeDependencyUnavailable},
		{"not JSON", `<html>` + secretInBody + `</html>`, domain.CodeDependencyUnavailable},
		{"over 1 MiB", `{"rules":["` + strings.Repeat("a", client.MaxJSONBytes) + `"]}`, domain.CodeInputTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := client.NewBestPractices(guidelineServer(t, tt.body).URL, testOptions(nil))
			require.NoError(t, err)
			ctx, logs := taskContext(t)
			_, err = c.Guideline(ctx, domain.ChannelLinkedIn, "v2")
			requireTaskError(t, err, tt.code, tt.code.Retryable())
			assert.NotContains(t, logs.String(), secretInBody)
		})
	}
}

// An answer without Content-Length is cut at the limit too.
func TestGuidelineOversizeStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		chunk := strings.Repeat("a", 64<<10)
		_, _ = io.WriteString(w, `{"rules":["`)
		for range 20 { // 1.25 MiB, flushed in chunks: no Content-Length
			_, _ = io.WriteString(w, chunk)
			w.(http.Flusher).Flush()
		}
		_, _ = io.WriteString(w, `"]}`)
	}))
	defer srv.Close()
	c, err := client.NewBestPractices(srv.URL, testOptions(nil))
	require.NoError(t, err)
	ctx, _ := taskContext(t)
	_, err = c.Guideline(ctx, domain.ChannelLinkedIn, "v2")
	requireTaskError(t, err, domain.CodeInputTooLarge, false)
}
