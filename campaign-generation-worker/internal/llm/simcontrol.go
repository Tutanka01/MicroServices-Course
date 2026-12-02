package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// SimErrorType is the failure the simulator injects.
type SimErrorType string

// Failures the simulator can inject (experiment E4 and tests).
const (
	SimError5xx        SimErrorType = "5xx"        // AI_PROVIDER_UNAVAILABLE
	SimError429        SimErrorType = "429"        // AI_PROVIDER_RATE_LIMITED
	SimErrorTimeout    SimErrorType = "timeout"    // hangs until the deadline: AI_PROVIDER_TIMEOUT
	SimErrorRejected   SimErrorType = "rejected"   // AI_PROVIDER_REJECTED
	SimErrorRefusal    SimErrorType = "refusal"    // AI_CONTENT_REFUSED
	SimErrorLength     SimErrorType = "length"     // ErrTruncated
	SimErrorMalformed  SimErrorType = "malformed"  // ErrMalformedOutput
	SimErrorOverlength SimErrorType = "overlength" // succeeds, but breaks the format limits
)

func (t SimErrorType) valid() bool {
	switch t {
	case SimError5xx, SimError429, SimErrorTimeout, SimErrorRejected, SimErrorRefusal,
		SimErrorLength, SimErrorMalformed, SimErrorOverlength:
		return true
	}
	return false
}

// SimControl drives the simulator at runtime. It is read from a JSON file;
// fields left out of the file keep their default value:
//
//	{"latencyMs": [1000, 3000], "errorRate": 0.5, "errorType": "5xx"}
type SimControl struct {
	// LatencyMs is the [min, max] latency of a call, in demo milliseconds (never scaled).
	LatencyMs [2]int `json:"latencyMs"`
	// ErrorRate is the probability, from 0 to 1, that a call fails with ErrorType.
	ErrorRate float64      `json:"errorRate"`
	ErrorType SimErrorType `json:"errorType"`
}

// Simulator latency bounds. The default maximum must equal
// config.SimulatorMaxLatency, which sizes the demo LLM timeout floor.
const (
	SimDefaultMinLatency = 1 * time.Second
	SimDefaultMaxLatency = 3 * time.Second
	// simMaxLatencyMs caps the latency a control file can ask for.
	simMaxLatencyMs = 10 * 60 * 1000
	// simMaxControlBytes caps the size of the control file.
	simMaxControlBytes = 4 << 10
)

// DefaultSimControl is used when there is no control file.
func DefaultSimControl() SimControl {
	return SimControl{
		LatencyMs: [2]int{int(SimDefaultMinLatency.Milliseconds()), int(SimDefaultMaxLatency.Milliseconds())},
		ErrorRate: 0,
		ErrorType: SimError5xx,
	}
}

// Validate checks the values of the control.
func (c SimControl) Validate() error {
	lo, hi := c.LatencyMs[0], c.LatencyMs[1]
	var errs []error
	if lo < 0 || hi < lo || hi > simMaxLatencyMs {
		errs = append(errs, fmt.Errorf("latencyMs must be [min, max] with 0 <= min <= max <= %d, got [%d, %d]",
			simMaxLatencyMs, lo, hi))
	}
	if !(c.ErrorRate >= 0 && c.ErrorRate <= 1) { // also rejects NaN
		errs = append(errs, fmt.Errorf("errorRate must be between 0 and 1, got %v", c.ErrorRate))
	}
	if !c.ErrorType.valid() {
		errs = append(errs, fmt.Errorf("errorType %.32q is not supported", c.ErrorType))
	}
	return errors.Join(errs...)
}

// readSimControl reads and validates a control file. Fields missing from the
// file keep their default value.
func readSimControl(path string) (SimControl, error) {
	f, err := os.Open(path) //nolint:gosec // the path comes from the configuration, not from a message
	if err != nil {
		return SimControl{}, err
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, simMaxControlBytes+1))
	if err != nil {
		return SimControl{}, err
	}
	if len(raw) > simMaxControlBytes {
		return SimControl{}, fmt.Errorf("control file is larger than %d bytes", simMaxControlBytes)
	}
	c := DefaultSimControl()
	if err := json.Unmarshal(raw, &c); err != nil {
		return SimControl{}, fmt.Errorf("control file is not valid JSON: %w", err)
	}
	if err := c.Validate(); err != nil {
		return SimControl{}, err
	}
	return c, nil
}
