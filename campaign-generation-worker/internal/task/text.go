package task

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
)

// Profiles reads brand profiles (auth-company; implemented by the HTTP client).
//
// Profile returns the brand profile of companyID at the pinned version. Errors
// are *domain.TaskError: INPUT_NOT_FOUND (404), DEPENDENCY_UNAVAILABLE
// (timeout, 5xx), INPUT_TOO_LARGE (answer over the size limit). A cancelled
// ctx gives an error wrapping context.Canceled.
type Profiles interface {
	Profile(ctx context.Context, companyID, version string) (domain.BrandProfile, error)
}

// Guidelines reads channel guidelines (best-practices; implemented by the
// HTTP client).
//
// Guideline returns the guideline of channel at the pinned version. Errors
// are as for Profiles.
type Guidelines interface {
	Guideline(ctx context.Context, channel domain.Channel, version string) (domain.Guideline, error)
}

// LLM turns a request into a valid output, repair call included
// (implemented by llm.Generator, whose CallTimeout bounds each call).
//
// Errors are *domain.TaskError (AI_PROVIDER_*, AI_CONTENT_REFUSED,
// OUTPUT_CONSTRAINT_VIOLATION, CIRCUIT_OPEN); a cancelled ctx gives an error
// wrapping context.Canceled.
type LLM interface {
	Generate(ctx context.Context, req llm.Request) (llm.Generation, error)
}

// TextHandler generates the text asset of a TEXT_GENERATION task: it fetches
// the brand profile and the channel guideline at their pinned versions (BR5),
// builds the prompt with the analysis of the task, generates and checks the
// text, renders it as Markdown and stores it in file-service.
//
// Nothing of the prompt, the analysis, the profile or the generated text is
// logged, and errors from the dependencies keep their code only: their text
// (bodies, provider messages) never reaches the logs or the results.
type TextHandler struct {
	Profiles   Profiles
	Guidelines Guidelines
	LLM        LLM
	Files      Files
}

var _ Handler = TextHandler{}

// Handle implements Handler.
func (h TextHandler) Handle(ctx context.Context, body []byte) ([]domain.ResultAsset, error) {
	t, err := domain.DecodeTextTask(body)
	if err != nil {
		return nil, err
	}
	in := t.Input
	log := logging.FromContext(ctx)

	profile, err := h.Profiles.Profile(ctx, t.CompanyID, in.BrandProfileVersion)
	if err != nil {
		return nil, stepError("fetch brand profile", err, dependencyCodes)
	}
	if profile.CompanyID != t.CompanyID {
		return nil, tenantMismatch(log, "brand_profile")
	}
	if profile.Version != in.BrandProfileVersion {
		// No dedicated code: the pinned version was not found.
		return nil, domain.NewError(domain.CodeInputNotFound,
			errors.New("auth-company answered with another brand profile version than the pinned one"))
	}

	guideline, err := h.Guidelines.Guideline(ctx, in.Channel, in.GuidelineVersion)
	if err != nil {
		return nil, stepError("fetch channel guideline", err, dependencyCodes)
	}
	if guideline.Channel != in.Channel || guideline.Version != in.GuidelineVersion {
		return nil, domain.NewError(domain.CodeGuidelineVersionMismatch,
			errors.New("best-practices answered with another channel or version than the pinned one"))
	}

	req, err := llm.BuildRequest(llm.PromptInput{
		Channel:   in.Channel,
		Kind:      in.AssetKind,
		Analysis:  *in.Analysis, // checked by DecodeTextTask
		Brand:     profile,
		Guideline: guideline,
	})
	if err != nil {
		return nil, stepError("build prompt", err, internalCodes)
	}
	gen, err := h.LLM.Generate(ctx, req)
	if err != nil {
		if len(gen.Violations) > 0 {
			// Violations name a field and a rule; they never quote the text.
			log.Warn("generated text broke the format rules", slog.Int("llmCalls", gen.Calls),
				slog.Any("violations", violationList(gen.Violations)))
		}
		return nil, stepError("generate text", err, llmCodes)
	}

	doc := []byte(llm.Render(in.AssetKind, gen.Output))
	if len(doc) == 0 {
		return nil, domain.NewError(domain.CodeInternalError, errors.New("rendered text asset is empty"))
	}
	sum := sha256.Sum256(doc)
	digest := hex.EncodeToString(sum[:])
	stored, err := h.Files.Upload(ctx, Upload{
		CompanyID:   t.CompanyID,
		CampaignID:  t.CampaignID,
		TaskID:      t.TaskID,
		Run:         t.Run,
		Kind:        FileKindAsset,
		Filename:    assetFilename(in.Channel, in.AssetKind),
		ContentType: llm.ContentTypeMarkdown,
		Body:        bytes.NewReader(doc),
		Size:        int64(len(doc)),
		SHA256:      digest,
	})
	if err != nil {
		return nil, stepError("upload text asset", err, dependencyCodes)
	}
	if stored.CompanyID != t.CompanyID {
		return nil, tenantMismatch(log, "stored_file")
	}
	if !domain.ValidID(stored.FileID) || stored.SizeBytes <= 0 {
		return nil, domain.NewError(domain.CodeInternalError,
			errors.New("file-service answered without a valid fileId or size"))
	}
	if stored.SHA256 != "" && stored.SHA256 != digest {
		// Idempotent replay: this run's file was stored by an earlier delivery.
		log.Info("text asset already stored for this run, first file kept", slog.String("fileId", stored.FileID))
	}
	contentType := stored.ContentType
	if contentType == "" {
		contentType = llm.ContentTypeMarkdown
	}

	log.Info("text asset generated and stored",
		slog.String("fileId", stored.FileID),
		slog.Int64("sizeBytes", stored.SizeBytes),
		slog.Int("llmCalls", gen.Calls),
		slog.Int("violations", len(gen.Violations)),
		slog.String("model", gen.Model),
		slog.Int("inputTokens", gen.Usage.InputTokens),
		slog.Int("outputTokens", gen.Usage.OutputTokens),
	)
	return []domain.ResultAsset{{
		FileID:      stored.FileID,
		Kind:        in.AssetKind,
		ContentType: contentType,
		SizeBytes:   stored.SizeBytes,
		Generation: &domain.Generation{
			Provider:              gen.Provider,
			Model:                 gen.Model,
			PromptTemplateVersion: llm.PromptTemplateVersion,
			InputTokens:           gen.Usage.InputTokens,
			OutputTokens:          gen.Usage.OutputTokens,
			LLMCalls:              gen.Calls,
		},
	}}, nil
}

// assetFilename is the file name given to file-service, e.g. "linkedin_post.md".
func assetFilename(c domain.Channel, k domain.AssetKind) string {
	return strings.ToLower(string(c)+"_"+string(k)) + ".md"
}

func violationList(vs []llm.Violation) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = v.String()
	}
	return out
}

// stepCodes are the codes of a step's errors that are not a *domain.TaskError.
type stepCodes struct {
	timeout domain.Code // the context deadline expired
	other   domain.Code
}

var (
	dependencyCodes = stepCodes{timeout: domain.CodeDependencyUnavailable, other: domain.CodeDependencyUnavailable}
	llmCodes        = stepCodes{timeout: domain.CodeAIProviderTimeout, other: domain.CodeAIProviderUnavailable}
	internalCodes   = stepCodes{timeout: domain.CodeInternalError, other: domain.CodeInternalError}
)

// stepError returns the error of a failed step.
//
// A cancellation stays a cancellation (errors.Is context.Canceled), so that
// the task is requeued. Any other error becomes a *domain.TaskError that keeps
// the code, the retry policy and the Retry-After hint of err. In both cases the
// detail only names the step: the text of err may hold an upstream body or a
// provider message, even a secret, and the detail is logged.
func stepError(step string, err error, codes stepCodes) error {
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: %w", step, context.Canceled)
	}
	te, ok := errors.AsType[*domain.TaskError](err)
	switch {
	case ok:
	case errors.Is(err, context.DeadlineExceeded):
		te = domain.NewError(codes.timeout, nil)
	default:
		te = domain.NewError(codes.other, nil)
	}
	return &domain.TaskError{
		Code:       te.Code,
		Retryable:  te.Retryable,
		RetryAfter: te.RetryAfter,
		Err:        errors.New(step + " failed"),
	}
}

// tenantMismatch logs an object returned for another company (IDs only) and
// returns the TENANT_MISMATCH error.
func tenantMismatch(log *slog.Logger, object string) error {
	log.Error("object of another company returned", logging.Event("tenant_mismatch"), slog.String("object", object))
	return domain.NewError(domain.CodeTenantMismatch, errors.New(object+" belongs to another company"))
}
