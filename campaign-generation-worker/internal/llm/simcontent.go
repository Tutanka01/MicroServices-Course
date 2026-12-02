package llm

import (
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"strings"
	"unicode/utf8"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// Text banks of the simulator. The content is plausible, not meaningful: it
// only has to look like marketing copy and to respect the format limits.
var (
	simSentences = []string{
		"Our new solution helps teams do more with less, without changing the way they work.",
		"Customers told us what slowed them down, and we built the answer around their feedback.",
		"Every detail was designed to save energy, time and money from the very first day.",
		"Switching takes minutes, and the results show up in the first week of use.",
		"Independent tests confirm a clear gain in efficiency over the previous generation.",
		"It fits into the tools you already use, so there is nothing new to learn.",
		"Plant managers can now track performance in real time and act before problems grow.",
		"We kept what people loved and removed everything that got in their way.",
		"The result is a product that is simpler to run and cheaper to maintain.",
		"Early adopters report fewer interruptions and a calmer working day.",
		"Behind it is a team that spent two years listening to the people on the ground.",
		"Quality, reliability and support remain at the heart of everything we deliver.",
		"Small improvements add up, and together they make a real difference at scale.",
		"This launch marks a new step in our commitment to sustainable performance.",
		"See for yourself how a few smart changes can transform a whole operation.",
	}
	simTitles = []string{
		"A Smarter Way to Work",
		"Doing More With Less",
		"Built Around Your Needs",
		"The Next Step in Efficiency",
		"Performance You Can Measure",
	}
	simHeadings = []string{
		"Why it matters", "What changes for you", "How it works", "What customers say",
		"The numbers", "Getting started", "Looking ahead", "Behind the scenes",
	}
	simHashtags = []string{
		"Innovation", "Efficiency", "Sustainability", "ProductLaunch", "Industry",
		"Engineering", "Manufacturing", "EnergySaving", "Teamwork", "Growth",
		"Technology", "Future",
	}
	simCTAs = []string{
		"Book a demo today.", "Learn more on our website.", "Get in touch with our team.",
		"Try it for yourself.",
	}
	simVisuals = []string{
		"Close-up of the product in a busy workshop.",
		"A team member smiles at a dashboard showing lower energy use.",
		"Fast cuts between the old and the new installation.",
		"Wide shot of the plant at sunrise.",
		"Hands installing the product in under a minute.",
		"Logo on a clean background.",
	}
	simOnScreen = []string{
		"30% less energy", "Set up in minutes", "Built for your team", "Made to last",
		"See the difference", "Ready when you are",
	}
)

// simContent builds the output of req. It is deterministic: the same request
// always gives the same output. With overlength, it breaks the limits of
// req.Format on purpose (when there are limits to break).
func simContent(req Request, overlength bool) Output {
	g := newSimGen(req)
	f := req.Format
	var out Output

	switch req.Kind {
	case domain.KindHashtags:
		out.Hashtags = g.hashtags(hashtagCount(f, 8))
	case domain.KindMetaDescription:
		out.Body = g.prose(wordTarget(f, 20), charBudget(f, 0))
	case domain.KindPost, domain.KindCaption:
		def := map[domain.AssetKind]int{domain.KindPost: 3, domain.KindCaption: 5}[req.Kind]
		out.Hashtags = g.hashtags(hashtagCount(f, def))
		out.CallToAction = g.pick(simCTAs)
		defWords := map[domain.AssetKind]int{domain.KindPost: 60, domain.KindCaption: 30}[req.Kind]
		out.Body = g.prose(wordTarget(f, defWords), charBudget(f, Measure(out).Chars))
	case domain.KindArticle, domain.KindBlogArticle:
		out.Title = g.pick(simTitles)
		out.CallToAction = g.pick(simCTAs)
		out.Body = g.prose(25, 0)
		target := wordTarget(f, 450) - Measure(out).Words
		n := max(3, min(len(simHeadings), target/120))
		for i := range n {
			out.Sections = append(out.Sections, Section{
				Heading: simHeadings[(g.start+i)%len(simHeadings)],
				Text:    g.prose(max(target/n, 15), 0),
			})
		}
	case domain.KindVideoScript:
		out.Title = g.pick(simTitles)
		out.CallToAction = g.pick(simCTAs)
		n := 4 + g.rng.IntN(3)
		for i := range n {
			out.Scenes = append(out.Scenes, Scene{
				Visual:       simVisuals[(g.start+i)%len(simVisuals)],
				Voiceover:    simSentences[(g.start+i)%len(simSentences)],
				OnScreenText: simOnScreen[(g.start+i)%len(simOnScreen)],
			})
		}
	default:
		out.Body = g.prose(wordTarget(f, 40), charBudget(f, 0))
	}

	if overlength {
		breakLimits(&out, f, g)
	}
	return out
}

// simGen draws deterministic content from the request.
type simGen struct {
	rng   *rand.Rand
	start int
	next  int
}

func newSimGen(req Request) *simGen {
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%s|%s|%s|%s", req.Channel, req.Kind, req.System, req.User)
	seed := h.Sum64()
	rng := rand.New(rand.NewPCG(seed, seed>>1)) //nolint:gosec // deterministic fake content
	start := rng.IntN(len(simSentences))
	return &simGen{rng: rng, start: start, next: start}
}

func (g *simGen) pick(bank []string) string { return bank[g.rng.IntN(len(bank))] }

// sentence returns the next sentence of the bank, in a loop.
func (g *simGen) sentence() string {
	s := simSentences[g.next%len(simSentences)]
	g.next++
	return s
}

// prose returns whole sentences until it reaches words, without going over
// budget characters (0 = no budget). If no sentence fits, it cuts the first
// one at a word boundary.
func (g *simGen) prose(words, budget int) string {
	var b strings.Builder
	count := 0
	for count < words {
		s := g.sentence()
		add := utf8.RuneCountInString(s)
		if b.Len() > 0 {
			add++
		}
		if budget > 0 && utf8.RuneCountInString(b.String())+add > budget {
			break
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(s)
		count += len(strings.Fields(s))
	}
	if b.Len() > 0 {
		return b.String()
	}
	return cutWords(g.sentence(), budget)
}

// cutWords keeps the first words of s that fit in budget-1 characters, then ends with a period.
func cutWords(s string, budget int) string {
	var kept []string
	n := 1 // the final period
	for _, w := range strings.Fields(s) {
		add := utf8.RuneCountInString(w)
		if len(kept) > 0 {
			add++
		}
		if n+add > budget {
			break
		}
		kept = append(kept, w)
		n += add
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.TrimRight(strings.Join(kept, " "), ".,") + "."
}

// hashtags returns n distinct hashtags, without the leading "#".
func (g *simGen) hashtags(n int) []string {
	tags := make([]string, 0, n)
	for i := range n {
		tag := simHashtags[(g.start+i)%len(simHashtags)]
		if i >= len(simHashtags) {
			tag = fmt.Sprintf("%s%d", tag, i/len(simHashtags)+1)
		}
		tags = append(tags, tag)
	}
	return tags
}

// hashtagCount is def, brought within the hashtag limits of f.
func hashtagCount(f domain.FormatSpec, def int) int {
	n := max(def, f.MinHashtags)
	if f.MaxHashtags > 0 {
		n = min(n, f.MaxHashtags)
	}
	return n
}

// wordTarget is a word count inside the word limits of f, or def without limits.
func wordTarget(f domain.FormatSpec, def int) int {
	switch {
	case f.MinWords > 0 && f.MaxWords > 0:
		return (f.MinWords + f.MaxWords) / 2
	case f.MinWords > 0:
		return f.MinWords + f.MinWords/5 + 10
	case f.MaxWords > 0:
		return min(def, f.MaxWords*3/4)
	}
	return def
}

// charBudget is the room left for the body (90 % of MaxChars, minus what the
// other fields use), or 0 when there is no character limit.
func charBudget(f domain.FormatSpec, used int) int {
	if f.MaxChars <= 0 {
		return 0
	}
	return max(f.MaxChars*9/10-used, 1)
}

// breakLimits makes o exceed every upper limit of f.
func breakLimits(o *Output, f domain.FormatSpec, g *simGen) {
	if f.MaxHashtags > 0 {
		o.Hashtags = g.hashtags(f.MaxHashtags + 2)
	}
	for (f.MaxChars > 0 && Measure(*o).Chars <= f.MaxChars) || (f.MaxWords > 0 && Measure(*o).Words <= f.MaxWords) {
		o.Body = strings.TrimSpace(o.Body + " " + g.sentence())
	}
}
