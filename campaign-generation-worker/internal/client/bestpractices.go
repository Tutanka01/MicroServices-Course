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

const routeGuideline = "GET /internal/v1/guidelines/{channel}"

// BestPractices reads the channel guidelines of best-practices
// (GET /internal/v1/guidelines/{channel}?version=…, no user JWT, not routed
// by the gateway). It implements task.Guidelines.
type BestPractices struct{ b *base }

// NewBestPractices returns the client of best-practices at baseURL.
func NewBestPractices(baseURL string, opts Options) (*BestPractices, error) {
	b, err := newBase(DependencyBestPractices, baseURL, opts)
	if err != nil {
		return nil, err
	}
	return &BestPractices{b: b}, nil
}

// guidelineAnswer is the answer of best-practices. Unknown fields are ignored.
type guidelineAnswer struct {
	Channel string `json:"channel"`
	Version string `json:"version"`
	// Active is false for an older version: still valid for a job that pinned it (BR5).
	Active               *bool                      `json:"active"`
	Rules                []string                   `json:"rules"`
	FormatSpecifications map[string]formatSpecifics `json:"formatSpecifications"`
}

// formatSpecifics holds the limits of one asset kind; an absent field means no limit.
type formatSpecifics struct {
	MaxChars    int `json:"maxChars"`
	MinWords    int `json:"minWords"`
	MaxWords    int `json:"maxWords"`
	MinHashtags int `json:"minHashtags"`
	MaxHashtags int `json:"maxHashtags"`
}

func (f formatSpecifics) valid() bool {
	return f.MaxChars >= 0 && f.MinWords >= 0 && f.MaxWords >= 0 && f.MinHashtags >= 0 && f.MaxHashtags >= 0 &&
		(f.MaxWords == 0 || f.MinWords <= f.MaxWords) &&
		(f.MaxHashtags == 0 || f.MinHashtags <= f.MaxHashtags)
}

// Guideline returns the guideline of channel at the pinned version.
//
// Errors are *domain.TaskError: INPUT_NOT_FOUND (unknown channel or version),
// GUIDELINE_VERSION_MISMATCH (the answer is for another channel or version),
// DEPENDENCY_UNAVAILABLE (timeout, 5xx, unusable answer), INPUT_TOO_LARGE
// (answer over 1 MiB). A cancelled ctx gives an error wrapping context.Canceled.
func (c *BestPractices) Guideline(ctx context.Context, channel domain.Channel, version string) (domain.Guideline, error) {
	var a guidelineAnswer
	err := c.b.getJSON(ctx, request{
		method:   http.MethodGet,
		route:    routeGuideline,
		segments: []string{"internal", "v1", "guidelines", string(channel)},
		query:    url.Values{"version": {version}},
		header:   http.Header{"Accept": {"application/json"}},
		ok:       []int{http.StatusOK},
	}, &a)
	if err != nil {
		return domain.Guideline{}, err
	}

	if a.Channel != string(channel) || a.Version != version {
		logging.FromContext(ctx).Warn("guideline answered for another channel or version",
			slog.String("dependency", c.b.dependency), slog.String("route", routeGuideline))
		return domain.Guideline{}, domain.NewError(domain.CodeGuidelineVersionMismatch,
			fmt.Errorf("%s: answer is not for the pinned channel and version", routeGuideline))
	}
	g := domain.Guideline{
		Channel: channel,
		Version: a.Version,
		Rules:   a.Rules,
		Formats: make(map[domain.AssetKind]domain.FormatSpec, len(a.FormatSpecifications)),
	}
	for kind, f := range a.FormatSpecifications {
		if !f.valid() {
			return domain.Guideline{}, invalidAnswer(c.b.dependency, routeGuideline, "negative or inverted format limits")
		}
		g.Formats[domain.AssetKind(kind)] = domain.FormatSpec(f)
	}
	if a.Active != nil && !*a.Active {
		// Expected for a job pinned before a new version: logged for traceability.
		logging.FromContext(ctx).Info("pinned guideline version is no longer the active one",
			slog.String("guidelineVersion", version))
	}
	return g, nil
}
