package llm_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
)

func TestMeasure(t *testing.T) {
	tests := map[string]struct {
		out  llm.Output
		want llm.Size
	}{
		"empty": {llm.Output{}, llm.Size{}},
		"post": {
			llm.Output{Body: "Hello world.", CallToAction: "Book now", Hashtags: []string{"Go", "#AI"}},
			// 12 + 8 chars, "#Go " + "#AI " = 8; 2 + 2 words.
			llm.Size{Chars: 28, Words: 4, Hashtags: 2},
		},
		"accents count as one character": {llm.Output{Body: "Éclairé"}, llm.Size{Chars: 7, Words: 1}},
		"article": {
			llm.Output{Title: "A title", Sections: []llm.Section{{Heading: "Why", Text: "Because it works."}}},
			llm.Size{Chars: 7 + 3 + 17, Words: 2 + 1 + 3},
		},
		"video script: visuals are not words": {
			llm.Output{Scenes: []llm.Scene{{Visual: "Wide shot", Voiceover: "Hi there", OnScreenText: "Hi"}}},
			llm.Size{Chars: 9 + 8 + 2, Words: 3},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, llm.Measure(tt.out))
		})
	}
}
