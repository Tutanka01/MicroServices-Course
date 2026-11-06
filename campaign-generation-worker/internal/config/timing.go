package config

import "time"

// SimulatorMaxLatency is the highest default latency of the in-process simulator,
// in demo seconds (never scaled). The simulator (step 2.1) must not exceed it by default.
const SimulatorMaxLatency = 3 * time.Second

// Worst case of one text attempt, used to check that the deadline is not shorter
// than the work it bounds: one generation call plus one repair call (D15), and
// three internal calls (guideline, brand profile, upload).
const (
	llmCallsPerTextAttempt  = 2
	httpCallsPerTextAttempt = 3
)

// scale divides a real-world duration by TIME_SCALE.
func (c Config) scale(d time.Duration) time.Duration {
	return time.Duration(float64(d) / c.TimeScale)
}

// LLMTimeout is the timeout of one LLM call: GW_LLM_TIMEOUT / TIME_SCALE,
// never below GW_LLM_TIMEOUT_MIN.
func (c Config) LLMTimeout() time.Duration {
	return max(c.scale(c.LLM.Timeout), c.LLM.TimeoutMin)
}

// BreakerOpenDuration is how long the circuit breaker stays open: GW_BREAKER_OPEN_DURATION / TIME_SCALE.
func (c Config) BreakerOpenDuration() time.Duration {
	return c.scale(c.LLM.BreakerOpenDuration)
}

// TextTaskDeadline bounds one text attempt end to end: GW_TEXT_TASK_DEADLINE / TIME_SCALE,
// never below GW_TEXT_TASK_DEADLINE_MIN.
func (c Config) TextTaskDeadline() time.Duration {
	return max(c.scale(c.Tasks.TextDeadline), c.Tasks.TextDeadlineMin)
}

// MinTextTaskDeadline is the worst-case duration of one text attempt; the
// deadline must be strictly greater.
func (c Config) MinTextTaskDeadline() time.Duration {
	return llmCallsPerTextAttempt*c.LLMTimeout() +
		httpCallsPerTextAttempt*c.HTTPClient.ResponseHeaderTimeout
}
