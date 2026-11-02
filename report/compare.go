package report

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tendant/rteval/core/metrics"
	"github.com/tendant/rteval/core/result"
)

// Comparison is baseline vs candidate for every (scenario, target) pair
// present in either (design §37). Metrics are compared independently;
// there is no composite score.
type Comparison struct {
	Baseline   string       `json:"baseline"`
	Candidate  string       `json:"candidate"`
	Rows       []CompareRow `json:"rows"`
	Regressed  int          `json:"regressed"`
	Improved   int          `json:"improved"`
	Tolerance  float64      `json:"tolerance"`
	OnlyInBase []string     `json:"only_in_baseline,omitempty"`
	OnlyInCand []string     `json:"only_in_candidate,omitempty"`
	// Warnings note comparisons that may not mean what they seem, such as
	// a judge oracle answered by a different judge or prompt.
	Warnings []string `json:"warnings,omitempty"`
}

// CompareRow is one metric of one (scenario, target).
type CompareRow struct {
	Scenario string  `json:"scenario"`
	Target   string  `json:"target"`
	Metric   string  `json:"metric"`
	BaseP50  float64 `json:"baseline_p50"`
	BaseP95  float64 `json:"baseline_p95"`
	CandP50  float64 `json:"candidate_p50"`
	CandP95  float64 `json:"candidate_p95"`
	// DeltaP95 is (candidate - baseline) / baseline for p95; +inf when
	// the baseline is zero and the candidate is not.
	DeltaP95 float64 `json:"delta_p95"`
	// Verdict is "regressed", "improved" or "same" for the metric, judged on
	// p95 against the tolerance. Outcome rows use the outcomes instead.
	Verdict string `json:"verdict"`
	// Stat is the statistic compared: "p95" (default, empty), "mean"
	// for judge verdicts, where the mean is the pass rate, or "median"
	// when both sides carry raw values (benchmarks): then the change must
	// also be distinguishable, Diff's interval excluding 0.
	Stat string `json:"stat,omitempty"`
	// Diff is median(candidate) - median(baseline) with its 95%
	// bootstrap interval, for Stat "median".
	Diff *metrics.Interval `json:"diff,omitempty"`
	// For the synthetic "outcome" row.
	BaseOutcome result.Outcome `json:"baseline_outcome,omitempty"`
	CandOutcome result.Outcome `json:"candidate_outcome,omitempty"`
}

// lowerIsBetter reports whether a metric is a cost (latency, error rate,
// usage) rather than a quantity where more is fine.
func lowerIsBetter(metric string) bool {
	m := strings.ToLower(metric)
	return strings.HasSuffix(m, "_ms") || strings.Contains(m, "error") || strings.Contains(m, "usage") ||
		m == "wer" || m == "cer" || strings.Contains(m, "lag")
}

// Compare aligns two aggregate sets. tolerance is a fraction (0.1 = 10%);
// a p95 change beyond it in the bad direction is a regression.
func Compare(baseline, candidate []Aggregate, tolerance float64) Comparison {
	key := func(a Aggregate) string { return a.Scenario + "\x00" + a.Target }
	base := map[string]Aggregate{}
	cand := map[string]Aggregate{}
	var order []string
	for _, a := range baseline {
		base[key(a)] = a
		order = append(order, key(a))
	}
	for _, a := range candidate {
		if _, ok := base[key(a)]; !ok {
			order = append(order, key(a))
		}
		cand[key(a)] = a
	}
	c := Comparison{Tolerance: tolerance}
	for _, k := range order {
		b, inB := base[k]
		d, inC := cand[k]
		sc, tg := b.Scenario, b.Target
		if !inB {
			sc, tg = d.Scenario, d.Target
			c.OnlyInCand = append(c.OnlyInCand, sc+" -> "+tg)
			continue
		}
		if !inC {
			c.OnlyInBase = append(c.OnlyInBase, sc+" -> "+tg)
			continue
		}
		// Outcome row.
		row := CompareRow{Scenario: sc, Target: tg, Metric: "outcome", BaseOutcome: b.Outcome, CandOutcome: d.Outcome, Verdict: "same"}
		switch {
		case rank(d.Outcome) > rank(b.Outcome):
			row.Verdict = "regressed"
			c.Regressed++
		case rank(d.Outcome) < rank(b.Outcome):
			row.Verdict = "improved"
			c.Improved++
		}
		c.Rows = append(c.Rows, row)
		for name, bj := range b.Judges {
			if dj, ok := d.Judges[name]; ok && dj != bj {
				c.Warnings = append(c.Warnings, fmt.Sprintf("%s -> %s: %s was answered by a different judge (baseline %q, candidate %q)", sc, tg, name, bj, dj))
			}
		}
		names := map[string]bool{}
		for n := range b.Metrics {
			names[n] = true
		}
		for n := range d.Metrics {
			names[n] = true
		}
		var sorted []string
		for n := range names {
			sorted = append(sorted, n)
		}
		sort.Strings(sorted)
		for _, n := range sorted {
			bm, hasB := b.Metrics[n]
			dm, hasD := d.Metrics[n]
			if !hasB || !hasD || bm.Count == 0 || dm.Count == 0 {
				continue
			}
			row := CompareRow{Scenario: sc, Target: tg, Metric: n, BaseP50: bm.P50, BaseP95: bm.P95, CandP50: dm.P50, CandP95: dm.P95, Verdict: "same"}
			bv, dv := bm.P95, dm.P95
			bvals, dvals := b.Values[n], d.Values[n]
			significant := true
			if len(bvals) >= MinRunsToCompare && len(dvals) >= MinRunsToCompare && !strings.HasPrefix(n, "judge_") {
				// Raw values on both sides: compare medians, and only
				// call a change when it is distinguishable from noise.
				row.Stat = "median"
				bv, dv = metrics.Median(bvals), metrics.Median(dvals)
				diff := metrics.MedianDiffCI(bvals, dvals, statSeed(1, sc, tg, n))
				row.Diff = &diff
				significant = diff.Excludes(0)
			}
			if strings.HasPrefix(n, "judge_") {
				// Verdicts are 1/0: their mean is the pass rate.
				row.Stat = "mean"
				bv, dv = bm.Mean, dm.Mean
				row.BaseP50, row.BaseP95, row.CandP50, row.CandP95 = bv, bv, dv, dv
			}
			switch {
			case bv == 0 && dv == 0:
				row.DeltaP95 = 0
			case bv == 0:
				row.DeltaP95 = 1e9
			default:
				row.DeltaP95 = (dv - bv) / bv
			}
			worse := row.DeltaP95 > tolerance && significant
			better := row.DeltaP95 < -tolerance && significant
			if !lowerIsBetter(n) {
				worse, better = better, worse
			}
			if worse {
				row.Verdict = "regressed"
				c.Regressed++
			} else if better {
				row.Verdict = "improved"
				c.Improved++
			}
			c.Rows = append(c.Rows, row)
		}
	}
	return c
}

// LoadAggregates reads aggregates from a summary/matrix JSON, a load.json,
// or a run directory / list of run directories.
func LoadAggregates(path string) ([]Aggregate, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		if _, err := os.Stat(filepath.Join(path, BenchFile)); err == nil {
			return LoadAggregates(filepath.Join(path, BenchFile))
		}
		// A single run directory or a directory of them.
		if _, err := os.Stat(filepath.Join(path, "result.json")); err == nil {
			r, err := readResult(filepath.Join(path, "result.json"))
			if err != nil {
				return nil, err
			}
			return Build([]result.ScenarioResult{r}), nil
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		var rs []result.ScenarioResult
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			if r, err := readResult(filepath.Join(path, e.Name(), "result.json")); err == nil {
				rs = append(rs, r)
			}
		}
		if len(rs) == 0 {
			return nil, fmt.Errorf("%s: no run directories with result.json", path)
		}
		return Build(rs), nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Aggregates []Aggregate `json:"aggregates"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Aggregates) == 0 {
		return nil, fmt.Errorf("%s: no aggregates", path)
	}
	return doc.Aggregates, nil
}

func readResult(path string) (result.ScenarioResult, error) {
	var r result.ScenarioResult
	b, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

// WriteComparison renders the comparison.
func WriteComparison(w io.Writer, c Comparison) {
	fmt.Fprintf(w, "baseline:  %s\ncandidate: %s\ntolerance: %.0f%% on p95 (on the median, and only if distinguishable, where both sides keep raw values)\n\n", c.Baseline, c.Candidate, c.Tolerance*100)
	fmt.Fprintf(w, "%-24s %-16s %-28s %-18s %-18s %-9s %s\n", "scenario", "target", "metric", "baseline p50/p95", "candidate p50/p95", "delta", "")
	for _, r := range c.Rows {
		mark := ""
		switch r.Verdict {
		case "regressed":
			mark = "REGRESSED"
		case "improved":
			mark = "improved"
		}
		if r.Metric == "outcome" {
			fmt.Fprintf(w, "%-24s %-16s %-28s %-18s %-18s %-9s %s\n", r.Scenario, r.Target, "outcome", string(r.BaseOutcome), string(r.CandOutcome), "", mark)
			continue
		}
		delta := fmt.Sprintf("%+.1f%%", r.DeltaP95*100)
		if r.DeltaP95 >= 1e9 {
			delta = "+inf"
		}
		if r.Stat == "mean" {
			fmt.Fprintf(w, "%-24s %-16s %-28s %-18s %-18s %-9s %s\n", r.Scenario, r.Target, r.Metric,
				"pass rate "+num(r.BaseP50), "pass rate "+num(r.CandP50), delta, mark)
			continue
		}
		if r.Diff != nil {
			if mark == "" && !r.Diff.Excludes(0) {
				mark = "not distinguishable"
			}
			mark = strings.TrimSpace(fmt.Sprintf("median %+.0f [%+.0f, %+.0f] %s", r.Diff.Value, r.Diff.Lo, r.Diff.Hi, mark))
		}
		fmt.Fprintf(w, "%-24s %-16s %-28s %-18s %-18s %-9s %s\n", r.Scenario, r.Target, r.Metric,
			num(r.BaseP50)+"/"+num(r.BaseP95), num(r.CandP50)+"/"+num(r.CandP95), delta, mark)
	}
	for _, s := range c.OnlyInBase {
		fmt.Fprintf(w, "%-24s only in baseline\n", s)
	}
	for _, s := range c.OnlyInCand {
		fmt.Fprintf(w, "%-24s only in candidate\n", s)
	}
	for _, s := range c.Warnings {
		fmt.Fprintf(w, "warning: %s\n", s)
	}
	fmt.Fprintf(w, "\n%d regressed, %d improved\n", c.Regressed, c.Improved)
}

// WriteComparisonJSON writes the comparison to path.
func WriteComparisonJSON(path string, c Comparison) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}
