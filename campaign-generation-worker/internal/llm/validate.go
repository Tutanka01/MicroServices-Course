package llm

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// maxOutputChars caps the measured size of any output (64 KiB of text).
const maxOutputChars = 64 << 10

// field is one field of Output.
type field uint8

const (
	fieldTitle field = 1 << iota
	fieldBody
	fieldHashtags
	fieldCTA
	fieldSections
	fieldScenes
)

// kindFields lists the fields each kind uses. Normalize clears the others.
var kindFields = map[domain.AssetKind]field{
	domain.KindPost:            fieldBody | fieldCTA | fieldHashtags,
	domain.KindCaption:         fieldBody | fieldCTA | fieldHashtags,
	domain.KindHashtags:        fieldHashtags,
	domain.KindMetaDescription: fieldBody,
	domain.KindArticle:         fieldTitle | fieldBody | fieldSections | fieldCTA | fieldHashtags,
	domain.KindBlogArticle:     fieldTitle | fieldBody | fieldSections | fieldCTA | fieldHashtags,
	domain.KindVideoScript:     fieldTitle | fieldScenes | fieldCTA,
}

// Violation is one way an output breaks the rules of its kind. Problem never
// quotes the generated text: violations are logged and sent back to the model.
type Violation struct {
	Field   string
	Problem string
}

func (v Violation) String() string { return v.Field + ": " + v.Problem }

// hashtagPattern is one hashtag without "#": letters, digits and underscores.
var hashtagPattern = regexp.MustCompile(`^[\p{L}\p{N}_]{1,100}$`)

// Normalize applies the safe fixes that never change the meaning of an output:
// it trims every field, clears the fields the kind does not use, puts
// single-line fields on one line, removes "#" and duplicates from hashtags,
// drops empty sections and scenes, and drops the hashtags over the maximum.
func Normalize(kind domain.AssetKind, o Output, f domain.FormatSpec) Output {
	used := kindFields[kind]
	keep := func(fl field) bool { return used&fl != 0 }

	var n Output
	if keep(fieldTitle) {
		n.Title = oneLine(o.Title)
	}
	if keep(fieldBody) {
		n.Body = strings.TrimSpace(o.Body)
	}
	if keep(fieldCTA) {
		n.CallToAction = oneLine(o.CallToAction)
	}
	if keep(fieldHashtags) {
		seen := map[string]bool{}
		for _, h := range o.Hashtags {
			h = strings.TrimLeft(strings.TrimSpace(h), "#")
			key := strings.ToLower(h)
			if h == "" || seen[key] {
				continue
			}
			seen[key] = true
			n.Hashtags = append(n.Hashtags, h)
		}
		if f.MaxHashtags > 0 && len(n.Hashtags) > f.MaxHashtags {
			n.Hashtags = n.Hashtags[:f.MaxHashtags]
		}
	}
	if keep(fieldSections) {
		for _, s := range o.Sections {
			s = Section{Heading: oneLine(s.Heading), Text: strings.TrimSpace(s.Text)}
			if s != (Section{}) {
				n.Sections = append(n.Sections, s)
			}
		}
	}
	if keep(fieldScenes) {
		for _, s := range o.Scenes {
			s = Scene{Visual: oneLine(s.Visual), Voiceover: oneLine(s.Voiceover), OnScreenText: oneLine(s.OnScreenText)}
			if s != (Scene{}) {
				n.Scenes = append(n.Scenes, s)
			}
		}
	}
	return n
}

// oneLine trims s and replaces its line breaks and runs of spaces with one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Validate checks a normalized output against the rules of its kind and the
// format limits. An empty result means the output is valid.
func Validate(kind domain.AssetKind, o Output, f domain.FormatSpec) []Violation {
	var vs []Violation
	add := func(fieldName, format string, args ...any) {
		vs = append(vs, Violation{Field: fieldName, Problem: fmt.Sprintf(format, args...)})
	}

	// Required fields.
	switch kind {
	case domain.KindPost, domain.KindCaption, domain.KindMetaDescription:
		if o.Body == "" {
			add("body", "is empty")
		}
	case domain.KindArticle, domain.KindBlogArticle:
		if o.Title == "" {
			add("title", "is empty")
		}
		if len(o.Sections) == 0 {
			add("sections", "is empty")
		}
		for i, s := range o.Sections {
			if s.Heading == "" {
				add(fmt.Sprintf("sections[%d].heading", i), "is empty")
			}
			if s.Text == "" {
				add(fmt.Sprintf("sections[%d].text", i), "is empty")
			}
		}
	case domain.KindVideoScript:
		if len(o.Scenes) == 0 {
			add("scenes", "is empty")
		}
		for i, s := range o.Scenes {
			if s.Visual == "" {
				add(fmt.Sprintf("scenes[%d].visual", i), "is empty")
			}
			if s.Voiceover == "" {
				add(fmt.Sprintf("scenes[%d].voiceover", i), "is empty")
			}
		}
	}

	for i, h := range o.Hashtags {
		if !hashtagPattern.MatchString(h) {
			add(fmt.Sprintf("hashtags[%d]", i), "must be a single word of letters, digits or underscores")
		}
	}
	for _, name := range fencedFields(o) {
		add(name, "contains a code fence")
	}

	// Format limits.
	size := Measure(o)
	if size.Chars > maxOutputChars {
		add("output", "has %d characters, the hard limit is %d", size.Chars, maxOutputChars)
	}
	if f.MaxChars > 0 && size.Chars > f.MaxChars {
		add("output", "has %d characters, at most %d allowed", size.Chars, f.MaxChars)
	}
	if f.MinWords > 0 && size.Words < f.MinWords {
		add("output", "has %d words, at least %d required", size.Words, f.MinWords)
	}
	if f.MaxWords > 0 && size.Words > f.MaxWords {
		add("output", "has %d words, at most %d allowed", size.Words, f.MaxWords)
	}
	if size.Hashtags < f.MinHashtags {
		add("hashtags", "has %d hashtags, at least %d required", size.Hashtags, f.MinHashtags)
	}
	if f.MaxHashtags > 0 && size.Hashtags > f.MaxHashtags {
		add("hashtags", "has %d hashtags, at most %d allowed", size.Hashtags, f.MaxHashtags)
	}
	return vs
}

// fencedFields returns the names of the text fields that contain "```".
func fencedFields(o Output) []string {
	var names []string
	check := func(name, s string) {
		if strings.Contains(s, "```") {
			names = append(names, name)
		}
	}
	check("title", o.Title)
	check("body", o.Body)
	check("callToAction", o.CallToAction)
	for i, s := range o.Sections {
		check(fmt.Sprintf("sections[%d].text", i), s.Text)
	}
	return names
}
