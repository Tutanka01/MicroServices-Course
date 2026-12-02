package llm

import (
	"strings"
	"unicode/utf8"
)

// Size is the measured size of an output, compared with domain.FormatSpec.
type Size struct {
	// Chars counts the code points of the visible text: title, body, call to
	// action, section headings and texts, scene fields, and each hashtag as
	// "#tag " (the hashtag line as published). Markdown syntax is not counted.
	Chars int
	// Words counts the words of the prose: title, body, call to action, section
	// headings and texts, scene voiceovers and on-screen texts. Hashtags and
	// visual directions are not words of the published text.
	Words int
	// Hashtags is the number of hashtags.
	Hashtags int
}

// Measure returns the size of o.
func Measure(o Output) Size {
	var s Size
	prose := func(texts ...string) {
		for _, t := range texts {
			s.Chars += utf8.RuneCountInString(t)
			s.Words += len(strings.Fields(t))
		}
	}
	prose(o.Title, o.Body, o.CallToAction)
	for _, sec := range o.Sections {
		prose(sec.Heading, sec.Text)
	}
	for _, sc := range o.Scenes {
		s.Chars += utf8.RuneCountInString(sc.Visual)
		prose(sc.Voiceover, sc.OnScreenText)
	}
	for _, h := range o.Hashtags {
		s.Chars += utf8.RuneCountInString(strings.TrimPrefix(h, "#")) + 2
	}
	s.Hashtags = len(o.Hashtags)
	return s
}
