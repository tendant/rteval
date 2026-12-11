// Package report aggregates scenario results across repeated runs and
// targets and renders them (design §32, §36). It reports observations
// per metric; it never computes an overall winner.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tendant/rteval/core/metrics"
	"github.com/tendant/rteval/core/result"
)

// Aggregate is every run of one scenario against one target.
type Aggregate struct {
	Scenario string `json:"scenario"`
	Target   string `json:"target"`
	// Behavior is the scenario's good behaviour in a few words.
	Behavior string                 `json:"behavior,omitempty"`
	Runs     int                    `json:"runs"`
	Outcomes map[result.Outcome]int `json:"outcomes"`
	// Outcome is the worst outcome seen: ERROR > FAIL > PASS > SKIP.
	Outcome result.Outcome `json:"outcome"`
	Metrics metrics.Set    `json:"metrics,omitempty"`
	RunDirs []string       `json:"run_dirs,omitempty"`
	Reasons []string       `json:"reasons,omitempty"`
	// Judges records, per judge oracle, the identity of the judge that
	// answered it ("target model prompt_sha"), so compare can tell a
	// changed judge from a changed agent.
	Judges map[string]string `json:"judges,omitempty"`
	// Values are the raw observations behind Metrics, kept by benchmarks
	// so intervals and significance can be computed later (compare).
	Values map[string][]float64 `json:"values,omitempty"`
	// Censored are the lower bounds among Values: measurements whose end
	// event never came, counted as at least the time the session watched
	// for it (result.AtLeastKey). Benchmarks only.
	Censored map[string][]float64 `json:"censored,omitempty"`
}

// Build groups results by (scenario, target) in first-seen order and
// digests their metrics from the raw per-run values.
func Build(results []result.ScenarioResult) []Aggregate {
	return build(results, nil, false)
}

// BuildValues is Build that also keeps raw values (Aggregate.Values) and
// adds extra[i], when given, to the observations of results[i].
func BuildValues(results []result.ScenarioResult, extra []map[string][]float64) []Aggregate {
	return build(results, extra, true)
}

func build(results []result.ScenarioResult, extra []map[string][]float64, keep bool) []Aggregate {
	var order []string
	groups := map[string]*Aggregate{}
	collectors := map[string]*metrics.Collector{}
	for i, r := range results {
		key := r.Scenario + "\x00" + r.Target
		a, ok := groups[key]
		if !ok {
			a = &Aggregate{Scenario: r.Scenario, Target: r.Target, Outcomes: map[result.Outcome]int{}, Outcome: result.SKIP}
			groups[key] = a
			collectors[key] = &metrics.Collector{}
			order = append(order, key)
		}
		a.Runs++
		if a.Behavior == "" {
			a.Behavior = r.Behavior
		}
		a.Outcomes[r.Outcome]++
		if rank(r.Outcome) > rank(a.Outcome) {
			a.Outcome = r.Outcome
		}
		if r.RunDir != "" {
			a.RunDirs = append(a.RunDirs, r.RunDir)
		}
		if r.Reason != "" && (r.Outcome == result.FAIL || r.Outcome == result.ERROR) {
			a.Reasons = append(a.Reasons, r.Reason)
		}
		for _, o := range r.Oracles {
			if sha, _ := o.Measured["prompt_sha"].(string); sha != "" {
				if a.Judges == nil {
					a.Judges = map[string]string{}
				}
				a.Judges[o.Name] = fmt.Sprintf("%v %v %s", o.Measured["judge"], o.Measured["model"], sha)
			}
		}
		c := collectors[key]
		for name, vs := range r.MetricValues() {
			c.AddAll(name, vs)
		}
		if i < len(extra) {
			for name, vs := range extra[i] {
				c.AddAll(name, vs)
			}
		}
		// Billed usage is one cumulative value per run; keep each run's
		// so Sum is the total billed across repeats.
		if u, ok := r.Metrics["usage_audio_seconds"]; ok && u.Count > 0 {
			c.Add("usage_audio_seconds", u.Max)
		}
	}
	out := make([]Aggregate, 0, len(order))
	for _, key := range order {
		a := groups[key]
		a.Metrics = collectors[key].Set()
		if keep {
			a.Values = collectors[key].Values()
		}
		out = append(out, *a)
	}
	return out
}

func rank(o result.Outcome) int {
	switch o {
	case result.ERROR:
		return 3
	case result.FAIL:
		return 2
	case result.PASS:
		return 1
	}
	return 0
}

// ExitCode maps aggregates to the CLI exit code (design §36).
func ExitCode(aggs []Aggregate) int {
	var rs []result.ScenarioResult
	for _, a := range aggs {
		rs = append(rs, result.ScenarioResult{Outcome: a.Outcome})
	}
	return result.ExitCode(rs)
}

// Summary is the machine-readable form written next to the runs.
type Summary struct {
	Generated  time.Time   `json:"generated"`
	Aggregates []Aggregate `json:"aggregates"`
	ExitCode   int         `json:"exit_code"`
}

// WriteJSON writes a Summary to path.
func WriteJSON(path string, aggs []Aggregate) error {
	b, err := json.MarshalIndent(Summary{Generated: time.Now(), Aggregates: aggs, ExitCode: ExitCode(aggs)}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// WriteRepeats prints one block per (scenario, target) with outcome counts
// and metric percentiles. Used when a scenario ran more than once.
func WriteRepeats(w io.Writer, aggs []Aggregate) {
	for _, a := range aggs {
		fmt.Fprintf(w, "%-5s %s on %s  x%d: %s\n", a.Outcome, a.Scenario, a.Target, a.Runs, outcomeCounts(a.Outcomes))
		for _, name := range a.Metrics.Names() {
			fmt.Fprintf(w, "      %s\n", metricLine(name, a.Metrics[name]))
		}
	}
}

// WriteMatrix prints targets × scenarios: one outcome table, then one
// table per metric with p50/p95.
func WriteMatrix(w io.Writer, aggs []Aggregate) {
	scenarios, targets := axes(aggs)
	cell := map[string]Aggregate{}
	for _, a := range aggs {
		cell[a.Target+"\x00"+a.Scenario] = a
	}
	width := 12
	for _, t := range targets {
		if len(t)+2 > width {
			width = len(t) + 2
		}
	}
	sw := 20
	for _, s := range scenarios {
		if len(s)+2 > sw {
			sw = len(s) + 2
		}
	}
	for _, a := range aggs {
		for n := range a.Metrics {
			if len(n)+12 > sw {
				sw = len(n) + 12
			}
		}
	}
	header := func(title string) {
		fmt.Fprintf(w, "\n%-*s", sw, title)
		for _, t := range targets {
			fmt.Fprintf(w, "%-*s", width, t)
		}
		fmt.Fprintln(w)
	}

	header("outcome")
	for _, s := range scenarios {
		fmt.Fprintf(w, "%-*s", sw, s)
		for _, t := range targets {
			a, ok := cell[t+"\x00"+s]
			v := "-"
			if ok {
				v = string(a.Outcome)
				if a.Runs > 1 {
					v += fmt.Sprintf(" %d/%d", a.Outcomes[result.PASS], a.Runs)
				}
			}
			fmt.Fprintf(w, "%-*s", width, v)
		}
		fmt.Fprintln(w)
	}

	names := map[string]bool{}
	for _, a := range aggs {
		for n := range a.Metrics {
			names[n] = true
		}
	}
	var sorted []string
	for n := range names {
		sorted = append(sorted, n)
	}
	sortStrings(sorted)
	for _, name := range sorted {
		total := name == "usage_audio_seconds"
		if total {
			header(name + " (total)")
		} else {
			header(name + " (p50/p95)")
		}
		for _, s := range scenarios {
			if !anyHas(cell, targets, s, name) {
				continue // a metric no target produced for this scenario
			}
			fmt.Fprintf(w, "%-*s", sw, s)
			for _, t := range targets {
				a, ok := cell[t+"\x00"+s]
				v := "-"
				if m, has := a.Metrics[name]; ok && has {
					if total {
						v = num(m.Sum)
					} else {
						v = fmt.Sprintf("%s/%s", num(m.P50), num(m.P95))
					}
				}
				fmt.Fprintf(w, "%-*s", width, v)
			}
			fmt.Fprintln(w)
		}
	}
}

func anyHas(cell map[string]Aggregate, targets []string, scenario, metric string) bool {
	for _, t := range targets {
		if a, ok := cell[t+"\x00"+scenario]; ok {
			if _, has := a.Metrics[metric]; has {
				return true
			}
		}
	}
	return false
}

func axes(aggs []Aggregate) (scenarios, targets []string) {
	seenS, seenT := map[string]bool{}, map[string]bool{}
	for _, a := range aggs {
		if !seenS[a.Scenario] {
			seenS[a.Scenario] = true
			scenarios = append(scenarios, a.Scenario)
		}
		if !seenT[a.Target] {
			seenT[a.Target] = true
			targets = append(targets, a.Target)
		}
	}
	return
}

func outcomeCounts(m map[result.Outcome]int) string {
	var parts []string
	for _, o := range []result.Outcome{result.PASS, result.FAIL, result.SKIP, result.ERROR} {
		if n := m[o]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, o))
		}
	}
	return strings.Join(parts, ", ")
}

func metricLine(name string, m metrics.Summary) string {
	if name == "usage_audio_seconds" {
		return fmt.Sprintf("%-28s total %s s over %d run(s)", name, num(m.Sum), m.Count)
	}
	return fmt.Sprintf("%-28s n=%-3d p50 %-8s p95 %-8s min %-8s max %s", name, m.Count, num(m.P50), num(m.P95), num(m.Min), num(m.Max))
}

func num(v float64) string {
	if v == float64(int64(v)) {
		return fmt.Sprintf("%.0f", v)
	}
	if v < 10 {
		return fmt.Sprintf("%.3f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }
