package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

func TestGuidelineFormat(t *testing.T) {
	g := domain.Guideline{
		Formats: map[domain.AssetKind]domain.FormatSpec{
			domain.KindPost:            {MaxChars: 3000, MinHashtags: 3, MaxHashtags: 5},
			domain.KindMetaDescription: {MaxChars: 150},
			domain.KindHashtags:        {MaxHashtags: 10},
		},
	}

	tests := map[string]struct {
		kind domain.AssetKind
		want domain.FormatSpec
	}{
		"guideline values":              {domain.KindPost, domain.FormatSpec{MaxChars: 3000, MinHashtags: 3, MaxHashtags: 5}},
		"guideline overrides default":   {domain.KindMetaDescription, domain.FormatSpec{MaxChars: 150}},
		"default fills a missing limit": {domain.KindHashtags, domain.FormatSpec{MinHashtags: 1, MaxHashtags: 10}},
		"no entry, no default":          {domain.KindArticle, domain.FormatSpec{}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, g.Format(tt.kind))
		})
	}

	t.Run("default without guideline entry", func(t *testing.T) {
		assert.Equal(t, domain.FormatSpec{MaxChars: 160}, domain.Guideline{}.Format(domain.KindMetaDescription))
	})
}
