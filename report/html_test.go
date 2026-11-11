package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tendant/rteval/core/benchmark"
	"github.com/tendant/rteval/core/metrics"
	"github.com/tendant/rteval/core/result"
)

func TestHTMLBench(t *testing.T) {
	b := &Bench{
		Benchmark: benchmark.Identity{Name: "lat", SHA256: "abcdef0123456789"},
		Settings:  BenchSettings{Repeat: 4, Order: "interleaved", Seed: 1, MinEffectMs: 20},
		Targets:   []BenchTarget{{Name: "a<b>", Adapter: "canonical", Measure: map[string]string{}}, {Name: "slow", Adapter: "canonical", Measure: map[string]string{}}},
		Aggregates: []Aggregate{
			{Scenario: "s", Target: "a<b>", Runs: 4, Outcome: result.PASS, Outcomes: map[result.Outcome]int{result.PASS: 4},
				Values: map[string][]float64{"response_latency_ms": {400, 401, 402, 403}}},
			{Scenario: "s", Target: "slow", Runs: 4, Outcome: result.FAIL, Outcomes: map[result.Outcome]int{result.PASS: 3, result.FAIL: 1},
				Reasons: []string{"1300ms is not < 1000ms"}, Values: map[string][]float64{"response_latency_ms": {650, 651, 652, 1300}}},
		},
	}
	b.Analyze()
	var buf bytes.Buffer
	if err := WriteHTML(&buf, HTMLInput{Bench: b, Source: "runs/bench-lat"}); err != nil {
		t.Fatal(err)
	}
	page := buf.String()
	for _, want := range []string{"<title>Benchmark lat</title>", "a&lt;b&gt;", "<svg", "verdict-slower", "3/4 PASS", "1300ms is not", "abcdef012345"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	for _, bad := range []string{"<script", "http://", "https://", "a<b>"} {
		if strings.Contains(page, bad) {
			t.Errorf("page contains %q", bad)
		}
	}
}

func TestHTMLAggregates(t *testing.T) {
	aggs := []Aggregate{{Scenario: "s", Target: "x", Runs: 3, Outcome: result.PASS, Outcomes: map[result.Outcome]int{result.PASS: 3},
		Metrics: metrics.Set{"response_latency_ms": metrics.Summarize([]float64{1000, 1100, 1300}), "usage_audio_seconds": metrics.Summarize([]float64{3})}}}
	var buf bytes.Buffer
	if err := WriteHTML(&buf, HTMLInput{Aggs: aggs, Source: "runs/matrix.json"}); err != nil {
		t.Fatal(err)
	}
	page := buf.String()
	if !strings.Contains(page, "response_latency_ms") || strings.Contains(page, "usage_audio_seconds") || !strings.Contains(page, "<svg") {
		t.Errorf("aggregate page:\n%s", page)
	}
}

func TestNiceTicks(t *testing.T) {
	ts := niceTicks(412, 664, 5)
	if ts[0] > 412 || ts[len(ts)-1] < 664 || len(ts) < 3 || len(ts) > 8 {
		t.Errorf("%v", ts)
	}
}

// Censored values count in n and mark the figures they can bias as lower
// bounds: the median only when a bound falls at or below it.
func TestBenchCensored(t *testing.T) {
	b := &Bench{
		Settings: BenchSettings{Repeat: 5, Seed: 1, MinEffectMs: 20},
		Targets:  []BenchTarget{{Name: "a", Measure: map[string]string{}}, {Name: "b", Measure: map[string]string{}}},
		Aggregates: []Aggregate{
			{Scenario: "s", Target: "a", Runs: 5, Values: map[string][]float64{"response_latency_ms": {100, 110, 120, 130, 6000}},
				Censored: map[string][]float64{"response_latency_ms": {6000}}},
			{Scenario: "s", Target: "b", Runs: 5, Values: map[string][]float64{"response_latency_ms": {100, 110, 120, 115, 105}},
				Censored: map[string][]float64{"response_latency_ms": {115, 105}}},
		},
	}
	b.Analyze()
	a, bb := b.Stats[0], b.Stats[1]
	if a.N != 5 || a.Censored != 1 || a.MedianAtLeast || a.Median.Value != 120 {
		t.Errorf("a: %+v", a)
	}
	if bb.Censored != 2 || !bb.MedianAtLeast {
		t.Errorf("b: %+v", bb)
	}
	var buf bytes.Buffer
	WriteBench(&buf, b)
	if s := buf.String(); !strings.Contains(s, "5*") || !strings.Contains(s, ">=110") || !strings.Contains(s, ">=6000") {
		t.Errorf("text:\n%s", s)
	}
	buf.Reset()
	if err := WriteHTML(&buf, HTMLInput{Bench: b}); err != nil {
		t.Fatal(err)
	}
	if s := buf.String(); !strings.Contains(s, "(1 ≥)") || !strings.Contains(s, "≥ 110") {
		t.Errorf("html lacks lower-bound marks")
	}
	if w := BenchWarnings(b, &Bench{}); len(w) == 0 || !strings.Contains(strings.Join(w, ";"), "baseline has 3 value(s)") {
		t.Errorf("compare warnings: %v", w)
	}
}
