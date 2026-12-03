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

// profileV3 is an answer of auth-company (implementation plan §11): no tone,
// no values, and fields the prompt does not use.
const profileV3 = `{
  "companyId": "company_001",
  "version": "brand_v3",
  "current": false,
  "name": "Acme Pumps",
  "logoFileId": "file_k3j5mfrggzdfmztwq2lknnwg23",
  "colours": ["#0A3D62", "#F5F6FA"],
  "mission": "Move fluids with less energy.",
  "vision": "Every plant runs on efficient pumps.",
  "background": "Family company founded in 1987.",
  "updatedAt": "2026-11-30T09:00:00Z"
}`

// profileServer answers body to GET /internal/v1/companies/company_001/profile?version=brand_v3.
func profileServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkInternalRequest(t, r)
		if r.Method != http.MethodGet || r.URL.Path != "/internal/v1/companies/company_001/profile" ||
			r.URL.Query().Get("version") != "brand_v3" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestProfile(t *testing.T) {
	c, err := client.NewAuthCompany(profileServer(t, profileV3).URL, testOptions(nil))
	require.NoError(t, err)
	ctx, logs := taskContext(t)

	p, err := c.Profile(ctx, "company_001", "brand_v3")
	require.NoError(t, err, "an older (not current) version is still served to a job that pinned it")
	assert.Equal(t, domain.BrandProfile{
		CompanyID:  "company_001",
		Version:    "brand_v3",
		Name:       "Acme Pumps",
		Mission:    "Move fluids with less energy.",
		Vision:     "Every plant runs on efficient pumps.",
		Background: "Family company founded in 1987.",
	}, p)
	assert.NotContains(t, logs.String(), "Acme Pumps", "profile content is never logged")
}

func TestProfileAnswerChecks(t *testing.T) {
	tests := []struct {
		name string
		body string
		code domain.Code
	}{
		{"another company", strings.Replace(profileV3, `"company_001"`, `"company_002"`, 1), domain.CodeTenantMismatch},
		{"no company", strings.Replace(profileV3, `"companyId": "company_001",`, ``, 1), domain.CodeTenantMismatch},
		{"another version", strings.Replace(profileV3, `"brand_v3"`, `"brand_v2"`, 1), domain.CodeInputNotFound},
		{"no name", strings.Replace(profileV3, `"name": "Acme Pumps",`, ``, 1), domain.CodeDependencyUnavailable},
		{"not JSON", secretInBody, domain.CodeDependencyUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := client.NewAuthCompany(profileServer(t, tt.body).URL, testOptions(nil))
			require.NoError(t, err)
			ctx, logs := taskContext(t)
			_, err = c.Profile(ctx, "company_001", "brand_v3")
			requireTaskError(t, err, tt.code, tt.code.Retryable())
			if tt.code == domain.CodeTenantMismatch {
				assert.Contains(t, logs.String(), `"event":"tenant_mismatch"`)
			}
			assert.NotContains(t, logs.String(), secretInBody)
		})
	}
}

// IDs are escaped segment by segment; a segment that would change the route
// is refused before any call.
func TestProfilePathEscaping(t *testing.T) {
	var rawPath string
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		rawPath = r.URL.EscapedPath()
		http.NotFound(w, r)
	}))
	defer srv.Close()
	c, err := client.NewAuthCompany(srv.URL, testOptions(nil))
	require.NoError(t, err)
	ctx, _ := taskContext(t)

	_, err = c.Profile(ctx, "a/b?c#d", "v1&x=1")
	requireTaskError(t, err, domain.CodeInputNotFound, false)
	assert.Equal(t, "/internal/v1/companies/a%2Fb%3Fc%23d/profile", rawPath)

	for _, id := range []string{"", ".", ".."} {
		_, err = c.Profile(ctx, id, "v1")
		requireTaskError(t, err, domain.CodeInternalError, false)
	}
	assert.Equal(t, 1, calls)
}
