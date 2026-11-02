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
