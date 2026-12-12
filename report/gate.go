package report

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	"github.com/tendant/rteval/core/metrics"
	"github.com/tendant/rteval/core/result"
)

// Gate is a release check: one agent's benchmark run (the candidate)
// against an earlier run of the same benchmark (the baseline). It blocks
// on what got worse beyond noise, not on every difference: a latency
// regresses only when its median moved by more than the tolerance, by at
// least the benchmark's min effect, and distinguishably; a test regresses
// only when fewer sessions passed by more than chance explains.
type Gate struct {
	Target    string `json:"target"`
	Benchmark string `json:"benchmark"`
	Repeat    int    `json:"repeat"`
	// Commit is the code measured, when known ($GITHUB_SHA in CI).
	Commit string `json:"commit,omitempty"`
	// Baseline says when the run compared against was measured; empty
	// when there is none. BaselineCommit is its commit, when known.
	Baseline       string `json:"baseline,omitempty"`
	BaselineCommit string `json:"baseline_commit,omitempty"`
	// Against is the reference target of a paired gate: both versions of
	// the agent measured in the same benchmark, taking turns.
	Against   string    `json:"against,omitempty"`
	Tolerance float64   `json:"tolerance"`
	Rows      []GateRow `json:"rows"`
	Regressed int       `json:"regressed"`
	Improved  int       `json:"improved"`
	// Failing lists the candidate's tests with a FAIL, each with a hint
	// when one is known for the agent's framework.
	Failing  []GateFailure `json:"failing,omitempty"`
	Errors   int           `json:"errors"`
	Warnings []string      `json:"warnings,omitempty"`
	Blocked  bool          `json:"blocked"`
	Reasons  []string      `json:"reasons,omitempty"`
}

// GateRow is one test's outcomes or one of its latencies.
type GateRow struct {
	Scenario string `json:"scenario"`
	// Metric is "passed" for the test's outcomes, else a latency metric.
	Metric string `json:"metric"`
	// For "passed": sessions that passed, of the sessions run.
	BasePass int `json:"baseline_pass,omitempty"`
	BaseRuns int `json:"baseline_runs,omitempty"`
	CandPass int `json:"candidate_pass,omitempty"`
	CandRuns int `json:"candidate_runs,omitempty"`
	// P is the one-sided Fisher exact p-value of the pass rate falling.
	P float64 `json:"p,omitempty"`
	// For a latency: medians in ms, sessions, and the median difference
	// (candidate - baseline) with its 95% interval.
	Base  float64           `json:"baseline_median,omitempty"`
	Cand  float64           `json:"candidate_median,omitempty"`
	BaseN int               `json:"baseline_n,omitempty"`
	CandN int               `json:"candidate_n,omitempty"`
	Diff  *metrics.Interval `json:"diff,omitempty"`
	// Verdict: regressed, improved, same, too-few (not gated: fewer than
	// MinRunsToCompare sessions on a side) or new (no baseline for it).
	Verdict string `json:"verdict"`
}

// GateFailure is a test that failed in the candidate.
type GateFailure struct {
	Scenario string `json:"scenario"`
	Failed   int    `json:"failed"`
	Runs     int    `json:"runs"`
	Reason   string `json:"reason,omitempty"`
	Hint     string `json:"hint,omitempty"`
}

// Gate verdicts.
const (
	GateRegressed = "regressed"
	GateImproved  = "improved"
	GateSame      = "same"
	GateTooFew    = "too-few"
	GateNew       = "new"
)

// GateAlpha is the significance level for a falling pass rate.
const GateAlpha = 0.05

// NewGate checks the candidate's target against base, which may be nil
// (no baseline yet: only errors, and with strict any FAIL, block). The
// candidate is a benchmark of one target; the baseline's target of the
// same name is used, or its only target when the name changed. strict
// blocks on any FAIL, not only on more FAILs than the baseline had.
func NewGate(base, cand *Bench, target string, tolerance float64, strict bool) *Gate {
	g := &Gate{Target: target, Benchmark: cand.Benchmark.Name, Repeat: cand.Settings.Repeat, Tolerance: tolerance}
	baseTarget := ""
	if base != nil {
		baseTarget = target
		if !hasTarget(base, target) {
			if len(base.Targets) == 1 {
				baseTarget = base.Targets[0].Name
				g.Warnings = append(g.Warnings, fmt.Sprintf("the baseline measured %s, not %s: compared anyway", baseTarget, target))
			} else {
				g.Warnings = append(g.Warnings, fmt.Sprintf("the baseline has no target %s: nothing to compare", target))
				base = nil
			}
		}
	}
	if base != nil {
		g.Baseline = base.Started.UTC().Format("2006-01-02 15:04 UTC")
		g.Warnings = append(g.Warnings, gateBenchWarnings(base, cand)...)
	}
	g.check(base, baseTarget, cand, strict)
	return g
}

// NewPairedGate checks target against reference, both measured in b:
// the pull request's agent and main's, taking turns in one benchmark, so
// the machine, the network and a hosted model's time of day are the same
// for both.
func NewPairedGate(b *Bench, reference, target string, tolerance float64, strict bool) *Gate {
	g := &Gate{Target: target, Against: reference, Benchmark: b.Benchmark.Name, Repeat: b.Settings.Repeat, Tolerance: tolerance}
	g.check(b, reference, b, strict)
	return g
}

// check compares cand's target with base's baseTarget (base nil: no
// baseline) and decides whether the gate blocks.
func (g *Gate) check(base *Bench, baseTarget string, cand *Bench, strict bool) {
	target, tolerance := g.Target, g.Tolerance
	fw := ""
	for _, t := range cand.Targets {
		if t.Name == target {
			fw = Framework(t.Adapter, t.Command)
		}
	}
	baseAgg := map[string]Aggregate{}
	if base != nil {
		for _, a := range base.Aggregates {
			if a.Target == baseTarget {
				baseAgg[a.Scenario] = a
			}
		}
	}
	minEffect := cand.Settings.MinEffectMs
	for _, a := range cand.Aggregates {
		if a.Target != target {
			continue
		}
		sc := a.Scenario
		if n := a.Outcomes[result.ERROR]; n > 0 {
			g.Errors += n
		}
		if n := a.Outcomes[result.FAIL]; n > 0 {
			reason := ""
			if len(a.Reasons) > 0 {
				reason = a.Reasons[0]
			}
			g.Failing = append(g.Failing, GateFailure{Scenario: sc, Failed: n, Runs: a.Runs, Reason: reason, Hint: Hint(fw, sc)})
		}
		b, ok := baseAgg[sc]
		row := GateRow{Scenario: sc, Metric: "passed", CandPass: a.Outcomes[result.PASS], CandRuns: gateRuns(a), Verdict: GateNew}
		if ok {
			row.BasePass, row.BaseRuns = b.Outcomes[result.PASS], gateRuns(b)
			row.Verdict = passVerdict(&row)
		}
		g.add(row)
		for _, name := range gateMetrics(a) {
			cv := a.Values[name]
			row := GateRow{Scenario: sc, Metric: name, Cand: metrics.Median(cv), CandN: len(cv), Verdict: GateNew}
			if bv := b.Values[name]; ok && len(bv) > 0 {
				row.Base, row.BaseN = metrics.Median(bv), len(bv)
				row.Verdict = GateTooFew
				if len(bv) >= MinRunsToCompare && len(cv) >= MinRunsToCompare {
					d := metrics.MedianDiffCI(bv, cv, statSeed(cand.Settings.Seed, sc, name, "gate"))
					row.Diff = &d
					row.Verdict = latencyVerdict(d, row.Base, tolerance, minEffect)
				}
			}
			g.add(row)
		}
	}
	if cand.ExitCode == result.ExitError {
		g.Blocked = true
		g.Reasons = append(g.Reasons, "the measurement is not trustworthy: "+strings.Join(cand.Warnings, "; "))
	}
	if g.Regressed > 0 {
		g.Blocked = true
		against := "the baseline"
		if g.Against != "" {
			against = g.Against
		}
		g.Reasons = append(g.Reasons, fmt.Sprintf("%d regression(s) against %s", g.Regressed, against))
	}
	if strict && len(g.Failing) > 0 {
		g.Blocked = true
		g.Reasons = append(g.Reasons, fmt.Sprintf("%d test(s) with a FAIL (--strict)", len(g.Failing)))
	}
	for _, r := range g.Rows {
		if r.Verdict == GateTooFew {
			g.Warnings = append(g.Warnings, fmt.Sprintf("latencies need at least %d sessions per test on both sides to be gated: run a benchmark with a higher repeat", MinRunsToCompare))
			break
		}
	}
}

func (g *Gate) add(r GateRow) {
	switch r.Verdict {
	case GateRegressed:
		g.Regressed++
	case GateImproved:
		g.Improved++
	}
	g.Rows = append(g.Rows, r)
}

func hasTarget(b *Bench, name string) bool {
	for _, t := range b.Targets {
		if t.Name == name {
			return true
		}
	}
	return false
}

// gateRuns counts the sessions that reached a verdict: SKIPs and ERRORs
// say nothing about whether the agent did what the test looks for.
func gateRuns(a Aggregate) int { return a.Outcomes[result.PASS] + a.Outcomes[result.FAIL] }

// gateMetrics are the benchmark latencies the candidate measured, in
// report order: the test's own measurement, then its breakdown.
func gateMetrics(cand Aggregate) []string {
	var out []string
	for n, vs := range cand.Values {
		if BenchMetric(n) && len(vs) > 0 {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return metricRank(out[i]) < metricRank(out[j]) || (metricRank(out[i]) == metricRank(out[j]) && out[i] < out[j])
	})
	return out
}

// passVerdict compares pass rates. With MinRunsToCompare sessions or more
// on both sides a fall counts only when Fisher's exact test says chance
// is unlikely (p < GateAlpha); with fewer, any fall counts.
func passVerdict(r *GateRow) string {
	if r.BaseRuns == 0 || r.CandRuns == 0 {
		return GateTooFew
	}
	br := float64(r.BasePass) / float64(r.BaseRuns)
	cr := float64(r.CandPass) / float64(r.CandRuns)
	if br == cr {
		return GateSame
	}
	if r.BaseRuns < MinRunsToCompare || r.CandRuns < MinRunsToCompare {
		if cr < br {
			return GateRegressed
		}
		return GateImproved
	}
	if cr < br {
		r.P = fisherLess(r.CandPass, r.CandRuns, r.BasePass, r.BaseRuns)
		if r.P < GateAlpha {
			return GateRegressed
		}
		return GateSame
	}
	if fisherLess(r.BasePass, r.BaseRuns, r.CandPass, r.CandRuns) < GateAlpha {
		return GateImproved
	}
	return GateSame
}

// fisherLess is the one-sided Fisher exact p-value that group a (aPass of
// aRuns) passes as rarely as it did or more rarely, given the passes of
// both groups together.
func fisherLess(aPass, aRuns, bPass, bRuns int) float64 {
	total := aPass + bPass
	p := 0.0
	for k := max(0, total-bRuns); k <= aPass; k++ {
		p += math.Exp(logChoose(aRuns, k) + logChoose(bRuns, total-k) - logChoose(aRuns+bRuns, total))
	}
	return math.Min(p, 1)
}

func logChoose(n, k int) float64 {
	a, _ := math.Lgamma(float64(n + 1))
	b, _ := math.Lgamma(float64(k + 1))
	c, _ := math.Lgamma(float64(n - k + 1))
	return a - b - c
}

// latencyVerdict calls a change when its interval excludes zero and it
// is at least minEffect ms and more than tolerance of the baseline.
func latencyVerdict(d metrics.Interval, base, tolerance, minEffect float64) string {
	need := math.Max(minEffect, tolerance*base)
	switch {
	case d.Lo > 0 && d.Value >= need:
		return GateRegressed
	case d.Hi < 0 && -d.Value >= need:
		return GateImproved
	}
	return GateSame
}

// gateBenchWarnings keeps BenchWarnings' notes on what differs between
// the runs, except the client host: CI runners differ every time.
func gateBenchWarnings(base, cand *Bench) []string {
	var out []string
	for _, w := range BenchWarnings(base, cand) {
		if !strings.HasPrefix(w, "measured from different clients") {
			out = append(out, w)
		}
	}
	return out
}

// WriteGate renders the gate as text, or as GitHub-flavoured Markdown for
// a pull request or a job summary.
func WriteGate(w io.Writer, g *Gate, markdown bool) {
	verdict := "PASSED"
	if g.Blocked {
		verdict = "BLOCKED"
	}
	sessions := fmt.Sprintf("%s, %d session(s) per test", g.Benchmark, g.Repeat)
	base := "compared with the baseline measured " + g.Baseline
	if g.BaselineCommit != "" {
		base = fmt.Sprintf("compared with the baseline of commit %s, measured %s", short(g.BaselineCommit), g.Baseline)
	}
	switch {
	case g.Against != "":
		base = fmt.Sprintf("compared with %s, measured in the same run, taking turns", g.Against)
	case g.Baseline == "":
		base = "no baseline to compare with yet: this run can become the baseline"
	}
	if markdown {
		fmt.Fprintf(w, "### rteval gate %s: %s\n\n%s; %s.\n", strings.ToLower(verdict), g.Target, sessions, base)
	} else {
		fmt.Fprintf(w, "gate %s: %s\n%s\n%s\n", verdict, g.Target, sessions, base)
	}
	for _, r := range g.Reasons {
		if markdown {
			fmt.Fprintf(w, "\n- **%s**", r)
		} else {
			fmt.Fprintf(w, "  blocked: %s\n", r)
		}
	}
	if markdown && len(g.Reasons) > 0 {
		fmt.Fprintln(w)
	}

	header := []string{"test", "measure", "baseline", "this run", "change", "verdict"}
	if g.Against != "" {
		header[2], header[3] = g.Against, g.Target
	}
	var rows [][]string
	last := ""
	for _, r := range g.Rows {
		sc := r.Scenario
		if sc == last {
			sc = ""
		}
		last = r.Scenario
		rows = append(rows, gateCells(sc, r))
	}
	if markdown {
		fmt.Fprintf(w, "\n| %s |\n|%s\n", strings.Join(header, " | "), strings.Repeat("---|", len(header)))
		for _, c := range rows {
			if c[5] == "slower" || c[5] == "fewer passed" {
				c[5] = "**" + c[5] + "**"
			}
			fmt.Fprintf(w, "| %s |\n", strings.Join(c, " | "))
		}
	} else {
		width := make([]int, len(header))
		for _, c := range append([][]string{header}, rows...) {
			for i, s := range c {
				width[i] = max(width[i], len(s))
			}
		}
		fmt.Fprintln(w)
		for _, c := range append([][]string{header}, rows...) {
			var line []string
			for i, s := range c {
				line = append(line, fmt.Sprintf("%-*s", width[i], s))
			}
			fmt.Fprintf(w, "  %s\n", strings.TrimRight(strings.Join(line, "  "), " "))
		}
	}

	if len(g.Failing) > 0 {
		if markdown {
			fmt.Fprintf(w, "\nTests with a FAIL in this run:\n\n")
		} else {
			fmt.Fprintf(w, "\nfailing in this run:\n")
		}
		for _, f := range g.Failing {
			line := fmt.Sprintf("%s: %d of %d failed", f.Scenario, f.Failed, f.Runs)
			if f.Reason != "" {
				line += " (" + f.Reason + ")"
			}
			if markdown {
				fmt.Fprintf(w, "- `%s`: %d of %d failed", f.Scenario, f.Failed, f.Runs)
				if f.Reason != "" {
					fmt.Fprintf(w, " (%s)", f.Reason)
				}
				fmt.Fprintln(w)
				if f.Hint != "" {
					fmt.Fprintf(w, "  - hint: %s\n", f.Hint)
				}
				continue
			}
			fmt.Fprintf(w, "  %s\n", line)
			if f.Hint != "" {
				fmt.Fprint(w, Wrap("hint: "+f.Hint, "    ", 78))
			}
		}
	}
	for i, s := range g.Warnings {
		if markdown {
			if i == 0 {
				fmt.Fprintln(w)
			}
			fmt.Fprintf(w, "> warning: %s\n", s)
		} else {
			if i == 0 {
				fmt.Fprintln(w)
			}
			fmt.Fprintf(w, "warning: %s\n", s)
		}
	}
	tol := fmt.Sprintf("A latency counts as slower when its median rose by more than %.0f%% and the benchmark's min effect, and the rise is distinguishable from noise (its 95%% interval excludes 0). A test counts as passing less often when Fisher's exact test puts the drop below %.0f%% chance.", g.Tolerance*100, GateAlpha*100)
	if markdown {
		fmt.Fprintf(w, "\n<sub>%s</sub>\n", tol)
	} else {
		fmt.Fprintf(w, "\n%s", Wrap(tol, "", 78))
	}
}

func gateCells(sc string, r GateRow) []string {
	words := map[string]string{GateSame: "no clear change", GateTooFew: "too few sessions", GateNew: "new"}
	if r.Metric == "passed" {
		c := []string{sc, "passed", "", fmt.Sprintf("%d/%d", r.CandPass, r.CandRuns), "", words[r.Verdict]}
		if r.Verdict != GateNew {
			c[2] = fmt.Sprintf("%d/%d", r.BasePass, r.BaseRuns)
		}
		switch r.Verdict {
		case GateRegressed:
			c[5] = "fewer passed"
		case GateImproved:
			c[5] = "more passed"
		}
		if r.P > 0 && r.Verdict != GateImproved {
			c[4] = fmt.Sprintf("p=%.2f", r.P)
		}
		return c
	}
	c := []string{sc, metricWords(r.Metric), "", fmt.Sprintf("%.0f ms", r.Cand), "", words[r.Verdict]}
	if r.BaseN > 0 {
		c[2] = fmt.Sprintf("%.0f ms", r.Base)
	}
	if r.Diff != nil {
		c[4] = fmt.Sprintf("%s ms [%s, %s]", signed(r.Diff.Value), signed(r.Diff.Lo), signed(r.Diff.Hi))
	}
	switch r.Verdict {
	case GateRegressed:
		c[5] = "slower"
	case GateImproved:
		c[5] = "faster"
	}
	return c
}

// short abbreviates a commit hash.
func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
