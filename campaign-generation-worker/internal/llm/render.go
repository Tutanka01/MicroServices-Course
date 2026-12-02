package llm

import (
	"fmt"
	"strings"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// ContentTypeMarkdown is the content type of a rendered text asset.
const ContentTypeMarkdown = "text/markdown"

// Render returns the Markdown file of a normalized, valid output. The model
// writes plain text; the Markdown structure comes from here only.
func Render(kind domain.AssetKind, o Output) string {
	var b strings.Builder
	para := func(s string) {
		if s == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(s)
		b.WriteString("\n")
	}

	switch kind {
	case domain.KindArticle, domain.KindBlogArticle:
		para("# " + o.Title)
		para(text(o.Body))
		for _, s := range o.Sections {
			para("## " + s.Heading)
			para(text(s.Text))
		}
		para(text(o.CallToAction))
		para(hashtagLine(o.Hashtags))
	case domain.KindVideoScript:
		if o.Title != "" {
			para("# " + o.Title)
		}
		for i, s := range o.Scenes {
			para(fmt.Sprintf("## Scene %d", i+1))
			lines := []string{"- **Visual:** " + s.Visual, "- **Voiceover:** " + s.Voiceover}
			if s.OnScreenText != "" {
				lines = append(lines, "- **On-screen text:** "+s.OnScreenText)
			}
			para(strings.Join(lines, "\n"))
		}
		if o.CallToAction != "" {
			para("**Call to action:** " + o.CallToAction)
		}
	default: // POST, CAPTION, HASHTAGS, META_DESCRIPTION
		para(text(o.Body))
		para(text(o.CallToAction))
		para(hashtagLine(o.Hashtags))
	}
	return b.String()
}

// text keeps the line breaks of plain text, and escapes a "#" at the start of
// a line so that the text cannot create a heading.
func text(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		l = strings.TrimRight(l, " \t")
		if strings.HasPrefix(l, "#") {
			l = `\` + l
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}

func hashtagLine(tags []string) string {
	if len(tags) == 0 {
		return ""
	}
	return "#" + strings.Join(tags, " #")
}
