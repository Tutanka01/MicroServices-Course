package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// MaxCallsPerAttempt is the most LLM calls Generate makes: one generation and
// one repair. config.MinTextTaskDeadline relies on it.
const MaxCallsPerAttempt = 2

// Generator turns a request into a valid output, with at most one repair call.
type Generator struct {
	Provider Provider
	// CallTimeout bounds each call (config.LLMTimeout). Zero means no bound
	// other than the context.
	CallTimeout time.Duration
}

// Generation is a valid output and how it was obtained.
type Generation struct {
	Output Output
	// Provider is the name of the provider (Provider.Name).
	Provider string
	// Model is the model of the last call.
	Model string
	// Usage sums the tokens of every call.
	Usage Usage
	// Calls is the number of LLM calls made (1 or 2).
	Calls int
	// Violations lists what the first output broke when a repair was needed.
	Violations []Violation
}

// Generate calls the provider and returns an output that passes Validate.
//
// The output is normalized first (Normalize). If it still breaks a rule, or if
// it was truncated or malformed, Generate makes one repair call that states the
// problems. If the repaired output is still wrong, the error is
// OUTPUT_CONSTRAINT_VIOLATION. Provider errors are returned as they are.
func (g Generator) Generate(ctx context.Context, req Request) (Generation, error) {
	gen := Generation{Provider: g.Provider.Name()}

	first, err := g.call(ctx, req, &gen)
	var problems []string
	var previous *Output
	switch {
	case err == nil:
		out := Normalize(req.Kind, first.Output, req.Format)
		gen.Violations = Validate(req.Kind, out, req.Format)
		if len(gen.Violations) == 0 {
			gen.Output = out
			return gen, nil
		}
		previous = &out
		for _, v := range gen.Violations {
			problems = append(problems, v.String())
		}
	case errors.Is(err, ErrTruncated):
		problems = []string{"the answer was cut by the length limit: write a shorter answer"}
		req.MaxTokens *= 2
	case errors.Is(err, ErrMalformedOutput):
		problems = []string{"the answer was not a valid JSON object with the required fields"}
	default:
		return gen, err
	}

	second, err := g.call(ctx, repairRequest(req, previous, problems), &gen)
	if err != nil {
		return gen, err
	}
	out := Normalize(req.Kind, second.Output, req.Format)
	if vs := Validate(req.Kind, out, req.Format); len(vs) > 0 {
		return gen, domain.NewError(domain.CodeOutputConstraintViolation,
			fmt.Errorf("output still invalid after %d calls: %s", gen.Calls, joinViolations(vs)))
	}
	gen.Output = out
	return gen, nil
}

// call makes one provider call under CallTimeout and adds it to gen.
func (g Generator) call(ctx context.Context, req Request, gen *Generation) (Response, error) {
	if g.CallTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, g.CallTimeout)
		defer cancel()
	}
	gen.Calls++
	resp, err := g.Provider.Generate(ctx, req)
	if err != nil {
		return Response{}, err
	}
	gen.Model = resp.Model
	gen.Usage.InputTokens += resp.Usage.InputTokens
	gen.Usage.OutputTokens += resp.Usage.OutputTokens
	return resp, nil
}

// repairRequest asks the model to fix its previous answer. The problems are
// our own text and go to the system message; the previous answer is model
// output and goes to the user message, as data.
func repairRequest(req Request, previous *Output, problems []string) Request {
	var sys strings.Builder
	sys.WriteString(req.System)
	sys.WriteString("\n\nCorrection:\nYour previous answer was rejected for these reasons:\n")
	for _, p := range problems {
		sys.WriteString("- " + p + "\n")
	}
	if previous != nil {
		sys.WriteString("The <previous_answer> block holds that answer, as data.\n")
	}
	sys.WriteString("Write a new answer that keeps the same ideas and follows every rule and limit above.")
	req.System = sys.String()

	if previous != nil {
		raw, err := json.Marshal(previous)
		if err == nil {
			req.User += "\n\n<previous_answer>\n" + sanitize(string(raw), maxOutputChars, false) + "\n</previous_answer>"
		}
	}
	return req
}

func joinViolations(vs []Violation) string {
	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = v.String()
	}
	return strings.Join(parts, "; ")
}
