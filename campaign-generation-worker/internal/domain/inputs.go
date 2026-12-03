package domain

// This file holds the inputs that the worker fetches before generating a text:
// the brand profile (auth-company) and the channel guideline (best-practices).
//
// Their wire formats are in docs/design.md §3.2. These types are what the
// worker needs; the HTTP clients map the responses onto them. auth-company
// sends no tone and no values: Tone and Values stay empty.

// BrandProfile is the brand profile of a company, at a pinned version (BR5).
// Only Name is required; empty fields are left out of the prompt.
type BrandProfile struct {
	CompanyID  string
	Version    string
	Name       string
	Mission    string
	Vision     string
	Background string
	Tone       string
	Values     []string
}

// Guideline holds the publishing rules of a channel, at a pinned version (BR5).
type Guideline struct {
	Channel Channel
	Version string
	// Rules are free-text rules ("Open with a question"), given to the LLM as data.
	Rules []string
	// Formats holds the machine-readable limits of each asset kind
	// (formatSpecifications). A kind without an entry is only checked for structure.
	Formats map[AssetKind]FormatSpec
}

// FormatSpec holds the measurable limits of one asset kind. A zero value means
// "no limit". Characters are Unicode code points; how they are counted is
// defined by llm.Measure.
type FormatSpec struct {
	MaxChars    int
	MinWords    int
	MaxWords    int
	MinHashtags int
	MaxHashtags int
}

// defaultFormats applies when the guideline gives no value for a limit.
var defaultFormats = map[AssetKind]FormatSpec{
	// Search engines cut meta descriptions at about 160 characters.
	KindMetaDescription: {MaxChars: 160},
	// A hashtag set without any hashtag is not an asset.
	KindHashtags: {MinHashtags: 1},
}

// Format returns the limits of kind: the guideline's values, with the worker's
// defaults for the limits the guideline leaves at zero.
func (g Guideline) Format(kind AssetKind) FormatSpec {
	spec := g.Formats[kind]
	def := defaultFormats[kind]
	fill := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	fill(&spec.MaxChars, def.MaxChars)
	fill(&spec.MinWords, def.MinWords)
	fill(&spec.MaxWords, def.MaxWords)
	fill(&spec.MinHashtags, def.MinHashtags)
	fill(&spec.MaxHashtags, def.MaxHashtags)
	return spec
}
