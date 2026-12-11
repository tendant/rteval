package report

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tendant/rteval/core/benchmark"
	"github.com/tendant/rteval/core/metrics"
	"github.com/tendant/rteval/core/result"
)

// BenchFile is the name of a benchmark's result in its run directory.
const BenchFile = "bench.json"

// MinRunsToCompare is the fewest observations per side for a verdict.
const MinRunsToCompare = 3

// Verdicts of a benchmark comparison.
const (
	Faster     = "faster"
	Slower     = "slower"
	Higher     = "higher"
	Lower      = "lower"
	Indistinct = "not distinguishable"
	TooFewRuns = "too few runs"
)

// Bench is the result of one benchmark run (`rteval bench`): what was
// measured, how, where, and the measurements with their uncertainty.
type Bench struct {
	Benchmark benchmark.Identity `json:"benchmark"`
	Settings  BenchSettings      `json:"settings"`
	Client    BenchClient        `json:"client"`
	Started   time.Time          `json:"started"`
	Finished  time.Time          `json:"finished"`
	Targets   []BenchTarget      `json:"targets"`
	// Aggregates carry raw Values, so `compare` can test differences
	// between two benchmark runs, not only p95 deltas.
	Aggregates  []Aggregate       `json:"aggregates"`
	Stats       []BenchStat       `json:"stats"`
	Comparisons []BenchComparison `json:"comparisons,omitempty"`
	Skipped     []string          `json:"skipped,omitempty"`
	Warnings    []string          `json:"warnings,omitempty"`
	ExitCode    int               `json:"exit_code"`
}

// BenchSettings are the benchmark's run settings, as executed.
type BenchSettings struct {
	Repeat  int               `json:"repeat"`
	Warmup  int               `json:"warmup"`
	Order   string            `json:"order"`
	Seed    int64             `json:"seed"`
	Measure benchmark.Measure `json:"measure"`
	// MinEffectMs is the smallest median difference called a difference.
	MinEffectMs float64 `json:"min_effect_ms"`
	// RunOrder is "target/scenario" for every measured session in the
	// order it ran, so the interleaving is visible in the artifact.
	RunOrder []string `json:"run_order"`
}

// BenchClient is where the measurement ran: comparisons between runs
// from different clients include the network between them.
type BenchClient struct {
	Rteval   string `json:"rteval"`
	Host     string `json:"host"`
	Platform string `json:"platform"`
}

// BenchTarget is one target as measured.
type BenchTarget struct {
	Name     string            `json:"name"`
	Adapter  string            `json:"adapter"`
	Endpoint string            `json:"endpoint,omitempty"`
	Command  []string          `json:"command,omitempty"`
	Config   map[string]string `json:"config,omitempty"` // redacted
	// Measure is the effective value of each benchmark.MeasureKeys entry
	// ("default" when neither the benchmark nor the target sets it).
	Measure map[string]string `json:"measure"`
	// ConnectProbe is TCP connect time to the endpoint's host, sampled
	// before the benchmark: the network share of every latency.
	ConnectProbe *metrics.Summary `json:"connect_probe_ms,omitempty"`
	ProbeNote    string           `json:"probe_note,omitempty"`
}

// BenchStat is one metric of one (scenario, target).
type BenchStat struct {
	Scenario string           `json:"scenario"`
	Target   string           `json:"target"`
	Metric   string           `json:"metric"`
	N        int              `json:"n"`
	Median   metrics.Interval `json:"median"` // with 95% bootstrap interval
	P95      float64          `json:"p95"`
	Min      float64          `json:"min"`
	Max      float64          `json:"max"`
	// Censored is how many of the N values are lower bounds (a session
	// that never produced the end event). The median is then a lower
	// bound too unless every censored value lies above it; p95 and max
	// are lower bounds whenever Censored > 0.
	Censored      int  `json:"censored,omitempty"`
	MedianAtLeast bool `json:"median_at_least,omitempty"`
}

// BenchComparison is one target against the reference target (the first
// listed that has the metric) for one scenario and metric.
type BenchComparison struct {
	Scenario  string `json:"scenario"`
	Metric    string `json:"metric"`
	Reference string `json:"reference"`
	Target    string `json:"target"`
	// Diff is median(target) - median(reference) with a 95% bootstrap
	// interval; the verdict is decided by whether it excludes 0.
	Diff    metrics.Interval `json:"diff"`
	Verdict string           `json:"verdict"`
}

// statSeed derives a repeatable bootstrap seed per series.
func statSeed(seed int64, parts ...string) int64 {
	h := fnv.New64a()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return seed ^ int64(h.Sum64()>>1)
}

// Analyze fills Stats, Comparisons and the measurement warnings from the
// aggregates and targets. Same values and seed give the same output.
func (b *Bench) Analyze() {
	b.Stats, b.Comparisons = nil, nil
	order := map[string]int{}
	for i, t := range b.Targets {
		order[t.Name] = i
	}
	aggs := append([]Aggregate(nil), b.Aggregates...)
	sort.SliceStable(aggs, func(i, j int) bool { return order[aggs[i].Target] < order[aggs[j].Target] })
	byScenario := map[string][]Aggregate{}
	var scenarios []string
	for _, a := range aggs {
		if _, ok := byScenario[a.Scenario]; !ok {
			scenarios = append(scenarios, a.Scenario)
		}
		byScenario[a.Scenario] = append(byScenario[a.Scenario], a)
	}
	// Keep scenario order as first seen in the original aggregates.
	first := map[string]int{}
	for i, a := range b.Aggregates {
		if _, ok := first[a.Scenario]; !ok {
			first[a.Scenario] = i
		}
	}
	sort.SliceStable(scenarios, func(i, j int) bool { return first[scenarios[i]] < first[scenarios[j]] })

	for _, sc := range scenarios {
		group := byScenario[sc]
		for _, name := range metricNames(group) {
			if !BenchMetric(name) {
				continue
			}
			var ref *Aggregate
			for i := range group {
				a := &group[i]
				vs := a.Values[name]
				if len(vs) == 0 {
					continue
				}
				m := metrics.Summarize(vs)
				st := BenchStat{Scenario: sc, Target: a.Target, Metric: name, N: len(vs),
					Median: metrics.MedianCI(vs, statSeed(b.Settings.Seed, sc, a.Target, name)), P95: m.P95, Min: m.Min, Max: m.Max}
				for _, c := range a.Censored[name] {
					st.Censored++
					if c <= st.Median.Value {
						st.MedianAtLeast = true
					}
				}
				b.Stats = append(b.Stats, st)
				if ref == nil {
					ref = a
					continue
				}
				c := BenchComparison{Scenario: sc, Metric: name, Reference: ref.Target, Target: a.Target}
				rv := ref.Values[name]
				c.Diff = metrics.MedianDiffCI(rv, vs, statSeed(b.Settings.Seed, sc, ref.Target, a.Target, name))
				c.Verdict = verdict(name, c.Diff, len(rv), len(vs), b.Settings.MinEffectMs)
				b.Comparisons = append(b.Comparisons, c)
			}
		}
	}
	b.Warnings = append(b.Warnings, measureWarnings(b.Targets)...)
}

// BenchMetric selects what a benchmark reports: latencies, not billing,
// the generator's own pacing lag (checked, not compared) or how far a
// target's audio runs ahead of playback (a delivery pattern, kept in
// each run's metrics).
func BenchMetric(name string) bool {
	return strings.HasSuffix(name, "_ms") && name != "scheduler_lag_ms" && name != "playback_queue_ms"
}

// verdict calls a difference only when its interval excludes zero and
// the median difference is at least minEffect.
func verdict(metric string, d metrics.Interval, na, nb int, minEffect float64) string {
	if na < MinRunsToCompare || nb < MinRunsToCompare {
		return TooFewRuns
	}
	if !d.Excludes(0) || (d.Value < minEffect && d.Value > -minEffect) {
		return Indistinct
	}
	up, down := Higher, Lower
	if lowerIsBetter(metric) {
		up, down = Slower, Faster
	}
	if d.Lo > 0 {
		return up
	}
	return down
}

func metricNames(group []Aggregate) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range group {
		for n := range a.Values {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return metricRank(out[i]) < metricRank(out[j]) || (metricRank(out[i]) == metricRank(out[j]) && out[i] < out[j])
	})
	return out
}

// metricRank puts the scenario's headline metrics first and the
// breakdown after, in the order a turn happens.
func metricRank(n string) int {
	switch n {
	case MetricEOTDetection:
		return 1
	case MetricGeneration:
		return 2
	case MetricFirstText:
		return 3
	case MetricConnect:
		return 4
	}
	return 0
}

// Derived metric names (computed by the bench runner from each timeline).
const (
	MetricConnect      = "connect_ms"
	MetricEOTDetection = "eot_detection_ms"
	MetricGeneration   = "generation_ms"
	MetricFirstText    = "first_text_ms"
)

func measureWarnings(ts []BenchTarget) []string {
	var out []string
	for _, k := range benchmark.MeasureKeys {
		vals := map[string][]string{}
		for _, t := range ts {
			v := t.Measure[k]
			vals[v] = append(vals[v], t.Name)
		}
		if len(vals) < 2 {
			continue
		}
		var parts []string
		for v, names := range vals {
			parts = append(parts, fmt.Sprintf("%s=%s", strings.Join(names, ","), v))
		}
		sort.Strings(parts)
		out = append(out, fmt.Sprintf("%s differs across targets (%s): the measurement itself differs; pin it in the benchmark's measure:", k, strings.Join(parts, "; ")))
	}
	return out
}

// WriteBenchJSON writes the bench result to path.
func WriteBenchJSON(path string, b *Bench) error {
	out, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

// LoadBench reads a bench.json, or the bench.json in a directory. It
// returns (nil, nil) for a file that is not a benchmark result.
func LoadBench(path string) (*Bench, error) {
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		path = filepath.Join(path, BenchFile)
		if _, err := os.Stat(path); err != nil {
			return nil, nil
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var b Bench
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, nil
	}
	if b.Benchmark.SHA256 == "" {
		return nil, nil
	}
	return &b, nil
}

// BenchWarnings notes why two benchmark runs may not be comparable:
// a different benchmark definition, measurement settings or client.
func BenchWarnings(base, cand *Bench) []string {
	var out []string
	if base.Benchmark.Name != cand.Benchmark.Name {
		out = append(out, fmt.Sprintf("different benchmarks: %q vs %q", base.Benchmark.Name, cand.Benchmark.Name))
	} else if base.Benchmark.SHA256 != cand.Benchmark.SHA256 {
		var what []string
		for name, s := range base.Benchmark.Scenarios {
			if c, ok := cand.Benchmark.Scenarios[name]; ok && c != s {
				what = append(what, "scenario "+name)
			}
		}
		for f, s := range base.Benchmark.Fixtures {
			if c, ok := cand.Benchmark.Fixtures[f]; ok && c != s {
				what = append(what, "fixture "+f)
			}
		}
		sort.Strings(what)
		detail := "the benchmark file"
		if len(what) > 0 {
			detail = strings.Join(what, ", ")
		}
		out = append(out, fmt.Sprintf("benchmark %s changed between runs (%s -> %s; %s differ): figures may not measure the same thing",
			base.Benchmark.Name, base.Benchmark.Short(), cand.Benchmark.Short(), detail))
	}
	bt := map[string]BenchTarget{}
	for _, t := range base.Targets {
		bt[t.Name] = t
	}
	for _, t := range cand.Targets {
		b, ok := bt[t.Name]
		if !ok {
			continue
		}
		for _, k := range benchmark.MeasureKeys {
			if b.Measure[k] != t.Measure[k] {
				out = append(out, fmt.Sprintf("%s: %s was %s, now %s", t.Name, k, b.Measure[k], t.Measure[k]))
			}
		}
	}
	for _, side := range []struct {
		name string
		b    *Bench
	}{{"baseline", base}, {"candidate", cand}} {
		n := 0
		for _, st := range side.b.Stats {
			n += st.Censored
		}
		if n > 0 {
			out = append(out, fmt.Sprintf("%s has %d value(s) that are lower bounds (sessions that never produced the end event): differences involving them understate the gap", side.name, n))
		}
	}
	if base.Client.Host != cand.Client.Host {
		out = append(out, fmt.Sprintf("measured from different clients (%s vs %s): network paths differ", base.Client.Host, cand.Client.Host))
	}
	return out
}

// WriteBench renders the benchmark result.
func WriteBench(w io.Writer, b *Bench) {
	writeBenchSummary(w, b)
	fmt.Fprintf(w, "\n--- details ---\n\n")
	s := b.Settings
	fmt.Fprintf(w, "benchmark %s  sha256 %s\n", b.Benchmark.Name, b.Benchmark.Short())
	fmt.Fprintf(w, "repeat %d, warmup %d, %s (seed %d), min effect %sms; client %s (%s), rteval %s\n",
		s.Repeat, s.Warmup, s.Order, s.Seed, num(s.MinEffectMs), b.Client.Host, b.Client.Platform, b.Client.Rteval)
	fmt.Fprintf(w, "%s -> %s (%s)\n", b.Started.UTC().Format(time.RFC3339), b.Finished.UTC().Format(time.RFC3339), b.Finished.Sub(b.Started).Round(time.Second))

	tw := 8
	for _, t := range b.Targets {
		if len(t.Name) > tw {
			tw = len(t.Name)
		}
	}
	fmt.Fprintf(w, "\n%-*s  %-22s %s\n", tw, "target", "connect probe (TCP)", "measure")
	for _, t := range b.Targets {
		probe := "-"
		if t.ConnectProbe != nil {
			probe = fmt.Sprintf("p50 %sms", num(t.ConnectProbe.P50))
		} else if t.ProbeNote != "" {
			probe = t.ProbeNote
		}
		var ms []string
		for _, k := range benchmark.MeasureKeys {
			ms = append(ms, k+"="+t.Measure[k])
		}
		fmt.Fprintf(w, "%-*s  %-22s %s\n", tw, t.Name, probe, strings.Join(ms, " "))
	}

	outcomes := map[string]Aggregate{}
	for _, a := range b.Aggregates {
		outcomes[a.Scenario+"\x00"+a.Target] = a
	}
	mw := 16
	for _, st := range b.Stats {
		if len(st.Metric) > mw {
			mw = len(st.Metric)
		}
	}
	scenario := ""
	for _, st := range b.Stats {
		if st.Scenario != scenario {
			scenario = st.Scenario
			fmt.Fprintf(w, "\n%s\n", scenario)
			var oc []string
			for _, t := range b.Targets {
				if a, ok := outcomes[scenario+"\x00"+t.Name]; ok {
					oc = append(oc, fmt.Sprintf("%s %d/%d PASS", t.Name, a.Outcomes[result.PASS], a.Runs))
				}
			}
			fmt.Fprintf(w, "  outcomes: %s\n", strings.Join(oc, ", "))
			fmt.Fprintf(w, "  %-*s  %-*s  %4s  %8s  %-20s %8s\n", mw, "metric", tw, "target", "n", "median", "95% interval", "p95")
		}
		median, p95, n := num(round1(st.Median.Value)), num(round1(st.P95)), fmt.Sprint(st.N)
		if st.MedianAtLeast {
			median = ">=" + median
		}
		if st.Censored > 0 {
			p95 = ">=" + p95
			n = fmt.Sprintf("%d*", st.N)
		}
		fmt.Fprintf(w, "  %-*s  %-*s  %4s  %8s  %-20s %8s\n", mw, st.Metric, tw, st.Target, n,
			median, fmt.Sprintf("[%s, %s]", num(round1(st.Median.Lo)), num(round1(st.Median.Hi))), p95)
		for _, c := range b.Comparisons {
			if c.Scenario == st.Scenario && c.Metric == st.Metric && c.Target == st.Target {
				fmt.Fprintf(w, "  %-*s  %-*s  vs %s: %sms [%s, %s] %s\n", mw, "", tw, "", c.Reference,
					signed(c.Diff.Value), signed(c.Diff.Lo), signed(c.Diff.Hi), c.Verdict)
			}
		}
	}
	for _, st := range b.Stats {
		if st.Censored > 0 {
			fmt.Fprintf(w, "\n* n includes sessions that never produced the end event, counted as at least the time they watched for it; >= marks a lower bound\n")
			break
		}
	}
	for _, s := range b.Skipped {
		fmt.Fprintf(w, "\nSKIP  %s", s)
	}
	if len(b.Skipped) > 0 {
		fmt.Fprintln(w)
	}
	for _, s := range b.Warnings {
		fmt.Fprintf(w, "\nwarning: %s", s)
	}
	if len(b.Warnings) > 0 {
		fmt.Fprintln(w)
	}
}

// writeBenchSummary is the part of a benchmark a reader needs first: per
// test, what it looks for, and per target how many sessions passed, the
// median of the test's main measurement and how it compares.
func writeBenchSummary(w io.Writer, b *Bench) {
	var names []string
	tw := 8
	framework := map[string]string{}
	for _, t := range b.Targets {
		names = append(names, t.Name)
		tw = max(tw, len(t.Name))
		framework[t.Name] = Framework(t.Adapter, t.Command)
	}
	fmt.Fprintf(w, "%s: %s, %d session(s) per test per agent (%s)\n", b.Benchmark.Name,
		strings.Join(names, " vs "), b.Settings.Repeat, b.Finished.Sub(b.Started).Round(time.Second))

	byScenario := map[string][]Aggregate{}
	var order []string
	for _, a := range b.Aggregates {
		if _, ok := byScenario[a.Scenario]; !ok {
			order = append(order, a.Scenario)
		}
		byScenario[a.Scenario] = append(byScenario[a.Scenario], a)
	}
	for _, sc := range order {
		group := byScenario[sc]
		head := sc
		for _, a := range group {
			if a.Behavior != "" {
				head += ": " + a.Behavior
				break
			}
		}
		fmt.Fprintf(w, "\n%s\n", head)
		headline := ""
		for _, st := range b.Stats {
			if st.Scenario == sc && metricRank(st.Metric) == 0 {
				headline = st.Metric
				break
			}
		}
		sort.SliceStable(group, func(i, j int) bool { return indexOf(names, group[i].Target) < indexOf(names, group[j].Target) })
		for _, a := range group {
			line := fmt.Sprintf("  %-*s  %d/%d PASS", tw, a.Target, a.Outcomes[result.PASS], a.Runs)
			if n := a.Outcomes[result.ERROR]; n > 0 {
				line += fmt.Sprintf(", %d ERROR", n)
			}
			for _, st := range b.Stats {
				if st.Scenario != sc || st.Target != a.Target || st.Metric != headline {
					continue
				}
				median := fmt.Sprintf("%.0f ms", st.Median.Value)
				if st.MedianAtLeast {
					median = "at least " + median
				}
				line += fmt.Sprintf("   %s %s", metricWords(st.Metric), median)
				for _, c := range b.Comparisons {
					if c.Scenario == sc && c.Metric == st.Metric && c.Target == a.Target {
						line += "   " + comparisonWords(c)
					}
				}
			}
			fmt.Fprintln(w, line)
			if h := Hint(framework[a.Target], sc); h != "" && a.Outcomes[result.FAIL] > 0 {
				fmt.Fprint(w, Wrap("hint: "+h, strings.Repeat(" ", tw+4), max(78, tw+4+64)))
			}
		}
	}
	fmt.Fprintln(w, "\nx/n PASS: sessions that did what the test looks for. Times are medians.")
	writeReliability(w, ReliabilityFromAggregates(b.Aggregates, names))
}

// metricWords names a metric for a reader: barge_in_latency_ms reads
// "barge-in latency".
func metricWords(m string) string {
	m = strings.TrimSuffix(m, "_ms")
	m = strings.ReplaceAll(m, "barge_in", "barge-in")
	return strings.ReplaceAll(m, "_", " ")
}

// comparisonWords says how a target compares with the reference.
func comparisonWords(c BenchComparison) string {
	d := fmt.Sprintf("%.0f", abs(c.Diff.Value))
	switch c.Verdict {
	case Faster, Lower, Slower, Higher:
		return fmt.Sprintf("%s ms %s than %s", d, c.Verdict, c.Reference)
	case TooFewRuns:
		return fmt.Sprintf("(too few sessions to compare with %s)", c.Reference)
	}
	return fmt.Sprintf("(no clear difference from %s)", c.Reference)
}

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return len(xs)
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func round1(v float64) float64 { return float64(int64(v*10+0.5*sign(v))) / 10 }

func sign(v float64) float64 {
	if v < 0 {
		return -1
	}
	return 1
}

// signed formats a millisecond difference with its sign, without "-0".
func signed(v float64) string {
	if v > -0.5 && v < 0.5 {
		return "0"
	}
	return fmt.Sprintf("%+.0f", v)
}
