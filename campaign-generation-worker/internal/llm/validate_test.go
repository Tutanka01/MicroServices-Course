package llm_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
)

func TestNormalize(t *testing.T) {
	in := llm.Output{
		Title:        "  Not used by a post ",
		Body:         "  Hello\n\nworld  ",
		CallToAction: " Book\n a   demo ",
		Hashtags:     []string{"#Go", "go", " #AI ", "", "#", "Cloud", "Extra"},
		Sections:     []llm.Section{{Heading: "x", Text: "y"}},
	}
	got := llm.Normalize(domain.KindPost, in, domain.FormatSpec{MaxHashtags: 3})
	assert.Equal(t, llm.Output{
		Body:         "Hello\n\nworld",
		CallToAction: "Book a demo",
		Hashtags:     []string{"Go", "AI", "Cloud"},
	}, got)

	t.Run("drops empty sections and scenes", func(t *testing.T) {
		got := llm.Normalize(domain.KindArticle, llm.Output{
			Title:    "T",
			Sections: []llm.Section{{Heading: " ", Text: ""}, {Heading: "H\nline", Text: "Text"}},
		}, domain.FormatSpec{})
		assert.Equal(t, []llm.Section{{Heading: "H line", Text: "Text"}}, got.Sections)

		got = llm.Normalize(domain.KindVideoScript, llm.Output{
			Scenes: []llm.Scene{{}, {Visual: "V", Voiceover: "Hi"}},
		}, domain.FormatSpec{})
		assert.Equal(t, []llm.Scene{{Visual: "V", Voiceover: "Hi"}}, got.Scenes)
	})

	t.Run("meta description keeps the body only", func(t *testing.T) {
		got := llm.Normalize(domain.KindMetaDescription, llm.Output{Body: "B", Hashtags: []string{"x"}, CallToAction: "c"}, domain.FormatSpec{})
		assert.Equal(t, llm.Output{Body: "B"}, got)
	})
}

func TestValidate(t *testing.T) {
	article := llm.Output{Title: "T", Body: "Intro.", Sections: []llm.Section{{Heading: "H", Text: "Some text here."}}}
	script := llm.Output{Scenes: []llm.Scene{{Visual: "V", Voiceover: "Hello there."}}}

	tests := []struct {
		name   string
		kind   domain.AssetKind
		out    llm.Output
		format domain.FormatSpec
		want   []string // fields of the expected violations
	}{
		{"valid post", domain.KindPost, llm.Output{Body: "Hi.", Hashtags: []string{"a", "b", "c"}}, domain.FormatSpec{MinHashtags: 3, MaxHashtags: 5}, nil},
		{"empty post", domain.KindPost, llm.Output{}, domain.FormatSpec{}, []string{"body"}},
		{"too few hashtags", domain.KindCaption, llm.Output{Body: "Hi.", Hashtags: []string{"a"}}, domain.FormatSpec{MinHashtags: 3}, []string{"hashtags"}},
		{"too many hashtags", domain.KindCaption, llm.Output{Body: "Hi.", Hashtags: []string{"a", "b", "c"}}, domain.FormatSpec{MaxHashtags: 2}, []string{"hashtags"}},
		{"hashtag with a space", domain.KindPost, llm.Output{Body: "Hi.", Hashtags: []string{"two words"}}, domain.FormatSpec{}, []string{"hashtags[0]"}},
		{"over max chars", domain.KindMetaDescription, llm.Output{Body: strings.Repeat("a", 161)}, domain.FormatSpec{MaxChars: 160}, []string{"output"}},
		{"accents within max chars", domain.KindMetaDescription, llm.Output{Body: strings.Repeat("é", 160)}, domain.FormatSpec{MaxChars: 160}, nil},
		{"valid article", domain.KindArticle, article, domain.FormatSpec{}, nil},
		{"too few words", domain.KindArticle, article, domain.FormatSpec{MinWords: 100}, []string{"output"}},
		{"too many words", domain.KindBlogArticle, article, domain.FormatSpec{MaxWords: 3}, []string{"output"}},
		{"article without title or sections", domain.KindArticle, llm.Output{Body: "Intro."}, domain.FormatSpec{}, []string{"title", "sections"}},
		{"section without text", domain.KindArticle, llm.Output{Title: "T", Sections: []llm.Section{{Heading: "H"}}}, domain.FormatSpec{}, []string{"sections[0].text"}},
		{"valid script", domain.KindVideoScript, script, domain.FormatSpec{}, nil},
		{"script without scenes", domain.KindVideoScript, llm.Output{Title: "T"}, domain.FormatSpec{}, []string{"scenes"}},
		{"scene without voiceover", domain.KindVideoScript, llm.Output{Scenes: []llm.Scene{{Visual: "V"}}}, domain.FormatSpec{}, []string{"scenes[0].voiceover"}},
		{"code fence", domain.KindPost, llm.Output{Body: "```json\n{}\n```"}, domain.FormatSpec{}, []string{"body"}},
		{"empty hashtag set", domain.KindHashtags, llm.Output{}, domain.Guideline{}.Format(domain.KindHashtags), []string{"hashtags"}},
		{"hard size limit", domain.KindPost, llm.Output{Body: strings.Repeat("a", 70_000)}, domain.FormatSpec{}, []string{"output"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var fields []string
			for _, v := range llm.Validate(tt.kind, tt.out, tt.format) {
				fields = append(fields, v.Field)
				assert.NotContains(t, v.Problem, "two words", "violations never quote the output")
			}
			assert.Equal(t, tt.want, fields)
		})
	}
}
