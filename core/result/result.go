// Package result defines scenario and oracle outcomes and their mapping to
// CLI exit codes (design §36, §42).
package result

import (
	"time"

	"github.com/tendant/rteval/core/metrics"
)

// Outcome is the verdict for a scenario or a single oracle.
type Outcome string

const (
	PASS  Outcome = "PASS"
	FAIL  Outcome = "FAIL"
	SKIP  Outcome = "SKIP"  // required capability missing on the target
	ERROR Outcome = "ERROR" // infrastructure / target execution failure
)

// CLI exit codes.
const (
	ExitOK    = 0 // all executed scenarios PASS; SKIP does not fail the run
	ExitFail  = 1 // at least one FAIL
	ExitError = 2 // at least one ERROR, regardless of FAIL
	ExitUsage = 3 // usage / configuration error
)

// OracleResult is the verdict of one oracle applied to one run.
type OracleResult struct {
	Name     string         `json:"name"`
	Outcome  Outcome        `json:"outcome"`
	Measured map[string]any `json:"measured,omitempty"`
	Reason   string         `json:"reason,omitempty"`
	// Label is the scenario's expectation for this check in plain words
	// (the oracle's `label:`), when it gives one.
	Label string `json:"label,omitempty"`
	// Advisory results are recorded and reported but never decide the
	// scenario's outcome (design §16: a model judge is advisory unless
	// the scenario makes it blocking).
	Advisory bool `json:"advisory,omitempty"`
}

// ScenarioResult is the verdict of one scenario executed against one target.
type ScenarioResult struct {
	Scenario string `json:"scenario"`
	Target   string `json:"target"`
	// Behavior is the scenario's good behaviour in a few words.
	Behavior string         `json:"behavior,omitempty"`
	Outcome  Outcome        `json:"outcome"`
	Reason   string         `json:"reason,omitempty"`
	Oracles  []OracleResult `json:"oracles,omitempty"`
	RunDir   string         `json:"run_dir,omitempty"`
	Duration time.Duration  `json:"duration_ns"`
	// Metrics are the run's measurements: oracle values, billed usage,
	// and generator health, digested per name.
	Metrics metrics.Set `json:"metrics,omitempty"`
}

// AtLeastKey is the Measured key of a censored measurement: the event
// that ends it never came, so the value is at least this many ms (how
// long the session went on watching for it).
const AtLeastKey = "at_least_ms"

// CensoredValues returns, per metric, the lower bounds of measurements
// that never completed (Measured[AtLeastKey]).
func (r ScenarioResult) CensoredValues() map[string][]float64 {
	out := map[string][]float64{}
	for _, o := range r.Oracles {
		name, _ := o.Measured["metric"].(string)
		if v, ok := o.Measured[AtLeastKey].(float64); ok && name != "" {
			out[name] = append(out[name], v)
		}
	}
	return out
}

// UnmeasuredMetrics returns the metrics an oracle declared but produced
// neither a value nor a lower bound for (e.g. its start event never
// happened).
func (r ScenarioResult) UnmeasuredMetrics() []string {
	var out []string
	for _, o := range r.Oracles {
		name, _ := o.Measured["metric"].(string)
		if name == "" {
			continue
		}
		_, v := o.Measured["value_ms"]
		_, vs := o.Measured["values_ms"]
		_, v2 := o.Measured["value"]
		_, lb := o.Measured[AtLeastKey]
		if !v && !vs && !v2 && !lb {
			out = append(out, name)
		}
	}
	return out
}

// MetricValues extracts the raw observations oracles reported, keyed by
// metric name. Oracles report Measured["metric"] with "value_ms",
// "values_ms" (several pairs) or "value" (a rate).
func (r ScenarioResult) MetricValues() map[string][]float64 {
	out := map[string][]float64{}
	for _, o := range r.Oracles {
		name, _ := o.Measured["metric"].(string)
		if name == "" {
			continue
		}
		if v, ok := o.Measured["value_ms"].(float64); ok {
			out[name] = append(out[name], v)
		}
		if vs, ok := o.Measured["values_ms"].([]float64); ok {
			out[name] = append(out[name], vs...)
		}
		if v, ok := o.Measured["value"].(float64); ok {
			out[name] = append(out[name], v)
		}
	}
	return out
}

// Summarize folds oracle outcomes into a scenario outcome: any ERROR wins,
// then any FAIL, then any SKIP (a deciding oracle that could not answer,
// such as a blocking judge without --judge: the outcome is unknown, not
// PASS), otherwise PASS. An empty list is PASS (nothing asserted).
// Advisory results are ignored.
func Summarize(oracles []OracleResult) Outcome {
	out := PASS
	for _, o := range oracles {
		if o.Advisory {
			continue
		}
		switch o.Outcome {
		case ERROR:
			return ERROR
		case FAIL:
			out = FAIL
		case SKIP:
			if out == PASS {
				out = SKIP
			}
		}
	}
	return out
}

// ExitCode maps a set of scenario results to the CLI exit code.
func ExitCode(results []ScenarioResult) int {
	code := ExitOK
	for _, r := range results {
		switch r.Outcome {
		case ERROR:
			return ExitError
		case FAIL:
			code = ExitFail
		}
	}
	return code
}
