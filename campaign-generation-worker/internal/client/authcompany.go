package client

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
)

const routeProfile = "GET /internal/v1/companies/{companyId}/profile"

// AuthCompany reads the brand profiles of auth-company
// (GET /internal/v1/companies/{companyId}/profile?version=…). It implements
// task.Profiles.
type AuthCompany struct{ b *base }

// NewAuthCompany returns the client of auth-company at baseURL.
func NewAuthCompany(baseURL string, opts Options) (*AuthCompany, error) {
	b, err := newBase(DependencyAuthCompany, baseURL, opts)
	if err != nil {
		return nil, err
	}
	return &AuthCompany{b: b}, nil
}

// profileAnswer is the answer of auth-company. It also holds logoFileId,
// colours and updatedAt, which the prompt does not use, and no tone or values
// (not in SAD FR3). Unknown fields are ignored.
type profileAnswer struct {
	CompanyID string `json:"companyId"`
	Version   string `json:"version"`
	// Current is false for an older version: still valid for a job that pinned it (BR5).
	Current    *bool  `json:"current"`
	Name       string `json:"name"`
	Mission    string `json:"mission"`
	Vision     string `json:"vision"`
	Background string `json:"background"`
}

// Profile returns the brand profile of companyID at the pinned version.
//
// Errors are *domain.TaskError: INPUT_NOT_FOUND (unknown company or version,
// or an answer for another version), TENANT_MISMATCH (an answer for another
// company), DEPENDENCY_UNAVAILABLE (timeout, 5xx, unusable answer),
// INPUT_TOO_LARGE (answer over 1 MiB). A cancelled ctx gives an error wrapping
// context.Canceled.
func (c *AuthCompany) Profile(ctx context.Context, companyID, version string) (domain.BrandProfile, error) {
	var a profileAnswer
	err := c.b.getJSON(ctx, request{
		method:   http.MethodGet,
		route:    routeProfile,
		segments: []string{"internal", "v1", "companies", companyID, "profile"},
		query:    url.Values{"version": {version}},
		header:   http.Header{"Accept": {"application/json"}},
		ok:       []int{http.StatusOK},
	}, &a)
	if err != nil {
		return domain.BrandProfile{}, err
	}

	if a.CompanyID != companyID {
		return domain.BrandProfile{}, tenantMismatch(ctx, c.b.dependency, routeProfile, "brand_profile")
	}
	if a.Version != version {
		// No dedicated code (same rule as task.TextHandler): the pinned version was not served.
		logging.FromContext(ctx).Warn("brand profile answered for another version",
			slog.String("dependency", c.b.dependency), slog.String("route", routeProfile))
		return domain.BrandProfile{}, domain.NewError(domain.CodeInputNotFound,
			fmt.Errorf("%s: answer is not for the pinned version", routeProfile))
	}
	if a.Name == "" {
		return domain.BrandProfile{}, invalidAnswer(c.b.dependency, routeProfile, "no brand name")
	}
	if a.Current != nil && !*a.Current {
		logging.FromContext(ctx).Info("pinned brand profile version is no longer the current one",
			slog.String("brandProfileVersion", version))
	}
	return domain.BrandProfile{
		CompanyID:  a.CompanyID,
		Version:    a.Version,
		Name:       a.Name,
		Mission:    a.Mission,
		Vision:     a.Vision,
		Background: a.Background,
	}, nil
}
