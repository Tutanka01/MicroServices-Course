package llm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"sync"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// SimModel is the model name the simulator reports.
const SimModel = "sim-1"

// simReloadInterval is how often the control file is checked for changes.
const simReloadInterval = time.Second

// Simulator is an in-process stand-in for the LLM provider (tests and
// experiments). Its content is deterministic for a given request; its latency
// and failures follow a control file that can change while it runs.
//
// It is safe for concurrent use.
type Simulator struct {
	path   string
	logger *slog.Logger
	now    func() time.Time

	mu        sync.Mutex
	rng       *rand.Rand
	control   SimControl
	lastCheck time.Time
	// modTime and size identify the version of the control file last read.
	modTime time.Time
	size    int64
	present bool
}

// SimOption configures a Simulator.
type SimOption func(*Simulator)

// WithSimLogger sets the logger used to report control file changes.
func WithSimLogger(l *slog.Logger) SimOption { return func(s *Simulator) { s.logger = l } }

// WithSimClock replaces time.Now (tests).
func WithSimClock(now func() time.Time) SimOption { return func(s *Simulator) { s.now = now } }

// WithSimSeed makes latency and failure draws reproducible (tests).
func WithSimSeed(seed uint64) SimOption {
	return func(s *Simulator) { s.rng = rand.New(rand.NewPCG(seed, seed)) } //nolint:gosec // not security sensitive
}

// NewSimulator returns a simulator driven by the control file at path. A
// missing file means the default control; the file is checked at most once per
// second, when a call is made.
func NewSimulator(path string, opts ...SimOption) *Simulator {
	s := &Simulator{
		path:    path,
		logger:  slog.New(slog.DiscardHandler),
		now:     time.Now,
		rng:     rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())), //nolint:gosec // not security sensitive
		control: DefaultSimControl(),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Name implements Provider.
func (s *Simulator) Name() string { return "simulated" }

// Control returns the control in effect, after checking the control file.
func (s *Simulator) Control() SimControl {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked()
	return s.control
}

// Generate implements Provider.
func (s *Simulator) Generate(ctx context.Context, req Request) (Response, error) {
	s.mu.Lock()
	s.reloadLocked()
	ctl := s.control
	latency := time.Duration(ctl.LatencyMs[0]) * time.Millisecond
	if spread := ctl.LatencyMs[1] - ctl.LatencyMs[0]; spread > 0 {
		latency += time.Duration(s.rng.IntN(spread+1)) * time.Millisecond
	}
	fail := ctl.ErrorRate > 0 && s.rng.Float64() < ctl.ErrorRate
	s.mu.Unlock()

	if fail && ctl.ErrorType == SimErrorTimeout {
		<-ctx.Done()
		return Response{}, ctxError(ctx)
	}
	if err := sleep(ctx, latency); err != nil {
		return Response{}, err
	}

	overlength := false
	if fail {
		switch ctl.ErrorType {
		case SimError5xx:
			return Response{}, providerError(domain.CodeAIProviderUnavailable, "simulated HTTP 503")
		case SimError429:
			return Response{}, providerError(domain.CodeAIProviderRateLimited, "simulated HTTP 429")
		case SimErrorRejected:
			return Response{}, providerError(domain.CodeAIProviderRejected, "simulated HTTP 400")
		case SimErrorRefusal:
			return Response{}, providerError(domain.CodeAIContentRefused, "simulated refusal")
		case SimErrorLength:
			return Response{}, outputError(ErrTruncated, "simulated finish_reason=length")
		case SimErrorMalformed:
			return Response{}, outputError(ErrMalformedOutput, "simulated invalid JSON")
		case SimErrorOverlength:
			overlength = true
		}
	}

	out := simContent(req, overlength)
	size := Measure(out)
	return Response{
		Output: out,
		Model:  SimModel,
		Usage: Usage{
			// About 4 characters per token.
			InputTokens:  (len(req.System) + len(req.User)) / 4,
			OutputTokens: size.Chars / 4,
		},
	}, nil
}

// reloadLocked reads the control file again if it changed. s.mu must be held.
func (s *Simulator) reloadLocked() {
	now := s.now()
	if !s.lastCheck.IsZero() && now.Sub(s.lastCheck) < simReloadInterval {
		return
	}
	s.lastCheck = now

	info, err := os.Stat(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		if s.present {
			s.present = false
			s.control = DefaultSimControl()
			s.logger.Info("simulator control file removed, back to defaults", slog.Any("simControl", s.control))
		}
		return
	}
	if err != nil {
		s.logger.Warn("simulator control file unreadable, keeping the current control", slog.String("error", err.Error()))
		return
	}
	if s.present && info.ModTime().Equal(s.modTime) && info.Size() == s.size {
		return
	}

	ctl, err := readSimControl(s.path)
	if err != nil {
		s.logger.Warn("simulator control file invalid, keeping the current control", slog.String("error", err.Error()))
	} else {
		s.control = ctl
		s.logger.Info("simulator control applied", slog.Any("simControl", ctl))
	}
	// Remember this version even when invalid, so that it is not re-read (and
	// re-logged) every second until it changes.
	s.present, s.modTime, s.size = true, info.ModTime(), info.Size()
}

// LogValue implements slog.LogValuer.
func (c SimControl) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("latencyMs", fmt.Sprintf("%d-%d", c.LatencyMs[0], c.LatencyMs[1])),
		slog.Float64("errorRate", c.ErrorRate),
		slog.String("errorType", string(c.ErrorType)),
	)
}

// sleep waits for d or until ctx is done.
func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctxError(ctx)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctxError(ctx)
	}
}

// ctxError maps the end of ctx to a provider error: an expired deadline is a
// provider timeout; a cancellation (shutdown) is returned as is, so that the
// caller does not report it as a task failure.
func ctxError(ctx context.Context) error {
	err := ctx.Err()
	if errors.Is(err, context.DeadlineExceeded) {
		return domain.NewError(domain.CodeAIProviderTimeout, err)
	}
	return err
}
