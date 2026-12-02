package domain_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

var testEnvelope = domain.Envelope{
	MessageID:     "msg_001",
	MessageType:   "campaign.generation.requested",
	SchemaVersion: "1.1",
	JobID:         "job_789",
	TaskID:        "task_789_linkedin_post",
	CampaignID:    "cmp_123",
	CompanyID:     "company_001",
	TaskType:      domain.TaskTypeText,
	Run:           1,
	Attempt:       1,
	CorrelationID: "c0a8-41f2-job_789",
}

// The time zone must not leak into occurredAt: it is always UTC.
var testTime = time.Date(2026, 11, 6, 11, 15, 30, 123456789, time.FixedZone("CET", 3600))

func commonFields(messageType string) string {
	return fmt.Sprintf(`
		"messageId": %q,
		"messageType": %q,
		"schemaVersion": "1.0",
		"jobId": "job_789",
		"taskId": "task_789_linkedin_post",
		"campaignId": "cmp_123",
		"companyId": "company_001",
		"taskType": "TEXT_GENERATION",
		"run": 1,
		"attempt": 1,
		"correlationId": "c0a8-41f2-job_789",
		"occurredAt": "2026-11-06T10:15:30.123Z"`,
		domain.ResultMessageID("task_789_linkedin_post", 1, 1, messageType), messageType)
}

func marshal(t *testing.T, r domain.Result) string {
	t.Helper()
	out, err := json.Marshal(r)
	require.NoError(t, err)
	return string(out)
}

func TestStartedHasNoAssetsNorError(t *testing.T) {
	got := marshal(t, domain.NewStarted(testEnvelope, testTime))
	assert.JSONEq(t, `{`+commonFields(domain.MessageTypeStarted)+`}`, got)
}

func TestSucceeded(t *testing.T) {
	assets := []domain.ResultAsset{{FileID: "file_900", Kind: "POST", ContentType: "text/markdown", SizeBytes: 1834}}
	got := marshal(t, domain.NewSucceeded(testEnvelope, assets, testTime))
	assert.JSONEq(t, `{`+commonFields(domain.MessageTypeSucceeded)+`,
		"assets": [{"fileId": "file_900", "kind": "POST", "contentType": "text/markdown", "sizeBytes": 1834}],
		"error": null
	}`, got)
}

func TestFailed(t *testing.T) {
	te := domain.NewError(domain.CodeOutputConstraintViolation, errors.New("body has 3500 characters"))
	got := marshal(t, domain.NewFailed(testEnvelope, te, testTime))
	assert.JSONEq(t, `{`+commonFields(domain.MessageTypeFailed)+`,
		"assets": [],
		"error": {
			"code": "OUTPUT_CONSTRAINT_VIOLATION",
			"message": "The generated text does not follow the channel format rules.",
			"retryable": false,
			"retriesExhausted": false
		}
	}`, got)
	assert.NotContains(t, got, "3500", "the technical detail must not be published")
}

func TestFailedRetriesExhausted(t *testing.T) {
	timeout := domain.NewError(domain.CodeAIProviderTimeout, nil)
	tests := []struct {
		name    string
		te      *domain.TaskError
		attempt int
		want    bool
	}{
		{"retryable on last attempt", timeout, domain.MaxAttempts, true},
		{"retryable before last attempt", timeout, domain.MaxAttempts - 1, false},
		{"not retryable on last attempt", domain.NewError(domain.CodeInvalidMessage, nil), domain.MaxAttempts, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := testEnvelope
			e.Attempt = tt.attempt
			r := domain.NewFailed(e, tt.te, testTime)
			assert.Equal(t, tt.want, r.Error.RetriesExhausted)
		})
	}
}

func TestResultMessageIDIsDeterministic(t *testing.T) {
	id := domain.ResultMessageID("task_1", 1, 2, domain.MessageTypeFailed)
	assert.Regexp(t, `^msg_[0-9a-f]{24}$`, id)
	assert.Equal(t, id, domain.ResultMessageID("task_1", 1, 2, domain.MessageTypeFailed))

	others := []string{
		domain.ResultMessageID("task_2", 1, 2, domain.MessageTypeFailed),
		domain.ResultMessageID("task_1", 2, 2, domain.MessageTypeFailed),
		domain.ResultMessageID("task_1", 1, 3, domain.MessageTypeFailed),
		domain.ResultMessageID("task_1", 1, 2, domain.MessageTypeStarted),
	}
	for _, other := range others {
		assert.NotEqual(t, id, other)
	}
}
