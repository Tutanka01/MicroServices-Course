package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Message limits.
const (
	// MaxBodyBytes is the largest task message the worker accepts.
	MaxBodyBytes = 256 << 10
	// MaxAttempts is the number of attempts of a task, first one included (BR7).
	MaxAttempts = 4
	// MaxPackageAssets is the largest asset list of a packaging task.
	MaxPackageAssets = 50
	// maxCampaignNameRunes caps the campaign name written in the manifest.
	maxCampaignNameRunes = 200
)

var (
	idPattern            = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	versionPattern       = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	correlationIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	// mediaKindPattern accepts the media kinds of the media-worker (IMAGE, VIDEO…),
	// which are not in this worker's catalogue. Kinds end up in ZIP entry names.
	mediaKindPattern = regexp.MustCompile(`^[A-Z][A-Z_]{0,31}$`)
)

// ErrMalformed marks a message that cannot be tied to a task: too large, not
// JSON, or without valid IDs. No result can be published for it; it goes to the
// dead-letter queue.
var ErrMalformed = errors.New("malformed message")

// Envelope holds the fields shared by every task message. Unknown fields are
// ignored, so that the campaign manager can add fields without breaking us.
type Envelope struct {
	MessageID     string   `json:"messageId"`
	MessageType   string   `json:"messageType"`
	SchemaVersion string   `json:"schemaVersion"`
	JobID         string   `json:"jobId"`
	TaskID        string   `json:"taskId"`
	CampaignID    string   `json:"campaignId"`
	CompanyID     string   `json:"companyId"`
	TaskType      TaskType `json:"taskType"`
	// Run is the run of the task (≥ 1). It goes up when the user relaunches the task.
	Run int `json:"run"`
	// Attempt is the attempt within the run, from 1 to MaxAttempts.
	Attempt       int    `json:"attempt"`
	CorrelationID string `json:"correlationId"`
}

// DecodeEnvelope decodes only the envelope of a task message. It fails with
// ErrMalformed when no result can be reported for the message.
//
// A message that passes here but fails the full decoding (DecodeTextTask,
// DecodePackageTask) is answered with a task.failed result.
func DecodeEnvelope(body []byte) (Envelope, error) {
	if len(body) > MaxBodyBytes {
		return Envelope{}, fmt.Errorf("%w: body is %d bytes, limit is %d", ErrMalformed, len(body), MaxBodyBytes)
	}
	var e Envelope
	if err := json.Unmarshal(body, &e); err != nil {
		return Envelope{}, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	if err := e.checkIDs(); err != nil {
		return Envelope{}, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	return e, nil
}

// ValidID reports whether id has the format of the IDs in messages (jobId,
// taskId, fileId…): 1 to 64 letters, digits, "_" or "-".
func ValidID(id string) bool { return idPattern.MatchString(id) }

// ValidCorrelationID reports whether id can be used as a correlation ID.
func ValidCorrelationID(id string) bool { return correlationIDPattern.MatchString(id) }

// checkIDs checks the IDs needed to report a result.
func (e Envelope) checkIDs() error {
	ids := []struct{ name, value string }{
		{"jobId", e.JobID},
		{"taskId", e.TaskID},
		{"campaignId", e.CampaignID},
		{"companyId", e.CompanyID},
	}
	for _, id := range ids {
		if !idPattern.MatchString(id.value) {
			return fmt.Errorf("%s is missing or invalid", id.name)
		}
	}
	return nil
}

func (e Envelope) validate(want TaskType) error {
	if err := e.checkIDs(); err != nil {
		return invalid(err)
	}
	switch {
	case !idPattern.MatchString(e.MessageID):
		return invalidf("messageId is missing or invalid")
	case !strings.HasPrefix(e.SchemaVersion, "1."):
		return invalidf("schemaVersion %.16q is not supported", e.SchemaVersion)
	case e.TaskType != want:
		return invalidf("taskType %.32q, want %s", e.TaskType, want)
	case e.Run < 1:
		return invalidf("run %d is below 1", e.Run)
	case e.Attempt < 1 || e.Attempt > MaxAttempts:
		return invalidf("attempt %d is outside [1, %d]", e.Attempt, MaxAttempts)
	}
	return nil
}

// TextTask asks for one text asset (queue campaign.generation, schema 1.1).
type TextTask struct {
	Envelope
	Input TextInput `json:"input"`
}

// TextInput is the input of a text task. The campaign manager also sends
// briefFileId, which the worker ignores: it works from the analysis.
type TextInput struct {
	Channel   Channel   `json:"channel"`
	AssetKind AssetKind `json:"assetKind"`
	// BrandProfileVersion and GuidelineVersion are pinned when the job starts (BR5).
	BrandProfileVersion string    `json:"brandProfileVersion"`
	GuidelineVersion    string    `json:"guidelineVersion"`
	Analysis            *Analysis `json:"analysis"`
}

// Analysis is the brief analysis produced by the analysis-worker
// (output.summary), copied by the campaign manager into each text task.
// Only Summary and KeyMessages are required.
type Analysis struct {
	SourceLanguage string   `json:"sourceLanguage,omitempty"`
	Summary        string   `json:"summary"`
	Objectives     []string `json:"objectives,omitempty"`
	TargetAudience string   `json:"targetAudience,omitempty"`
	KeyMessages    []string `json:"keyMessages"`
	ProductFacts   []string `json:"productFacts,omitempty"`
	Tone           string   `json:"tone,omitempty"`
	CallToAction   string   `json:"callToAction,omitempty"`
}

// DecodeTextTask decodes and validates a text task. Errors are *TaskError.
func DecodeTextTask(body []byte) (TextTask, error) {
	var t TextTask
	if err := decode(body, &t); err != nil {
		return t, err
	}
	return t, t.Validate()
}

// Validate checks the task. Errors are *TaskError (INVALID_MESSAGE or
// UNSUPPORTED_ASSET_KIND).
func (t TextTask) Validate() error {
	if err := t.validate(TaskTypeText); err != nil {
		return err
	}
	in := t.Input
	switch {
	case !in.Channel.Valid():
		return invalidf("channel %.32q is not supported", in.Channel)
	case !IsTextAsset(in.Channel, in.AssetKind):
		return NewError(CodeUnsupportedAssetKind,
			fmt.Errorf("asset kind %.32q is not generated for channel %s", in.AssetKind, in.Channel))
	case !versionPattern.MatchString(in.BrandProfileVersion):
		return invalidf("brandProfileVersion is missing or invalid")
	case !versionPattern.MatchString(in.GuidelineVersion):
		return invalidf("guidelineVersion is missing or invalid")
	case in.Analysis == nil:
		return invalidf("analysis is missing")
	case strings.TrimSpace(in.Analysis.Summary) == "":
		return invalidf("analysis.summary is empty")
	case len(in.Analysis.KeyMessages) == 0:
		return invalidf("analysis.keyMessages is empty")
	}
	return nil
}

// PackageTask asks for the campaign ZIP and its manifest (queue campaign.package).
type PackageTask struct {
	Envelope
	Input PackageInput `json:"input"`
}

// PackageInput lists every asset of the job, delivered or not.
type PackageInput struct {
	CampaignName        string         `json:"campaignName"`
	BrandProfileVersion string         `json:"brandProfileVersion"`
	Assets              []PackageAsset `json:"assets"`
}

// AssetStatus is the final status of an asset task.
type AssetStatus string

// Asset statuses.
const (
	AssetSucceeded AssetStatus = "SUCCEEDED"
	AssetFailed    AssetStatus = "FAILED"
)

// PackageAsset is one asset of the job. FileID, ContentType and SizeBytes are
// set when Status is SUCCEEDED; Error may be set when it is FAILED.
type PackageAsset struct {
	TaskID           string      `json:"taskId"`
	TaskType         TaskType    `json:"taskType"`
	Channel          Channel     `json:"channel"`
	AssetKind        AssetKind   `json:"assetKind"`
	Status           AssetStatus `json:"status"`
	GuidelineVersion string      `json:"guidelineVersion"`
	FileID           string      `json:"fileId,omitempty"`
	ContentType      string      `json:"contentType,omitempty"`
	SizeBytes        int64       `json:"sizeBytes,omitempty"`
	Error            *AssetError `json:"error,omitempty"`
}

// AssetError is the error reported by the worker that failed the asset.
type AssetError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// DecodePackageTask decodes and validates a packaging task. Errors are *TaskError.
func DecodePackageTask(body []byte) (PackageTask, error) {
	var t PackageTask
	if err := decode(body, &t); err != nil {
		return t, err
	}
	return t, t.Validate()
}

// Validate checks the task. Errors are *TaskError (INVALID_MESSAGE).
func (t PackageTask) Validate() error {
	if err := t.validate(TaskTypePackaging); err != nil {
		return err
	}
	in := t.Input
	switch {
	case strings.TrimSpace(in.CampaignName) == "":
		return invalidf("campaignName is empty")
	case utf8.RuneCountInString(in.CampaignName) > maxCampaignNameRunes:
		return invalidf("campaignName is longer than %d characters", maxCampaignNameRunes)
	case !versionPattern.MatchString(in.BrandProfileVersion):
		return invalidf("brandProfileVersion is missing or invalid")
	case len(in.Assets) == 0:
		return invalidf("assets is empty")
	case len(in.Assets) > MaxPackageAssets:
		return invalidf("assets has %d entries, limit is %d", len(in.Assets), MaxPackageAssets)
	}
	seen := make(map[string]bool, len(in.Assets))
	for i, a := range in.Assets {
		if err := a.validate(); err != nil {
			return invalid(fmt.Errorf("assets[%d]: %w", i, err))
		}
		if seen[a.TaskID] {
			return invalidf("assets[%d]: taskId is duplicated", i)
		}
		seen[a.TaskID] = true
	}
	return nil
}

func (a PackageAsset) validate() error {
	if !idPattern.MatchString(a.TaskID) {
		return errors.New("taskId is missing or invalid")
	}
	if !a.Channel.Valid() {
		return fmt.Errorf("channel %.32q is not supported", a.Channel)
	}
	switch a.TaskType {
	case TaskTypeText:
		if !IsTextAsset(a.Channel, a.AssetKind) {
			return fmt.Errorf("text asset kind %.32q is not in the catalogue of %s", a.AssetKind, a.Channel)
		}
	case TaskTypeMedia:
		if !mediaKindPattern.MatchString(string(a.AssetKind)) {
			return errors.New("media assetKind is missing or invalid")
		}
	default:
		return fmt.Errorf("taskType %.32q is not an asset task", a.TaskType)
	}
	if !versionPattern.MatchString(a.GuidelineVersion) {
		return errors.New("guidelineVersion is missing or invalid")
	}
	switch a.Status {
	case AssetSucceeded:
		switch {
		case !idPattern.MatchString(a.FileID):
			return errors.New("fileId is missing or invalid")
		case a.ContentType == "":
			return errors.New("contentType is missing")
		case a.SizeBytes <= 0:
			return errors.New("sizeBytes must be positive")
		}
	case AssetFailed:
	default:
		return fmt.Errorf("status %.32q is not a final status", a.Status)
	}
	return nil
}

func decode(body []byte, v any) error {
	if len(body) > MaxBodyBytes {
		return invalidf("body is %d bytes, limit is %d", len(body), MaxBodyBytes)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return invalid(err)
	}
	return nil
}

func invalid(err error) error { return NewError(CodeInvalidMessage, err) }

func invalidf(format string, args ...any) error { return invalid(fmt.Errorf(format, args...)) }
