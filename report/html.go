package report

import (
	_ "embed"
	"fmt"
	"html"
	"html/template"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/tendant/rteval/core/benchmark"
	"github.com/tendant/rteval/core/result"
)

//go:embed html.tmpl
var htmlTemplate string

// HTMLInput is what a report page shows: a benchmark result, or plain
// aggregates (summary, matrix, load or run directories).
type HTMLInput struct {
	Title  string
	Source string
	Bench  *Bench
	Aggs   []Aggregate
	// Sessions, when given, add each scenario's checks and a timeline
	// per session (LoadSessions reads them from the run directories).
	Sessions []Session
	Now      time.Time
}

// WriteHTML renders a self-contained HTML page (inline CSS and SVG, no
// scripts or external resources), so it can be archived, mailed or
// opened offline.
func WriteHTML(w io.Writer, in HTMLInput) error {
	if in.Now.IsZero() {
		in.Now = time.Now()
	}
	aggs := in.Aggs
	if in.Bench != nil {
		aggs = in.Bench.Aggregates
	}
	page := htmlPage{Title: in.Title, Source: in.Source, Generated: in.Now.UTC().Format(time.RFC3339), Bench: in.Bench}
	if page.Title == "" {
		page.Title = "rteval report"
		if in.Bench != nil {
			page.Title = "Benchmark " + in.Bench.Benchmark.Name
		}
	}
	page.Scenarios, page.Targets = axes(aggs)
	if in.Bench != nil {
		// The reference (first listed) target first.
		page.Targets = nil
		for _, t := range in.Bench.Targets {
			page.Targets = append(page.Targets, t.Name)
		}
		page.Header = benchHeader(in.Bench)
		page.TargetRows = benchTargets(in.Bench)
	}
	page.Outcomes = outcomeGrid(aggs, page.Scenarios, page.Targets)
	if in.Bench != nil {
		page.Sections = benchSections(in.Bench)
	} else {
		page.Sections = aggregateSections(aggs, page.Scenarios, page.Targets)
	}
	if len(in.Sessions) > 0 {
		page.Sections = withSessions(page.Sections, in.Sessions, page.Scenarios, page.Targets)
		page.Scorecard = scorecard(in.Sessions, page.Scenarios, page.Targets)
		page.Conditions = conditions(in.Sessions, page.Scenarios, page.Targets)
		page.Health = health(in.Sessions)
		page.Reliability = ReliabilityFromSessions(in.Sessions, page.Targets)
	}
	for _, a := range aggs {
		for _, r := range a.Reasons {
			page.Reasons = append(page.Reasons, htmlReason{Scenario: a.Scenario, Target: a.Target, Reason: r})
		}
	}
	t, err := template.New("report").Funcs(template.FuncMap{"lower": strings.ToLower}).Parse(htmlTemplate)
	if err != nil {
		return err
	}
	return t.Execute(w, page)
}

type htmlPage struct {
	Title, Source, Generated string
	Bench                    *Bench
	Header                   []htmlKV
	TargetRows               []htmlTarget
	Scenarios, Targets       []string
	Outcomes                 [][]htmlCell // [scenario][target]
	Sections                 []htmlSection
	Reasons                  []htmlReason
	// With sessions: what each target did, and what went wrong with the
	// runs, instead of the PASS/FAIL outcome grid and failure list.
	Scorecard   *htmlScorecard
	Health      *htmlHealth
	Reliability []Reliability
	Conditions  []htmlConditions
}

type htmlKV struct{ K, V string }

type htmlTarget struct {
	Name, Adapter, Where, Probe string
	Measure                     []htmlKV
}

type htmlCell struct {
	Text, Class string
}

type htmlReason struct{ Scenario, Target, Reason string }

type htmlSection struct {
	Scenario    string
	Description string
	Checks      *htmlChecks
	Metrics     []htmlMetric
	Groups      []htmlSessionGroup
}

// withSessions gives every scenario a section, in page order, with its
// checks and session timelines next to its metrics.
func withSessions(secs []htmlSection, sessions []Session, scenarios, targets []string) []htmlSection {
	by := map[string]htmlSection{}
	for _, s := range secs {
		by[s.Scenario] = s
	}
	var out []htmlSection
	for _, sc := range scenarios {
		s := by[sc]
		s.Scenario = sc
		s.Description = description(sessions, sc)
		s.Checks = checkTable(sessions, sc, targets)
		s.Groups = sessionGroups(sessions, sc, targets)
		if s.Checks != nil || len(s.Metrics) > 0 || len(s.Groups) > 0 {
			out = append(out, s)
		}
	}
	return out
}

type htmlMetric struct {
	Name  string
	Note  string
	Chart template.HTML
	Rows  []htmlRow
}

type htmlRow struct {
	Target                        string
	N                             int
	Censored                      int // of N, lower bounds (bench)
	Median, Interval, P50, P95    string
	Min, Max                      string
	Versus, Verdict, VerdictClass string
	Reference                     bool
}

func benchHeader(b *Bench) []htmlKV {
	s := b.Settings
	kv := []htmlKV{
		{"Benchmark", fmt.Sprintf("%s (sha256 %s)", b.Benchmark.Name, b.Benchmark.Short())},
		{"Settings", fmt.Sprintf("repeat %d, warmup %d, %s order, seed %d, min effect %s ms", s.Repeat, s.Warmup, s.Order, s.Seed, num(s.MinEffectMs))},
		{"Client", fmt.Sprintf("%s (%s), rteval %s", b.Client.Host, b.Client.Platform, b.Client.Rteval)},
		{"Window", fmt.Sprintf("%s to %s (%s)", b.Started.UTC().Format("2006-01-02 15:04:05"), b.Finished.UTC().Format("15:04:05 MST"), b.Finished.Sub(b.Started).Round(time.Second))},
		{"Sessions", fmt.Sprintf("%d measured", len(s.RunOrder))},
	}
	return kv
}

func benchTargets(b *Bench) []htmlTarget {
	var out []htmlTarget
	for _, t := range b.Targets {
		ht := htmlTarget{Name: t.Name, Adapter: t.Adapter, Where: t.Endpoint}
		if ht.Where == "" && len(t.Command) > 0 {
			ht.Where = strings.Join(t.Command, " ")
		}
		switch {
		case t.ConnectProbe != nil:
			ht.Probe = fmt.Sprintf("p50 %s ms (n=%d)", num(round1(t.ConnectProbe.P50)), t.ConnectProbe.Count)
		case t.ProbeNote != "":
			ht.Probe = t.ProbeNote
		default:
			ht.Probe = "-"
		}
		for _, k := range benchmark.MeasureKeys {
			ht.Measure = append(ht.Measure, htmlKV{k, t.Measure[k]})
		}
		out = append(out, ht)
	}
	return out
}

func outcomeGrid(aggs []Aggregate, scenarios, targets []string) [][]htmlCell {
	cell := map[string]Aggregate{}
	for _, a := range aggs {
		cell[a.Scenario+"\x00"+a.Target] = a
	}
	var out [][]htmlCell
	for _, s := range scenarios {
		var row []htmlCell
		for _, t := range targets {
			a, ok := cell[s+"\x00"+t]
			if !ok {
				row = append(row, htmlCell{"–", "muted"})
				continue
			}
			text := string(a.Outcome)
			if a.Runs > 1 {
				text = fmt.Sprintf("%d/%d PASS", a.Outcomes[result.PASS], a.Runs)
			}
			row = append(row, htmlCell{text, "outcome-" + strings.ToLower(string(a.Outcome))})
		}
		out = append(out, row)
	}
	return out
}

var metricNotes = map[string]string{
	"response_latency_ms": "End of user audio to first agent audio, as the client sees it. Includes the target's end-of-turn detection.",
	"barge_in_latency_ms": "User starts talking over the agent to the agent's audio stopping.",
	MetricEOTDetection:    "End of the user's turn to the end of turn (vad.eot) the reply answered. Negative: decided during the fixture's trailing silence.",
	MetricGeneration:      "That end of turn to the first agent audio.",
	MetricFirstText:       "End of the user's turn to the first agent text.",
	MetricConnect:         "session.created to session.connected: connection setup and handshake.",
}

func benchSections(b *Bench) []htmlSection {
	values := map[string][]float64{}
	for _, a := range b.Aggregates {
		for m, vs := range a.Values {
			values[a.Scenario+"\x00"+a.Target+"\x00"+m] = vs
		}
	}
	var out []htmlSection
	idx := map[string]int{}
	metricIdx := map[string]int{}
	for _, st := range b.Stats {
		si, ok := idx[st.Scenario]
		if !ok {
			si = len(out)
			idx[st.Scenario] = si
			out = append(out, htmlSection{Scenario: st.Scenario})
		}
		key := st.Scenario + "\x00" + st.Metric
		mi, ok := metricIdx[key]
		if !ok {
			mi = len(out[si].Metrics)
			metricIdx[key] = mi
			out[si].Metrics = append(out[si].Metrics, htmlMetric{Name: st.Metric, Note: metricNotes[st.Metric]})
		}
		row := htmlRow{Target: st.Target, N: st.N, Median: num(round1(st.Median.Value)),
			Interval: fmt.Sprintf("%s – %s", num(round1(st.Median.Lo)), num(round1(st.Median.Hi))),
			P95:      num(round1(st.P95)), Min: num(round1(st.Min)), Max: num(round1(st.Max)), Reference: true, Censored: st.Censored}
		if st.MedianAtLeast {
			row.Median = "≥ " + row.Median
		}
		if st.Censored > 0 {
			row.P95, row.Max = "≥ "+row.P95, "≥ "+row.Max
		}
		for _, c := range b.Comparisons {
			if c.Scenario == st.Scenario && c.Metric == st.Metric && c.Target == st.Target {
				row.Reference = false
				row.Versus = fmt.Sprintf("%s ms [%s, %s] vs %s", signed(c.Diff.Value), signed(c.Diff.Lo), signed(c.Diff.Hi), c.Reference)
				row.Verdict = c.Verdict
				row.VerdictClass = "verdict-" + strings.ReplaceAll(c.Verdict, " ", "-")
			}
		}
		out[si].Metrics[mi].Rows = append(out[si].Metrics[mi].Rows, row)
	}
	for si := range out {
		for mi := range out[si].Metrics {
			m := &out[si].Metrics[mi]
			var series []chartSeries
			for _, r := range m.Rows {
				for _, st := range b.Stats {
					if st.Scenario == out[si].Scenario && st.Metric == m.Name && st.Target == r.Target {
						series = append(series, chartSeries{Label: r.Target, Values: values[st.Scenario+"\x00"+st.Target+"\x00"+st.Metric],
							Mid: st.Median.Value, Lo: st.Median.Lo, Hi: st.Median.Hi, HasInterval: true})
					}
				}
			}
			m.Chart = stripChart(series, m.Name)
		}
	}
	return out
}

func aggregateSections(aggs []Aggregate, scenarios, targets []string) []htmlSection {
	cell := map[string]Aggregate{}
	for _, a := range aggs {
		cell[a.Scenario+"\x00"+a.Target] = a
	}
	var out []htmlSection
	for _, s := range scenarios {
		sec := htmlSection{Scenario: s}
		names := map[string]bool{}
		for _, t := range targets {
			for n := range cell[s+"\x00"+t].Metrics {
				if BenchMetric(n) {
					names[n] = true
				}
			}
		}
		var sorted []string
		for n := range names {
			sorted = append(sorted, n)
		}
		sort.Strings(sorted)
		for _, n := range sorted {
			m := htmlMetric{Name: n, Note: metricNotes[n]}
			var series []chartSeries
			for _, t := range targets {
				a, ok := cell[s+"\x00"+t]
				sm, has := a.Metrics[n]
				if !ok || !has || sm.Count == 0 {
					continue
				}
				m.Rows = append(m.Rows, htmlRow{Target: t, N: sm.Count, P50: num(round1(sm.P50)), P95: num(round1(sm.P95)),
					Min: num(round1(sm.Min)), Max: num(round1(sm.Max)), Reference: true})
				series = append(series, chartSeries{Label: t, Values: a.Values[n], Mid: sm.P50, Lo: sm.Min, Hi: sm.Max, P95: sm.P95, Range: len(a.Values[n]) == 0})
			}
			m.Chart = stripChart(series, n)
			sec.Metrics = append(sec.Metrics, m)
		}
		if len(sec.Metrics) > 0 {
			out = append(out, sec)
		}
	}
	return out
}

// chartSeries is one target's row in a strip chart: every observation as
// a dot, the median (or p50) as a tick, and its interval (or the min–max
// range when only a summary is known) as a band.
type chartSeries struct {
	Label       string
	Values      []float64
	Mid, Lo, Hi float64
	P95         float64
	HasInterval bool
	Range       bool // only summary statistics: draw min–max and p50/p95
}

func stripChart(series []chartSeries, metric string) template.HTML {
	if len(series) == 0 {
		return ""
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, s := range series {
		for _, v := range append([]float64{s.Lo, s.Hi, s.Mid}, s.Values...) {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}
	// A minimum span keeps a 2 ms spread from filling the width and
	// looking like a large difference: at least 50 ms or 10% of the value.
	if minSpan := math.Max(50, 0.1*math.Abs(hi)); hi-lo < minSpan {
		mid := (hi + lo) / 2
		lo, hi = mid-minSpan/2, mid+minSpan/2
	}
	ticks := niceTicks(lo, hi, 5)
	lo, hi = math.Min(lo, ticks[0]), math.Max(hi, ticks[len(ticks)-1])

	const (
		labelW = 130
		plotW  = 720
		rowH   = 34
		top    = 8
		axisH  = 30
	)
	width := labelW + plotW + 16
	height := top + rowH*len(series) + axisH
	x := func(v float64) float64 { return labelW + (v-lo)/(hi-lo)*plotW }

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %d %d" role="img" aria-label="%s per target">`, width, height, html.EscapeString(metric))
	for _, t := range ticks {
		fmt.Fprintf(&b, `<line class="grid" x1="%.1f" y1="%d" x2="%.1f" y2="%d"/>`, x(t), top, x(t), top+rowH*len(series))
		fmt.Fprintf(&b, `<text class="tick" x="%.1f" y="%d" text-anchor="middle">%s</text>`, x(t), top+rowH*len(series)+16, num(t))
	}
	fmt.Fprintf(&b, `<text class="tick" x="%d" y="%d" text-anchor="end">ms</text>`, labelW+plotW, height-2)
	for i, s := range series {
		cy := float64(top + rowH*i + rowH/2)
		fmt.Fprintf(&b, `<text class="label" x="%d" y="%.1f" text-anchor="end" dominant-baseline="middle">%s</text>`, labelW-10, cy, html.EscapeString(s.Label))
		cls := fmt.Sprintf("s%d", i%6)
		fmt.Fprintf(&b, `<rect class="band %s" x="%.1f" y="%.1f" width="%.1f" height="12" rx="3"><title>%s</title></rect>`,
			cls, x(s.Lo), cy-6, math.Max(x(s.Hi)-x(s.Lo), 1.5), html.EscapeString(bandTitle(s)))
		for j, v := range s.Values {
			jit := float64((j*7)%9-4) * 1.2
			fmt.Fprintf(&b, `<circle class="dot %s" cx="%.1f" cy="%.1f" r="3"><title>%s ms</title></circle>`, cls, x(v), cy+jit, num(round1(v)))
		}
		fmt.Fprintf(&b, `<line class="mid" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f"/>`, x(s.Mid), cy-10, x(s.Mid), cy+10)
		if s.Range && s.P95 > 0 {
			fmt.Fprintf(&b, `<line class="p95" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f"><title>p95 %s ms</title></line>`, x(s.P95), cy-7, x(s.P95), cy+7, num(round1(s.P95)))
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func bandTitle(s chartSeries) string {
	if s.HasInterval {
		return fmt.Sprintf("median %s ms, 95%% interval %s – %s", num(round1(s.Mid)), num(round1(s.Lo)), num(round1(s.Hi)))
	}
	return fmt.Sprintf("p50 %s ms, range %s – %s", num(round1(s.Mid)), num(round1(s.Lo)), num(round1(s.Hi)))
}

// niceTicks returns about n round tick values covering [lo, hi].
func niceTicks(lo, hi float64, n int) []float64 {
	span := hi - lo
	raw := span / float64(n)
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step := mag
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if m*mag >= raw {
			step = m * mag
			break
		}
	}
	start := math.Floor(lo/step) * step
	var out []float64
	for v := start; v <= hi+step*0.5; v += step {
		out = append(out, math.Round(v*1000)/1000)
		if len(out) > 20 {
			break
		}
	}
	return out
}
