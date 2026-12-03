package task_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/store"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

// --- fixtures (they match contracts/examples/campaign.generation.requested.json) ---

var (
	goodProfile = domain.BrandProfile{
		CompanyID: "company_001", Version: "brand_v3", Name: "Acme Pumps",
		Mission: "Pumps that save energy", Tone: "Confident",
	}
	goodGuideline = domain.Guideline{
		Channel: domain.ChannelLinkedIn, Version: "v2",
		Rules:   []string{"Open with a question"},
		Formats: map[domain.AssetKind]domain.FormatSpec{domain.KindPost: {MaxChars: 300, MinHashtags: 1, MaxHashtags: 5}},
	}
	goodOutput = llm.Output{
		Body:         "Is your plant paying too much for energy? Meet the X200.",
		Hashtags:     []string{"pumps", "energy"},
		CallToAction: "Book a demo",
	}
)

// --- fakes ---

// textDeps fakes auth-company, best-practices and the LLM provider. Each
// function can be replaced by a test.
type textDeps struct {
	profile   func(ctx context.Context, companyID, version string) (domain.BrandProfile, error)
	guideline func(ctx context.Context, c domain.Channel, version string) (domain.Guideline, error)
	generate  func(ctx context.Context, req llm.Request) (llm.Response, error)
	files     *fakeFiles

	mu             sync.Mutex
	profileCalls   []string
	guidelineCalls []string
	requests       []llm.Request
}

func newTextDeps() *textDeps {
	return &textDeps{
		profile: func(context.Context, string, string) (domain.BrandProfile, error) { return goodProfile, nil },
		guideline: func(context.Context, domain.Channel, string) (domain.Guideline, error) {
			return goodGuideline, nil
		},
		generate: func(context.Context, llm.Request) (llm.Response, error) {
			return llm.Response{Output: goodOutput, Model: "fake-1"}, nil
		},
		files: newFakeFiles(),
	}
}

func (d *textDeps) Profile(ctx context.Context, companyID, version string) (domain.BrandProfile, error) {
	d.mu.Lock()
	d.profileCalls = append(d.profileCalls, companyID+"/"+version)
	d.mu.Unlock()
	return d.profile(ctx, companyID, version)
}

func (d *textDeps) Guideline(ctx context.Context, c domain.Channel, version string) (domain.Guideline, error) {
	d.mu.Lock()
	d.guidelineCalls = append(d.guidelineCalls, string(c)+"/"+version)
	d.mu.Unlock()
	return d.guideline(ctx, c, version)
}

// Generate implements llm.Provider.
func (d *textDeps) Generate(ctx context.Context, req llm.Request) (llm.Response, error) {
	d.mu.Lock()
	d.requests = append(d.requests, req)
	d.mu.Unlock()
	return d.generate(ctx, req)
}

func (d *textDeps) Name() string { return "fake" }

// handler returns the handler under test, with the real llm.Generator around
// the fake provider (repair policy and per-call timeout included).
func (d *textDeps) handler(callTimeout time.Duration) task.TextHandler {
	return task.TextHandler{
		Profiles:   d,
		Guidelines: d,
		LLM:        llm.Generator{Provider: d, CallTimeout: callTimeout},
		Files:      d.files,
	}
}

// fakeFiles is an idempotent file store, keyed like file-service on
// (companyId, taskId, run, kind).
type fakeFiles struct {
	mu      sync.Mutex
	uploads []task.Upload
	bodies  [][]byte
	stored  map[string]task.StoredFile
	// upload replaces the normal behaviour when set.
	upload func(ctx context.Context, u task.Upload) (task.StoredFile, error)
}

func newFakeFiles() *fakeFiles { return &fakeFiles{stored: map[string]task.StoredFile{}} }

func (f *fakeFiles) Upload(ctx context.Context, u task.Upload) (task.StoredFile, error) {
	body, err := io.ReadAll(u.Body)
	if err != nil {
		return task.StoredFile{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads = append(f.uploads, u)
	f.bodies = append(f.bodies, body)
	if f.upload != nil {
		return f.upload(ctx, u)
	}
	key := fmt.Sprintf("%s|%s|%d|%s", u.CompanyID, u.TaskID, u.Run, u.Kind)
	sf, ok := f.stored[key]
	if !ok {
		sum := sha256.Sum256(body)
		sf = task.StoredFile{
			FileID: fmt.Sprintf("file_%d", len(f.stored)+1), CompanyID: u.CompanyID,
			ContentType: u.ContentType, SizeBytes: int64(len(body)), SHA256: hex.EncodeToString(sum[:]),
		}
		f.stored[key] = sf
	}
	return sf, nil
}

func (f *fakeFiles) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.uploads)
}

// textTask returns the text task fixture with changes applied to its input.
func textTask(t *testing.T, run int, input map[string]any) []byte {
	t.Helper()
	m := decode(t, taskBody(t, run, 1))
	in := m["input"].(map[string]any)
	for k, v := range input {
		in[k] = v
	}
	out, err := json.Marshal(m)
	require.NoError(t, err)
	return out
}

func taskErr(t *testing.T, err error) *domain.TaskError {
	t.Helper()
	te, ok := errors.AsType[*domain.TaskError](err)
	require.True(t, ok, "want a *domain.TaskError, got %v", err)
	return te
}

// --- tests ---

func TestTextHandlerSuccess(t *testing.T) {
	d := newTextDeps()
	assets, err := d.handler(time.Second).Handle(context.Background(), taskBody(t, 1, 1))
	require.NoError(t, err)

	assert.Equal(t, []string{"company_001/brand_v3"}, d.profileCalls, "pinned brand profile version")
	assert.Equal(t, []string{"LINKEDIN/v2"}, d.guidelineCalls, "pinned guideline version")

	require.Len(t, d.requests, 1)
	req := d.requests[0]
	assert.Equal(t, domain.ChannelLinkedIn, req.Channel)
	assert.Equal(t, domain.KindPost, req.Kind)
	assert.Contains(t, req.User, "Acme Pumps", "brand profile in the prompt")
	assert.Contains(t, req.User, "30% lower energy use", "analysis from input.analysis in the prompt")
	assert.Contains(t, req.System, "Open with a question", "guideline rules in the prompt")
	assert.Equal(t, 300, req.Format.MaxChars)

	require.Len(t, d.files.uploads, 1)
	up, body := d.files.uploads[0], d.files.bodies[0]
	assert.Equal(t, llm.Render(domain.KindPost, llm.Normalize(domain.KindPost, goodOutput, req.Format)), string(body))
	sum := sha256.Sum256(body)
	assert.Equal(t, task.Upload{
		CompanyID: "company_001", CampaignID: "cmp_123", TaskID: "task_789_linkedin_post", Run: 1,
		Kind: task.FileKindAsset, Filename: "linkedin_post.md", ContentType: "text/markdown",
		Body: up.Body, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:]),
	}, up)

	assert.Equal(t, []domain.ResultAsset{{
		FileID: "file_1", Kind: domain.KindPost, ContentType: "text/markdown", SizeBytes: int64(len(body)),
		Generation: &domain.Generation{
			Provider: "fake", Model: "fake-1", PromptTemplateVersion: llm.PromptTemplateVersion, LLMCalls: 1,
		},
	}}, assets)
}

// A redelivery uploads with the same (companyId, taskId, run): file-service
// returns the first file, and the result describes that file, even if the new
// text differs. A new run stores a new file.
func TestTextHandlerRedeliveryReusesTheFile(t *testing.T) {
	d := newTextDeps()
	h := d.handler(time.Second)
	first, err := h.Handle(context.Background(), taskBody(t, 1, 1))
	require.NoError(t, err)

	d.generate = func(context.Context, llm.Request) (llm.Response, error) {
		out := goodOutput
		out.Body = "A different text the second time, longer than the first one was."
		return llm.Response{Output: out}, nil
	}
	again, err := h.Handle(context.Background(), taskBody(t, 1, 2))
	require.NoError(t, err)
	require.Len(t, again, 1)
	first[0].Generation, again[0].Generation = nil, nil // the metadata of each attempt
	assert.Equal(t, first, again, "same fileId and the stored file's size")

	require.Len(t, d.files.uploads, 2)
	key := func(u task.Upload) string { return fmt.Sprint(u.CompanyID, u.TaskID, u.Run, u.Kind) }
	assert.Equal(t, key(d.files.uploads[0]), key(d.files.uploads[1]))

	next, err := h.Handle(context.Background(), taskBody(t, 2, 1))
	require.NoError(t, err)
	assert.NotEqual(t, first[0].FileID, next[0].FileID, "a new run is a new file")
}

func TestTextHandlerErrors(t *testing.T) {
	notFound := domain.NewError(domain.CodeInputNotFound, errors.New("404"))
	unavailable := domain.NewError(domain.CodeDependencyUnavailable, errors.New("503"))
	providerErr := func(code domain.Code) func(context.Context, llm.Request) (llm.Response, error) {
		return func(context.Context, llm.Request) (llm.Response, error) {
			return llm.Response{}, domain.NewError(code, errors.New("provider says no"))
		}
	}
	profileErr := func(err error) func(*textDeps) {
		return func(d *textDeps) {
			d.profile = func(context.Context, string, string) (domain.BrandProfile, error) { return domain.BrandProfile{}, err }
		}
	}
	profileIs := func(p domain.BrandProfile) func(*textDeps) {
		return func(d *textDeps) {
			d.profile = func(context.Context, string, string) (domain.BrandProfile, error) { return p, nil }
		}
	}
	guidelineErr := func(err error) func(*textDeps) {
		return func(d *textDeps) {
			d.guideline = func(context.Context, domain.Channel, string) (domain.Guideline, error) {
				return domain.Guideline{}, err
			}
		}
	}
	guidelineIs := func(g domain.Guideline) func(*textDeps) {
		return func(d *textDeps) {
			d.guideline = func(context.Context, domain.Channel, string) (domain.Guideline, error) { return g, nil }
		}
	}
	uploadAnswer := func(sf task.StoredFile, err error) func(*textDeps) {
		return func(d *textDeps) {
			d.files.upload = func(context.Context, task.Upload) (task.StoredFile, error) { return sf, err }
		}
	}
	otherCompany, otherVersion := goodProfile, goodProfile
	otherCompany.CompanyID = "company_002"
	otherVersion.Version = "brand_v2"
	guidelineOtherVersion, guidelineOtherChannel := goodGuideline, goodGuideline
	guidelineOtherVersion.Version = "v1"
	guidelineOtherChannel.Channel = domain.ChannelTikTok

	cases := []struct {
		name    string
		body    func(t *testing.T) []byte
		setup   func(*textDeps)
		want    domain.Code
		uploads int // uploads attempted
	}{
		{name: "invalid message", body: func(*testing.T) []byte { return []byte(`{"taskId": 1}`) },
			want: domain.CodeInvalidMessage},
		{name: "analysis missing", body: func(t *testing.T) []byte { return textTask(t, 1, map[string]any{"analysis": nil}) },
			want: domain.CodeInvalidMessage},
		{name: "asset kind not in the catalogue",
			body: func(t *testing.T) []byte { return textTask(t, 1, map[string]any{"assetKind": "CAPTION"}) },
			want: domain.CodeUnsupportedAssetKind},

		{name: "profile not found", setup: profileErr(notFound), want: domain.CodeInputNotFound},
		{name: "profile service unavailable", setup: profileErr(unavailable), want: domain.CodeDependencyUnavailable},
		{name: "profile plain error", setup: profileErr(errors.New("connection reset")), want: domain.CodeDependencyUnavailable},
		{name: "profile deadline", setup: profileErr(fmt.Errorf("get: %w", context.DeadlineExceeded)), want: domain.CodeDependencyUnavailable},
		{name: "profile too large", setup: profileErr(domain.NewError(domain.CodeInputTooLarge, nil)), want: domain.CodeInputTooLarge},
		{name: "profile of another company", setup: profileIs(otherCompany), want: domain.CodeTenantMismatch},
		{name: "profile at another version", setup: profileIs(otherVersion), want: domain.CodeInputNotFound},

		{name: "guideline not found", setup: guidelineErr(notFound), want: domain.CodeInputNotFound},
		{name: "guideline service unavailable", setup: guidelineErr(unavailable), want: domain.CodeDependencyUnavailable},
		{name: "guideline at another version", setup: guidelineIs(guidelineOtherVersion), want: domain.CodeGuidelineVersionMismatch},
		{name: "guideline of another channel", setup: guidelineIs(guidelineOtherChannel), want: domain.CodeGuidelineVersionMismatch},

		{name: "provider rejected", setup: func(d *textDeps) { d.generate = providerErr(domain.CodeAIProviderRejected) },
			want: domain.CodeAIProviderRejected},
		{name: "content refused", setup: func(d *textDeps) { d.generate = providerErr(domain.CodeAIContentRefused) },
			want: domain.CodeAIContentRefused},
		{name: "provider unavailable", setup: func(d *textDeps) { d.generate = providerErr(domain.CodeAIProviderUnavailable) },
			want: domain.CodeAIProviderUnavailable},
		{name: "circuit open", setup: func(d *textDeps) { d.generate = providerErr(domain.CodeCircuitOpen) },
			want: domain.CodeCircuitOpen},
		{name: "provider plain error", setup: func(d *textDeps) {
			d.generate = func(context.Context, llm.Request) (llm.Response, error) { return llm.Response{}, errors.New("eof") }
		}, want: domain.CodeAIProviderUnavailable},

		{name: "upload unavailable", setup: uploadAnswer(task.StoredFile{}, unavailable),
			want: domain.CodeDependencyUnavailable, uploads: 1},
		{name: "upload too large", setup: uploadAnswer(task.StoredFile{}, domain.NewError(domain.CodeInputTooLarge, nil)),
			want: domain.CodeInputTooLarge, uploads: 1},
		{name: "upload answer for another company",
			setup: uploadAnswer(task.StoredFile{FileID: "file_1", CompanyID: "company_002", SizeBytes: 10}, nil),
			want:  domain.CodeTenantMismatch, uploads: 1},
		{name: "upload answer without fileId",
			setup: uploadAnswer(task.StoredFile{CompanyID: "company_001", SizeBytes: 10}, nil),
			want:  domain.CodeInternalError, uploads: 1},
		{name: "upload answer with a bad fileId",
			setup: uploadAnswer(task.StoredFile{FileID: "../x", CompanyID: "company_001", SizeBytes: 10}, nil),
			want:  domain.CodeInternalError, uploads: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newTextDeps()
			if c.setup != nil {
				c.setup(d)
			}
			body := taskBody(t, 1, 1)
			if c.body != nil {
				body = c.body(t)
			}
			var logs bytes.Buffer
			ctx := logging.WithLogger(context.Background(), logging.New(&logs, logging.Options{}))

			assets, err := d.handler(time.Second).Handle(ctx, body)
			require.Error(t, err)
			assert.Nil(t, assets)
			te := taskErr(t, err)
			assert.Equal(t, c.want, te.Code)
			assert.Equal(t, c.want.Retryable(), te.Retryable, "retry policy of the code is kept")
			assert.Equal(t, c.uploads, d.files.count())
			if c.want == domain.CodeTenantMismatch {
				assert.Contains(t, logs.String(), `"event":"tenant_mismatch"`)
			}
		})
	}
}

func TestTextHandlerKeepsRetryAfter(t *testing.T) {
	d := newTextDeps()
	d.generate = func(context.Context, llm.Request) (llm.Response, error) {
		te := domain.NewError(domain.CodeAIProviderRateLimited, errors.New("429"))
		te.RetryAfter = 90 * time.Second
		return llm.Response{}, te
	}
	_, err := d.handler(time.Second).Handle(context.Background(), taskBody(t, 1, 1))
	te := taskErr(t, err)
	assert.Equal(t, domain.CodeAIProviderRateLimited, te.Code)
	assert.Equal(t, 90*time.Second, te.RetryAfter)
}

// Each LLM call is bounded by the LLM timeout; running out of it is
// AI_PROVIDER_TIMEOUT (retryable), even from a provider that returns the bare
// context error.
func TestTextHandlerLLMTimeout(t *testing.T) {
	const callTimeout = 30 * time.Millisecond
	d := newTextDeps()
	var left time.Duration
	d.generate = func(ctx context.Context, _ llm.Request) (llm.Response, error) {
		deadline, ok := ctx.Deadline()
		require.True(t, ok, "the call has a deadline")
		left = time.Until(deadline)
		<-ctx.Done()
		return llm.Response{}, ctx.Err()
	}

	// The attempt itself has a much longer deadline.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, err := d.handler(callTimeout).Handle(ctx, taskBody(t, 1, 1))

	te := taskErr(t, err)
	assert.Equal(t, domain.CodeAIProviderTimeout, te.Code)
	assert.True(t, te.Retryable)
	assert.LessOrEqual(t, left, callTimeout)
	assert.Len(t, d.requests, 1, "a timeout is not repaired")
	assert.Zero(t, d.files.count())
}

func TestTextHandlerRepair(t *testing.T) {
	tooLong := goodOutput
	tooLong.Body = strings.Repeat("Energy savings matter. ", 20) // > 300 characters

	t.Run("second answer is valid", func(t *testing.T) {
		d := newTextDeps()
		d.generate = func(_ context.Context, req llm.Request) (llm.Response, error) {
			if strings.Contains(req.System, "Correction") {
				return llm.Response{Output: goodOutput}, nil
			}
			return llm.Response{Output: tooLong}, nil
		}
		assets, err := d.handler(time.Second).Handle(context.Background(), taskBody(t, 1, 1))
		require.NoError(t, err)
		require.Len(t, assets, 1)
		assert.Len(t, d.requests, 2, "one repair call")
		assert.Contains(t, d.requests[1].User, "<previous_answer>")
		assert.NotContains(t, string(d.files.bodies[0]), "Energy savings matter", "the repaired text is stored")
	})
	t.Run("second answer still invalid", func(t *testing.T) {
		d := newTextDeps()
		d.generate = func(context.Context, llm.Request) (llm.Response, error) { return llm.Response{Output: tooLong}, nil }
		var logs bytes.Buffer
		ctx := logging.WithLogger(context.Background(), logging.New(&logs, logging.Options{}))

		_, err := d.handler(time.Second).Handle(ctx, taskBody(t, 1, 1))
		te := taskErr(t, err)
		assert.Equal(t, domain.CodeOutputConstraintViolation, te.Code)
		assert.False(t, te.Retryable)
		assert.Len(t, d.requests, 2)
		assert.Zero(t, d.files.count())
		assert.Contains(t, logs.String(), "at most 300 allowed", "the rule is logged")
		assert.NotContains(t, logs.String(), "Energy savings matter", "the text is not")
	})
}

// A shutdown cancels the task context: the error is returned untouched, so that
// the protocol requeues the task.
func TestTextHandlerCancellation(t *testing.T) {
	const secret = "sk-proj-S3cr3tK3y" // gitleaks:allow (fake key, the test proves it never leaks)
	canceledBy := func(d *textDeps, step string, cancel context.CancelFunc) {
		wrapped := fmt.Errorf("upstream said %s: %w", secret, context.Canceled)
		switch step {
		case "profile":
			d.profile = func(context.Context, string, string) (domain.BrandProfile, error) {
				cancel()
				return domain.BrandProfile{}, wrapped
			}
		case "guideline":
			d.guideline = func(context.Context, domain.Channel, string) (domain.Guideline, error) {
				cancel()
				return domain.Guideline{}, wrapped
			}
		case "llm":
			d.generate = func(context.Context, llm.Request) (llm.Response, error) {
				cancel()
				return llm.Response{}, wrapped
			}
		case "upload":
			d.files.upload = func(context.Context, task.Upload) (task.StoredFile, error) {
				cancel()
				return task.StoredFile{}, wrapped
			}
		}
	}
	for _, step := range []string{"profile", "guideline", "llm", "upload"} {
		t.Run(step, func(t *testing.T) {
			d := newTextDeps()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			canceledBy(d, step, cancel)

			_, err := d.handler(time.Second).Handle(ctx, taskBody(t, 1, 1))
			require.ErrorIs(t, err, context.Canceled, "still a cancellation: the task is requeued")
			assert.NotContains(t, err.Error(), secret, "the upstream text is dropped")
		})
	}
}

// processText runs body through a Processor with the text handler, and
// returns what was logged and published.
func processText(t *testing.T, h task.Handler, body []byte) (task.Outcome, string, *fakePublisher) {
	t.Helper()
	l, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "generation.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })

	var logs bytes.Buffer
	pub := &fakePublisher{}
	proc := task.NewProcessor(task.Config{
		Log:                l,
		Publisher:          pub,
		Handlers:           map[domain.TaskType]task.Handler{domain.TaskTypeText: h},
		Logger:             logging.New(&logs, logging.Options{Service: "generation-worker"}),
		PublishRetryBudget: 50 * time.Millisecond,
		Now:                func() time.Time { return fixedNow },
	})
	out := proc.Process(context.Background(), task.Delivery{Body: body, Ack: &fakeAck{}})
	return out, logs.String(), pub
}

// allPublished concatenates the bodies of every published message.
func allPublished(pub *fakePublisher) string {
	var all strings.Builder
	for _, r := range slices.Concat(pub.results, pub.retries) {
		all.Write(r.msg.Body)
	}
	return all.String()
}

// D17 / security rules: the text of an upstream error (here a fake API key)
// never reaches the returned error, the logs or the results.
func TestTextHandlerNeverLeaksUpstreamText(t *testing.T) {
	const secret = "sk-proj-S3cr3tK3y" // gitleaks:allow (fake key, the test proves it never leaks)
	leak := errors.New("Incorrect API key provided: " + secret)
	cases := map[string]func(*textDeps){
		"profile": func(d *textDeps) {
			d.profile = func(context.Context, string, string) (domain.BrandProfile, error) {
				return domain.BrandProfile{}, domain.NewError(domain.CodeDependencyUnavailable, leak)
			}
		},
		"guideline plain error": func(d *textDeps) {
			d.guideline = func(context.Context, domain.Channel, string) (domain.Guideline, error) {
				return domain.Guideline{}, leak
			}
		},
		"provider retryable": func(d *textDeps) {
			d.generate = func(context.Context, llm.Request) (llm.Response, error) {
				return llm.Response{}, domain.NewError(domain.CodeAIProviderUnavailable, leak)
			}
		},
		"provider rejected": func(d *textDeps) {
			d.generate = func(context.Context, llm.Request) (llm.Response, error) {
				return llm.Response{}, domain.NewError(domain.CodeAIProviderRejected, fmt.Errorf("401: %w", leak))
			}
		},
		"upload": func(d *textDeps) {
			d.files.upload = func(context.Context, task.Upload) (task.StoredFile, error) {
				return task.StoredFile{}, domain.NewError(domain.CodeDependencyUnavailable, leak)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			d := newTextDeps()
			setup(d)
			_, err := d.handler(time.Second).Handle(context.Background(), taskBody(t, 1, 1))
			require.Error(t, err)
			assert.NotContains(t, err.Error(), secret)

			out, logs, pub := processText(t, d.handler(time.Second), taskBody(t, 1, 1))
			require.Contains(t, []task.Outcome{task.OutcomeRetried, task.OutcomeFailed}, out)
			assert.Contains(t, logs, `"code":"`, "the failure is logged with its code")
			assert.NotContains(t, logs, "sk-", "no secret in the logs")
			assert.NotContains(t, allPublished(pub), "sk-", "no secret in the results")
		})
	}
}

// Nothing of the analysis, the brand profile, the prompt or the generated text
// is logged on a normal run.
func TestTextHandlerLogsNoContent(t *testing.T) {
	d := newTextDeps()
	out, logs, pub := processText(t, d.handler(time.Second), taskBody(t, 1, 1))
	require.Equal(t, task.OutcomeSucceeded, out)

	assert.Contains(t, logs, `"fileId":"file_1"`)
	for _, content := range []string{
		"Acme Pumps", "Pumps that save energy", // brand profile
		"X200 industrial pump", "30% lower energy use", // analysis
		"Open with a question", // guideline
		"paying too much",      // generated text
		"<campaign_analysis>",  // prompt
	} {
		assert.NotContains(t, logs, content)
		assert.NotContains(t, allPublished(pub), content)
	}
}
