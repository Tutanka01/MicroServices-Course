package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// Result message types, published on campaign.results.
const (
	MessageTypeStarted   = "campaign.task.started"
	MessageTypeSucceeded = "campaign.task.succeeded"
	MessageTypeFailed    = "campaign.task.failed"

	ResultSchemaVersion = "1.0"
)

// occurredAtLayout is RFC 3339 in UTC with a fixed millisecond precision.
const occurredAtLayout = "2006-01-02T15:04:05.000Z07:00"

// Result reports the progress or the outcome of a task attempt.
//
// task.started carries the common fields only; task.succeeded carries Assets
// and "error": null; task.failed carries "assets": [] and Error.
type Result struct {
	MessageID     string   `json:"messageId"`
	MessageType   string   `json:"messageType"`
	SchemaVersion string   `json:"schemaVersion"`
	JobID         string   `json:"jobId"`
	TaskID        string   `json:"taskId"`
	CampaignID    string   `json:"campaignId"`
	CompanyID     string   `json:"companyId"`
	TaskType      TaskType `json:"taskType"`
	Run           int      `json:"run"`
	Attempt       int      `json:"attempt"`
	CorrelationID string   `json:"correlationId"`
	// OccurredAt is stored as text so that a replayed result is byte-identical.
	OccurredAt string        `json:"occurredAt"`
	Assets     []ResultAsset `json:"assets"`
	Error      *ResultError  `json:"error"`
}

// ResultAsset is a file produced by the task.
//
// Kind is the input.assetKind of a text task (POST, ARTICLE…), or KindPackage
// for the ZIP of a packaging task.
type ResultAsset struct {
	FileID      string    `json:"fileId"`
	Kind        AssetKind `json:"kind"`
	ContentType string    `json:"contentType"`
	SizeBytes   int64     `json:"sizeBytes"`
	// Generation describes how a text asset was generated; nil for a package.
	// Optional field of schema 1.x, ignored by the campaign manager (it takes
	// the BR5 versions from the task it sent).
	Generation *Generation `json:"generation,omitempty"`
}

// Generation is the metadata of a generated text asset: never a prompt, a
// brief field or generated text.
type Generation struct {
	// Provider is "openai" or "simulated".
	Provider string `json:"provider"`
	// Model is the model that answered the last call, as reported by it.
	Model                 string `json:"model"`
	PromptTemplateVersion string `json:"promptTemplateVersion"`
	// InputTokens and OutputTokens sum every LLM call of the attempt.
	InputTokens  int `json:"inputTokens"`
	OutputTokens int `json:"outputTokens"`
	// LLMCalls is 1, or 2 when a repair call was needed.
	LLMCalls int `json:"llmCalls"`
}

// ResultError describes why a task failed. Message is the constant message of
// the code, never the technical detail.
type ResultError struct {
	Code             Code   `json:"code"`
	Message          string `json:"message"`
	Retryable        bool   `json:"retryable"`
	RetriesExhausted bool   `json:"retriesExhausted"`
}

// NewStarted returns the task.started event of the attempt described by e.
func NewStarted(e Envelope, at time.Time) Result {
	return newResult(e, MessageTypeStarted, at)
}

// NewSucceeded returns the task.succeeded result of the attempt described by e.
func NewSucceeded(e Envelope, assets []ResultAsset, at time.Time) Result {
	r := newResult(e, MessageTypeSucceeded, at)
	r.Assets = assets
	return r
}

// NewFailed returns the final task.failed result of the attempt described by e.
// Retries are exhausted when a retryable error happens on the last attempt.
func NewFailed(e Envelope, te *TaskError, at time.Time) Result {
	r := newResult(e, MessageTypeFailed, at)
	r.Error = &ResultError{
		Code:             te.Code,
		Message:          te.Code.Message(),
		Retryable:        te.Retryable,
		RetriesExhausted: te.Retryable && e.Attempt >= MaxAttempts,
	}
	return r
}

func newResult(e Envelope, messageType string, at time.Time) Result {
	return Result{
		MessageID:     ResultMessageID(e.TaskID, e.Run, e.Attempt, messageType),
		MessageType:   messageType,
		SchemaVersion: ResultSchemaVersion,
		JobID:         e.JobID,
		TaskID:        e.TaskID,
		CampaignID:    e.CampaignID,
		CompanyID:     e.CompanyID,
		TaskType:      e.TaskType,
		Run:           e.Run,
		Attempt:       e.Attempt,
		CorrelationID: e.CorrelationID,
		OccurredAt:    at.UTC().Format(occurredAtLayout),
	}
}

// ResultMessageID is deterministic: a result published again after a crash
// keeps its ID, so the campaign manager can drop the duplicate.
func ResultMessageID(taskID string, run, attempt int, messageType string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%d|%d|%s", taskID, run, attempt, messageType))
	return "msg_" + hex.EncodeToString(sum[:12])
}

// MarshalJSON writes the shape of each message type (see Result).
func (r Result) MarshalJSON() ([]byte, error) {
	type fields Result // same fields, without this method
	if r.MessageType == MessageTypeStarted {
		// The outer fields hide the embedded ones and are omitted when empty.
		return json.Marshal(struct {
			fields
			Assets []ResultAsset `json:"assets,omitempty"`
			Error  *ResultError  `json:"error,omitempty"`
		}{fields: fields(r)})
	}
	if r.Assets == nil {
		r.Assets = []ResultAsset{}
	}
	return json.Marshal(fields(r))
}
