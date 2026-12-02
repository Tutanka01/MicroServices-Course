package llm_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
)

func TestRenderGolden(t *testing.T) {
	tests := map[domain.AssetKind]llm.Output{
		domain.KindPost: {
			Body:         "Is your plant paying for wasted energy?\n\nThe X200 pump uses 30% less of it.",
			CallToAction: "Book a demo today.",
			Hashtags:     []string{"Efficiency", "Manufacturing", "Energy"},
		},
		domain.KindHashtags: {Hashtags: []string{"Pumps", "FoodIndustry", "EnergySaving"}},
		domain.KindMetaDescription: {
			Body: "The X200 pump cuts energy use by 30% and replaces the X100 in minutes. Book a demo.",
		},
		domain.KindArticle: {
			Title: "Why Pump Efficiency Matters",
			Body:  "Energy is the largest cost of a pump over its life.",
			Sections: []llm.Section{
				{Heading: "The hidden cost", Text: "Most plants oversize their pumps.\n#1 cause: habit."},
				{Heading: "What changes with the X200", Text: "It adapts its speed to the demand."},
			},
			CallToAction: "Book a demo today.",
		},
		domain.KindVideoScript: {
			Title: "30% Less Energy",
			Scenes: []llm.Scene{
				{Visual: "Close-up of an old pump.", Voiceover: "Still paying for this?", OnScreenText: "Wasted energy"},
				{Visual: "The X200 being installed.", Voiceover: "Swap it in minutes."},
			},
			CallToAction: "Book a demo.",
		},
	}
	for kind, out := range tests {
		t.Run(string(kind), func(t *testing.T) {
			got := llm.Render(kind, out)
			golden(t, "render_"+strings.ToLower(string(kind))+".md", got)
			assert.True(t, strings.HasSuffix(got, "\n") && !strings.HasSuffix(got, "\n\n"), "ends with one newline")
		})
	}
}
