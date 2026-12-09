package domain_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// The contracts (contracts/*.schema.json) are written by hand and shared with
// the other teams. These tests check that the examples follow them and that
// the worker's own messages follow them.

var updateExamples = flag.Bool("update", false, "rewrite the result examples in contracts/examples")

var contractsDir = filepath.Join("..", "..", "contracts")

func compileSchema(t *testing.T, messageType string) *jsonschema.Schema {
	t.Helper()
	path, err := filepath.Abs(filepath.Join(contractsDir, messageType+".schema.json"))
	require.NoError(t, err)
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	s, err := c.Compile(path)
	require.NoError(t, err)
	return s
}

func validate(t *testing.T, s *jsonschema.Schema, raw []byte) error {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	require.NoError(t, err)
	return s.Validate(v)
}

func readExample(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(contractsDir, "examples", name))
	require.NoError(t, err)
	return raw
}

// resultExamples are the result messages of the examples, built with the same
// constructors the worker uses.
func resultExamples(t *testing.T) map[string]domain.Result {
	t.Helper()
	text, err := domain.DecodeTextTask(readExample(t, "campaign.generation.requested.json"))
	require.NoError(t, err)
	pkg, err := domain.DecodePackageTask(readExample(t, "campaign.package.requested.json"))
	require.NoError(t, err)
	at := time.Date(2026, 11, 6, 10, 15, 30, 123_000_000, time.UTC)

	lastAttempt := text.Envelope
	lastAttempt.Attempt = domain.MaxAttempts
	return map[string]domain.Result{
		"campaign.task.started.json": domain.NewStarted(text.Envelope, at),
		"campaign.task.succeeded.json": domain.NewSucceeded(text.Envelope, []domain.ResultAsset{
			{FileID: "file_900", Kind: domain.KindPost, ContentType: "text/markdown", SizeBytes: 1834,
				Generation: &domain.Generation{
					Provider: "openai", Model: "gpt-4o-mini-2024-07-18", PromptTemplateVersion: "1",
					InputTokens: 1250, OutputTokens: 310, LLMCalls: 1,
				}},
		}, at),
		"campaign.task.succeeded.package.json": domain.NewSucceeded(pkg.Envelope, []domain.ResultAsset{
			{FileID: "file_950", Kind: domain.KindPackage, ContentType: "application/zip", SizeBytes: 482113},
		}, at),
		"campaign.task.failed.json": domain.NewFailed(lastAttempt,
			domain.NewError(domain.CodeAIProviderTimeout, errors.New("detail never published")), at),
	}
}

// TestResultExamples writes the result examples with -update, and otherwise
// checks that they are exactly what the worker publishes.
func TestResultExamples(t *testing.T) {
	for name, r := range resultExamples(t) {
		t.Run(name, func(t *testing.T) {
			got, err := json.MarshalIndent(r, "", "  ")
			require.NoError(t, err)
			got = append(got, '\n')
			path := filepath.Join(contractsDir, "examples", name)
			if *updateExamples {
				require.NoError(t, os.WriteFile(path, got, 0o600))
			}
			assert.Equal(t, string(readExample(t, name)), string(got), "run go test ./internal/domain -update")
		})
	}
}

func TestExamplesFollowSchemas(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join(contractsDir, "examples"))
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	for _, e := range entries {
		t.Run(e.Name(), func(t *testing.T) {
			raw := readExample(t, e.Name())
			var head struct {
				MessageType string `json:"messageType"`
			}
			require.NoError(t, json.Unmarshal(raw, &head))
			assert.True(t, strings.HasPrefix(e.Name(), head.MessageType+"."), "file name starts with the messageType")
			assert.NoError(t, validate(t, compileSchema(t, head.MessageType), raw))
		})
	}
}

// Every error code the worker can publish is allowed by the failed schema,
// on every attempt.
func TestFailedResultsFollowSchema(t *testing.T) {
	s := compileSchema(t, domain.MessageTypeFailed)
	text, err := domain.DecodeTextTask(readExample(t, "campaign.generation.requested.json"))
	require.NoError(t, err)
	codes := []domain.Code{
		domain.CodeInvalidMessage, domain.CodeUnsupportedAssetKind, domain.CodeInputNotFound,
		domain.CodeInputTooLarge, domain.CodeTenantMismatch, domain.CodeGuidelineVersionMismatch,
		domain.CodeAIProviderRejected, domain.CodeAIContentRefused, domain.CodeOutputConstraintViolation,
		domain.CodeAIProviderTimeout, domain.CodeAIProviderRateLimited, domain.CodeAIProviderUnavailable,
		domain.CodeCircuitOpen, domain.CodeDependencyUnavailable, domain.CodeInternalError,
	}
	for _, code := range codes {
		for attempt := 1; attempt <= domain.MaxAttempts; attempt++ {
			e := text.Envelope
			e.Attempt = attempt
			raw, err := json.Marshal(domain.NewFailed(e, domain.NewError(code, nil), time.Now()))
			require.NoError(t, err)
			assert.NoError(t, validate(t, s, raw), "%s attempt %d", code, attempt)
		}
	}
}

// The schemas reject what the worker would reject or never send.
func TestSchemasRejectInvalidMessages(t *testing.T) {
	edit := func(name string, fn func(m map[string]any)) []byte {
		var m map[string]any
		require.NoError(t, json.Unmarshal(readExample(t, name), &m))
		fn(m)
		out, err := json.Marshal(m)
		require.NoError(t, err)
		return out
	}
	input := func(m map[string]any) map[string]any { return m["input"].(map[string]any) }

	tests := map[string]struct {
		messageType string
		body        []byte
	}{
		"asset kind not in the channel catalogue": {"campaign.generation.requested",
			edit("campaign.generation.requested.json", func(m map[string]any) { input(m)["assetKind"] = "VIDEO_SCRIPT" })},
		"attempt above 4": {"campaign.generation.requested",
			edit("campaign.generation.requested.json", func(m map[string]any) { m["attempt"] = 5 })},
		"missing analysis": {"campaign.generation.requested",
			edit("campaign.generation.requested.json", func(m map[string]any) { delete(input(m), "analysis") })},
		"bad id": {"campaign.generation.requested",
			edit("campaign.generation.requested.json", func(m map[string]any) { m["taskId"] = "../etc" })},
		"succeeded asset without fileId": {"campaign.package.requested",
			edit("campaign.package.requested.json", func(m map[string]any) {
				delete(input(m)["assets"].([]any)[0].(map[string]any), "fileId")
			})},
		"started with assets": {"campaign.task.started",
			edit("campaign.task.started.json", func(m map[string]any) { m["assets"] = []any{} })},
		"succeeded without assets": {"campaign.task.succeeded",
			edit("campaign.task.succeeded.json", func(m map[string]any) { m["assets"] = []any{} })},
		"failed with an unknown code": {"campaign.task.failed",
			edit("campaign.task.failed.json", func(m map[string]any) { m["error"].(map[string]any)["code"] = "BOOM" })},
		"occurredAt not UTC": {"campaign.task.failed",
			edit("campaign.task.failed.json", func(m map[string]any) { m["occurredAt"] = "2026-11-06T11:15:30.123+01:00" })},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, validate(t, compileSchema(t, tt.messageType), tt.body))
		})
	}
}
