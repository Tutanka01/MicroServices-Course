package domain

import "slices"

// Kind is the file category (SAD Table 9: brief, asset, package; plus logo, D11).
//
// It is not the asset kind of the RabbitMQ results (POST, CAPTION...).
type Kind string

// File kinds.
const (
	KindBrief   Kind = "brief"
	KindAsset   Kind = "asset"
	KindPackage Kind = "package"
	KindLogo    Kind = "logo"
)

// Kinds lists every kind, in a stable order.
var Kinds = []Kind{KindBrief, KindAsset, KindPackage, KindLogo}

// ParseKind returns the kind named s, or a validation error.
func ParseKind(s string) (Kind, error) {
	k := Kind(s)
	if slices.Contains(Kinds, k) {
		return k, nil
	}
	return "", Invalid("kind must be one of brief, asset, package, logo.")
}

// Content types handled by the service, after NormalizeContentType.
const (
	TypePDF      = "application/pdf"
	TypeDOCX     = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	TypePPTX     = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	TypeText     = "text/plain"
	TypeMarkdown = "text/markdown"
	TypePNG      = "image/png"
	TypeJPEG     = "image/jpeg"
	TypeWebP     = "image/webp"
	TypeMP4      = "video/mp4"
	TypeZIP      = "application/zip"
)

// Rule describes what a kind of file accepts.
type Rule struct {
	// AllowedTypes are the accepted content types, normalised.
	AllowedTypes []string
	// NeedsCampaign: campaignId is required. Otherwise it must be absent.
	NeedsCampaign bool
	// NeedsTask: taskId and run are required (idempotent write, D6). Otherwise absent.
	NeedsTask bool
	// Retained: the file is deleted after the retention period (BR8). Logos are
	// kept until the company is closed.
	Retained bool
}

var rules = map[Kind]Rule{
	KindBrief: {
		AllowedTypes:  []string{TypePDF, TypeDOCX, TypePPTX, TypeText, TypeMarkdown},
		NeedsCampaign: true,
		Retained:      true,
	},
	KindAsset: {
		AllowedTypes:  []string{TypeMarkdown, TypePNG, TypeJPEG, TypeWebP, TypeMP4},
		NeedsCampaign: true,
		NeedsTask:     true,
		Retained:      true,
	},
	KindPackage: {
		AllowedTypes:  []string{TypeZIP},
		NeedsCampaign: true,
		NeedsTask:     true,
		Retained:      true,
	},
	KindLogo: {
		// No SVG: it can carry scripts.
		AllowedTypes: []string{TypePNG, TypeJPEG},
	},
}

// RuleOf returns the rule of a known kind. It panics on an unknown kind, which
// can only come from a programming error since kinds are parsed with ParseKind.
func RuleOf(k Kind) Rule {
	r, ok := rules[k]
	if !ok {
		panic("domain: unknown kind " + string(k))
	}
	return r
}

// Allows reports whether the normalised content type is accepted.
func (r Rule) Allows(contentType string) bool {
	return slices.Contains(r.AllowedTypes, contentType)
}

// Size limits.
const (
	MiB = int64(1) << 20

	DefaultMaxBriefBytes   = 20 * MiB // BR2
	DefaultMaxAssetBytes   = 100 * MiB
	DefaultMaxPackageBytes = 200 * MiB
	DefaultMaxLogoBytes    = 2 * MiB
)

// Limits holds the maximum size of each kind, in bytes.
type Limits struct {
	Brief   int64
	Asset   int64
	Package int64
	Logo    int64
}

// DefaultLimits returns the limits of the implementation plan (§3.2).
func DefaultLimits() Limits {
	return Limits{
		Brief:   DefaultMaxBriefBytes,
		Asset:   DefaultMaxAssetBytes,
		Package: DefaultMaxPackageBytes,
		Logo:    DefaultMaxLogoBytes,
	}
}

// For returns the limit of a kind.
func (l Limits) For(k Kind) int64 {
	switch k {
	case KindBrief:
		return l.Brief
	case KindAsset:
		return l.Asset
	case KindPackage:
		return l.Package
	case KindLogo:
		return l.Logo
	}
	panic("domain: unknown kind " + string(k))
}
