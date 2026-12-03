package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// Manifest file of a campaign package (docs/design.md §4.2).
const (
	// ManifestName is the ZIP entry of the manifest.
	ManifestName = "manifest.json"
	// ManifestSchemaVersion is the version of the manifest format.
	ManifestSchemaVersion = "1.0"
)

// Caps of the text copied from the task into the manifest.
const (
	maxMissingCodeRunes    = 64
	maxMissingMessageRunes = 500
)

// manifestTimeLayout is RFC 3339 in UTC with a fixed millisecond precision,
// like occurredAt in the results.
const manifestTimeLayout = "2006-01-02T15:04:05.000Z07:00"

// PackageStatus sums up the package. It is informative: the campaign manager
// decides the status of the job.
type PackageStatus string

// Package statuses.
const (
	PackageSucceeded          PackageStatus = "SUCCEEDED"           // every asset delivered
	PackagePartiallySucceeded PackageStatus = "PARTIALLY_SUCCEEDED" // some delivered, some missing
	PackageFailed             PackageStatus = "FAILED"              // nothing delivered: manifest only
)

// Manifest is manifest.json, the table of contents of the campaign ZIP. It
// always exists, even when no asset could be delivered (BR10).
type Manifest struct {
	SchemaVersion       string           `json:"schemaVersion"`
	Campaign            ManifestCampaign `json:"campaign"`
	Job                 ManifestJob      `json:"job"`
	GeneratedAt         string           `json:"generatedAt"`
	BrandProfileVersion string           `json:"brandProfileVersion"`
	Status              PackageStatus    `json:"status"`
	Delivered           []DeliveredAsset `json:"delivered"`
	Missing             []MissingAsset   `json:"missing"`
}

// ManifestCampaign names the campaign.
type ManifestCampaign struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ManifestJob names the job.
type ManifestJob struct {
	ID string `json:"id"`
}

// DeliveredAsset is an asset present in the ZIP, at Path.
type DeliveredAsset struct {
	Path             string           `json:"path"`
	Channel          domain.Channel   `json:"channel"`
	AssetKind        domain.AssetKind `json:"assetKind"`
	TaskID           string           `json:"taskId"`
	GuidelineVersion string           `json:"guidelineVersion"`
	ContentType      string           `json:"contentType"`
	// SizeBytes is the number of bytes written in the ZIP.
	SizeBytes int64 `json:"sizeBytes"`
}

// MissingAsset is an asset absent from the ZIP, with the reason.
type MissingAsset struct {
	Channel          domain.Channel   `json:"channel"`
	AssetKind        domain.AssetKind `json:"assetKind"`
	TaskID           string           `json:"taskId"`
	GuidelineVersion string           `json:"guidelineVersion"`
	// Error is nil when the campaign manager reported a failure without a reason.
	Error *MissingError `json:"error,omitempty"`
}

// MissingError is the reason an asset is missing.
type MissingError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// entryExtensions maps the content types allowed in a package to the
// extension of their ZIP entry. They are the asset types of file-service.
var entryExtensions = map[string]string{
	"text/markdown": ".md",
	"image/png":     ".png",
	"image/jpeg":    ".jpg",
	"image/webp":    ".webp",
	"video/mp4":     ".mp4",
}

// PlannedAsset is what to do with one asset of a package task.
type PlannedAsset struct {
	Asset domain.PackageAsset
	// Path is the ZIP entry of an asset to deliver, built from the channel,
	// the asset kind and the content type only (never from message text).
	// It is "" when Missing is set.
	Path string
	// ContentType is the canonical declared content type (no parameters).
	ContentType string
	// Missing is set when the asset cannot be delivered whatever file-service
	// holds: the task failed, or its content type is not allowed in a package.
	Missing *MissingAsset
}

// PlanPackage decides, for each asset of t in order, whether it is to be
// downloaded (with its entry path) or is missing. Paths are unique: a second
// asset with the same channel, kind and extension gets a "_2" suffix, and so
// on, in the order of the task.
//
// It returns an INVALID_MESSAGE *domain.TaskError when an asset names the
// package task itself, or when two delivered assets name the same file.
func PlanPackage(t domain.PackageTask) ([]PlannedAsset, error) {
	plan := make([]PlannedAsset, 0, len(t.Input.Assets))
	files := make(map[string]bool, len(t.Input.Assets))
	paths := make(map[string]bool, len(t.Input.Assets))
	for i, a := range t.Input.Assets {
		if a.TaskID == t.TaskID {
			return nil, domain.NewError(domain.CodeInvalidMessage,
				fmt.Errorf("assets[%d]: the package task cannot package itself", i))
		}
		p := PlannedAsset{Asset: a}
		if a.Status != domain.AssetSucceeded {
			p.Missing = failedAsset(a)
			plan = append(plan, p)
			continue
		}
		if files[a.FileID] {
			return nil, domain.NewError(domain.CodeInvalidMessage, fmt.Errorf("assets[%d]: fileId is duplicated", i))
		}
		files[a.FileID] = true

		ct, ext, ok := entryType(a.ContentType)
		if !ok {
			m := DemotedAsset(a, domain.CodeUnsupportedAssetKind)
			p.Missing = &m
			plan = append(plan, p)
			continue
		}
		p.ContentType = ct
		p.Path = uniquePath(paths, entryStem(a.Channel, a.AssetKind), ext)
		plan = append(plan, p)
	}
	return plan, nil
}

// entryType returns the canonical form of a declared content type and the
// extension of its entries; ok is false when the type is not allowed.
func entryType(contentType string) (canonical, ext string, ok bool) {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", "", false
	}
	ext, ok = entryExtensions[mediaType]
	return mediaType, ext, ok
}

// entryStem is "<channel>/<kind>" in lower case, e.g. "linkedin/post". Channels
// and kinds are validated enums (domain.PackageAsset.validate).
func entryStem(c domain.Channel, k domain.AssetKind) string {
	return strings.ToLower(string(c)) + "/" + strings.ToLower(string(k))
}

// uniquePath returns stem+ext, or stem_<n>+ext for the n-th use of it, and
// records the result in used.
func uniquePath(used map[string]bool, stem, ext string) string {
	p := stem + ext
	for n := 2; used[p]; n++ {
		p = stem + "_" + strconv.Itoa(n) + ext
	}
	used[p] = true
	return p
}

// failedAsset is the missing entry of an asset whose task failed. The code
// and the message come from the task (the worker that failed the asset):
// they are capped, and kept out of the logs.
func failedAsset(a domain.PackageAsset) *MissingAsset {
	m := missingOf(a)
	if a.Error != nil {
		m.Error = &MissingError{
			Code:    capRunes(a.Error.Code, maxMissingCodeRunes),
			Message: capRunes(a.Error.Message, maxMissingMessageRunes),
		}
	}
	return &m
}

// DemotedAsset is the missing entry of a delivered asset that cannot be put
// in the ZIP (e.g. INPUT_NOT_FOUND when file-service no longer has the file).
// The message is the constant message of code.
func DemotedAsset(a domain.PackageAsset, code domain.Code) MissingAsset {
	m := missingOf(a)
	m.Error = &MissingError{Code: string(code), Message: code.Message()}
	return m
}

func missingOf(a domain.PackageAsset) MissingAsset {
	return MissingAsset{
		Channel:          a.Channel,
		AssetKind:        a.AssetKind,
		TaskID:           a.TaskID,
		GuidelineVersion: a.GuidelineVersion,
	}
}

// capRunes cuts s to at most n runes; invalid UTF-8 is replaced.
func capRunes(s string, n int) string {
	s = strings.ToValidUTF8(s, "�")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ManifestBuilder collects the outcome of each asset of a package task. Call
// Deliver or Miss once per asset, in the order of the task.
type ManifestBuilder struct {
	m Manifest
}

// NewManifestBuilder starts the manifest of t, generated at at.
func NewManifestBuilder(t domain.PackageTask, at time.Time) *ManifestBuilder {
	return &ManifestBuilder{m: Manifest{
		SchemaVersion:       ManifestSchemaVersion,
		Campaign:            ManifestCampaign{ID: t.CampaignID, Name: t.Input.CampaignName},
		Job:                 ManifestJob{ID: t.JobID},
		GeneratedAt:         at.UTC().Format(manifestTimeLayout),
		BrandProfileVersion: t.Input.BrandProfileVersion,
		Delivered:           []DeliveredAsset{},
		Missing:             []MissingAsset{},
	}}
}

// Deliver records that p was written in the ZIP, sizeBytes long.
func (b *ManifestBuilder) Deliver(p PlannedAsset, sizeBytes int64) {
	a := p.Asset
	b.m.Delivered = append(b.m.Delivered, DeliveredAsset{
		Path:             p.Path,
		Channel:          a.Channel,
		AssetKind:        a.AssetKind,
		TaskID:           a.TaskID,
		GuidelineVersion: a.GuidelineVersion,
		ContentType:      p.ContentType,
		SizeBytes:        sizeBytes,
	})
}

// Miss records a missing asset.
func (b *ManifestBuilder) Miss(m MissingAsset) {
	b.m.Missing = append(b.m.Missing, m)
}

// Manifest returns the manifest, with its status.
func (b *ManifestBuilder) Manifest() Manifest {
	m := b.m
	m.Delivered = append([]DeliveredAsset{}, m.Delivered...)
	m.Missing = append([]MissingAsset{}, m.Missing...)
	switch {
	case len(m.Delivered) == 0:
		m.Status = PackageFailed
	case len(m.Missing) == 0:
		m.Status = PackageSucceeded
	default:
		m.Status = PackagePartiallySucceeded
	}
	return m
}

// errEmptyManifest is returned by Encode for a manifest that lists nothing.
var errEmptyManifest = errors.New("manifest lists no asset")

// Encode returns manifest.json: indented JSON, ending with a newline.
func (m Manifest) Encode() ([]byte, error) {
	if len(m.Delivered)+len(m.Missing) == 0 {
		return nil, errEmptyManifest
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
