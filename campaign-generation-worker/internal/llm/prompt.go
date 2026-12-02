package llm

import (
	"embed"
	"fmt"
	"regexp"
	"strings"
	"text/template"
	"unicode"
	"unicode/utf8"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// PromptTemplateVersion identifies the prompt templates. Bump it on every
// change of a template, so that a generated asset can be traced to its prompt.
const PromptTemplateVersion = "1"

// Caps applied to each data field before it enters the prompt.
const (
	maxSummaryRunes = 2000
	maxFieldRunes   = 500
	maxItemRunes    = 300
	maxListItems    = 10
	maxRuleRunes    = 500
	maxRules        = 30
)

//go:embed templates
var templateFS embed.FS

var templates = template.Must(template.New("").ParseFS(templateFS, "templates/*.tmpl", "templates/kinds/*.tmpl"))

// PromptInput is everything the prompt is built from.
type PromptInput struct {
	Channel   domain.Channel
	Kind      domain.AssetKind
	Analysis  domain.Analysis
	Brand     domain.BrandProfile
	Guideline domain.Guideline
}

// BuildRequest builds the LLM request of a text task.
//
// The system message holds the instructions: role, English only, the
// guideline rules and limits, and the output format. The user message holds
// the brand profile and the analysis inside delimiters; they are data, never
// instructions (docs/design.md §4.1).
//
// Errors are *domain.TaskError.
func BuildRequest(in PromptInput) (Request, error) {
	if !domain.IsTextAsset(in.Channel, in.Kind) {
		return Request{}, domain.NewError(domain.CodeUnsupportedAssetKind,
			fmt.Errorf("no prompt for %s %s", in.Channel, in.Kind))
	}
	format := in.Guideline.Format(in.Kind)

	kindGuide, err := render(fragmentName(in.Channel, in.Kind), nil)
	if err != nil {
		return Request{}, err
	}
	system, err := render("system.tmpl", systemView{
		ChannelLabel:     channelLabels[in.Channel],
		KindLabel:        kindLabels[in.Kind],
		KindGuide:        strings.TrimSpace(kindGuide),
		Limits:           limitLines(format),
		GuidelineVersion: clean(in.Guideline.Version, maxItemRunes),
		Rules:            cleanList(in.Guideline.Rules, maxRules, maxRuleRunes),
	})
	if err != nil {
		return Request{}, err
	}
	user, err := render("user.tmpl", userView{
		ChannelLabel: channelLabels[in.Channel],
		KindLabel:    kindLabels[in.Kind],
		Brand: brandView{
			Name:       clean(in.Brand.Name, maxItemRunes),
			Mission:    clean(in.Brand.Mission, maxFieldRunes),
			Vision:     clean(in.Brand.Vision, maxFieldRunes),
			Background: clean(in.Brand.Background, maxFieldRunes),
			Tone:       clean(in.Brand.Tone, maxItemRunes),
			Values:     cleanList(in.Brand.Values, maxListItems, maxItemRunes),
		},
		Analysis: analysisView{
			SourceLanguage: clean(in.Analysis.SourceLanguage, 16),
			Summary:        cleanText(in.Analysis.Summary, maxSummaryRunes),
			Objectives:     cleanList(in.Analysis.Objectives, maxListItems, maxItemRunes),
			TargetAudience: clean(in.Analysis.TargetAudience, maxFieldRunes),
			KeyMessages:    cleanList(in.Analysis.KeyMessages, maxListItems, maxItemRunes),
			ProductFacts:   cleanList(in.Analysis.ProductFacts, maxListItems, maxItemRunes),
			Tone:           clean(in.Analysis.Tone, maxItemRunes),
			CallToAction:   clean(in.Analysis.CallToAction, maxItemRunes),
		},
	})
	if err != nil {
		return Request{}, err
	}

	return Request{
		Channel:   in.Channel,
		Kind:      in.Kind,
		System:    system,
		User:      user,
		MaxTokens: MaxTokens(in.Kind),
		Format:    format,
	}, nil
}

type systemView struct {
	ChannelLabel, KindLabel string
	KindGuide               string
	Limits                  []string
	GuidelineVersion        string
	Rules                   []string
}

type userView struct {
	ChannelLabel, KindLabel string
	Brand                   brandView
	Analysis                analysisView
}

type brandView struct {
	Name, Mission, Vision, Background, Tone string
	Values                                  []string
}

type analysisView struct {
	SourceLanguage, Summary, TargetAudience, Tone, CallToAction string
	Objectives, KeyMessages, ProductFacts                       []string
}

var channelLabels = map[domain.Channel]string{
	domain.ChannelLinkedIn:  "LinkedIn",
	domain.ChannelInstagram: "Instagram",
	domain.ChannelTikTok:    "TikTok",
	domain.ChannelWeb:       "the company website",
}

var kindLabels = map[domain.AssetKind]string{
	domain.KindPost:            "post",
	domain.KindArticle:         "article",
	domain.KindCaption:         "caption",
	domain.KindHashtags:        "hashtag set",
	domain.KindVideoScript:     "video script",
	domain.KindBlogArticle:     "blog article",
	domain.KindMetaDescription: "meta description",
}

// fragmentName is the template holding the format goals of a channel and kind,
// for example "linkedin_post.tmpl".
func fragmentName(c domain.Channel, k domain.AssetKind) string {
	return strings.ToLower(string(c) + "_" + string(k) + ".tmpl")
}

func render(name string, data any) (string, error) {
	var b strings.Builder
	if err := templates.ExecuteTemplate(&b, name, data); err != nil {
		return "", domain.NewError(domain.CodeInternalError, fmt.Errorf("render prompt template %s: %w", name, err))
	}
	return b.String(), nil
}

// limitLines states the limits of f in plain English, for the system message.
func limitLines(f domain.FormatSpec) []string {
	var lines []string
	if f.MaxChars > 0 {
		lines = append(lines, fmt.Sprintf("At most %d characters in total, hashtags included.", f.MaxChars))
	}
	switch {
	case f.MinWords > 0 && f.MaxWords > 0:
		lines = append(lines, fmt.Sprintf("Between %d and %d words.", f.MinWords, f.MaxWords))
	case f.MinWords > 0:
		lines = append(lines, fmt.Sprintf("At least %d words.", f.MinWords))
	case f.MaxWords > 0:
		lines = append(lines, fmt.Sprintf("At most %d words.", f.MaxWords))
	}
	switch {
	case f.MinHashtags > 0 && f.MaxHashtags > 0:
		lines = append(lines, fmt.Sprintf("Between %d and %d hashtags.", f.MinHashtags, f.MaxHashtags))
	case f.MinHashtags > 0:
		lines = append(lines, fmt.Sprintf("At least %d hashtags.", f.MinHashtags))
	case f.MaxHashtags > 0:
		lines = append(lines, fmt.Sprintf("At most %d hashtags.", f.MaxHashtags))
	}
	return lines
}

// delimiterPattern matches anything that looks like one of the prompt's
// delimiter tags, opening or closing, so that data cannot close its block.
var delimiterPattern = regexp.MustCompile(`(?i)<(\s*/?\s*)(task|brand_profile|campaign_analysis|guideline_rules|previous_answer)`)

// clean prepares a one-line data field for the prompt: line breaks become
// spaces, then see sanitize.
func clean(s string, maxRunes int) string { return sanitize(s, maxRunes, false) }

// cleanText is clean for a multi-line field: it keeps the line breaks.
func cleanText(s string, maxRunes int) string { return sanitize(s, maxRunes, true) }

// sanitize removes control characters, neutralises delimiter tags, trims s and
// caps it at maxRunes.
func sanitize(s string, maxRunes int, keepNewlines bool) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' && keepNewlines:
			return r
		case r == '\n', r == '\t', r == '\r':
			return ' '
		case unicode.IsControl(r), r == utf8.RuneError:
			return -1
		}
		return r
	}, s)
	s = delimiterPattern.ReplaceAllString(s, "‹$1$2")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxRunes {
		s = strings.TrimSpace(string([]rune(s)[:maxRunes-1])) + "…"
	}
	return s
}

// cleanList cleans each item, drops the empty ones and keeps at most maxItems.
func cleanList(items []string, maxItems, maxRunes int) []string {
	var out []string
	for _, it := range items {
		if len(out) == maxItems {
			break
		}
		if c := clean(it, maxRunes); c != "" {
			out = append(out, c)
		}
	}
	return out
}
