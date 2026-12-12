package report

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/tendant/rteval/core/result"
)

// gateBench is a one-target benchmark of basic-conversation: pass of runs
// sessions passed, with the given response latencies.
func gateBench(target string, pass, runs int, latencies ...float64) *Bench {
	b := &Bench{Targets: []BenchTarget{{Name: target, Adapter: "pipecat"}}}
	b.Benchmark.Name = "voice-agent-latency"
	b.Settings.Repeat, b.Settings.Seed, b.Settings.MinEffectMs = runs, 7, 20
	b.Aggregates = []Aggregate{{
		Scenario: "basic-conversation", Target: target, Runs: runs,
		Outcomes: map[result.Outcome]int{result.PASS: pass, result.FAIL: runs - pass},
		Values:   map[string][]float64{"response_latency_ms": latencies, "scheduler_lag_ms": latencies},
	}}
	if pass < runs {
		b.Aggregates[0].Reasons = []string{"response latency over budget"}
	}
	return b
}

func around(v float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = v + float64(i%5) - 2
	}
	return out
}

func TestGate(t *testing.T) {
	base := gateBench("my-agent", 10, 10, around(400, 10)...)
	cases := []struct {
		name      string
		base      *Bench
		cand      *Bench
		strict    bool
		blocked   bool
		latency   string
		passed    string
		regressed int
	}{
		{"same", base, gateBench("my-agent", 10, 10, around(401, 10)...), false, false, GateSame, GateSame, 0},
		// +30 ms is above the min effect but under 10% of 400 ms.
		{"under tolerance", base, gateBench("my-agent", 10, 10, around(430, 10)...), false, false, GateSame, GateSame, 0},
		{"slower", base, gateBench("my-agent", 10, 10, around(480, 10)...), false, true, GateRegressed, GateSame, 1},
		{"faster", base, gateBench("my-agent", 10, 10, around(300, 10)...), false, false, GateImproved, GateSame, 0},
		// 7/10 after 10/10 can be chance (p = 0.11); 4/10 cannot.
		{"a few more fails", base, gateBench("my-agent", 7, 10, around(400, 10)...), false, false, GateSame, GateSame, 0},
		{"many more fails", base, gateBench("my-agent", 4, 10, around(400, 10)...), false, true, GateSame, GateRegressed, 1},
		{"strict blocks any fail", base, gateBench("my-agent", 9, 10, around(400, 10)...), true, true, GateSame, GateSame, 0},
		{"one session each", gateBench("my-agent", 1, 1, 400), gateBench("my-agent", 1, 1, 900), false, false, GateTooFew, GateSame, 0},
		{"one session fails", gateBench("my-agent", 1, 1, 400), gateBench("my-agent", 0, 1, 400), false, true, GateTooFew, GateRegressed, 1},
		{"no baseline", nil, gateBench("my-agent", 5, 10, around(900, 10)...), false, false, GateNew, GateNew, 0},
		// A renamed target is compared with the baseline's only target.
		{"renamed", base, gateBench("other", 10, 10, around(480, 10)...), false, true, GateRegressed, GateSame, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := NewGate(c.base, c.cand, c.cand.Targets[0].Name, 0.10, c.strict)
			got := map[string]string{}
			for _, r := range g.Rows {
				got[r.Metric] = r.Verdict
			}
			if g.Blocked != c.blocked || got["response_latency_ms"] != c.latency || got["passed"] != c.passed || g.Regressed != c.regressed {
				t.Errorf("blocked %v (want %v), latency %s (want %s), passed %s (want %s), regressed %d (want %d); reasons %v",
					g.Blocked, c.blocked, got["response_latency_ms"], c.latency, got["passed"], c.passed, g.Regressed, c.regressed, g.Reasons)
			}
			if _, ok := got["scheduler_lag_ms"]; ok {
				t.Error("the generator's own pacing lag is not the agent's and must not be gated")
			}
		})
	}
}

func TestGateBlocksUntrustedMeasurement(t *testing.T) {
	cand := gateBench("my-agent", 10, 10, around(400, 10)...)
	cand.ExitCode = result.ExitError
	cand.Warnings = []string{"2 session(s) ended in ERROR"}
	g := NewGate(nil, cand, "my-agent", 0.1, false)
	if !g.Blocked || !strings.Contains(g.Reasons[0], "ERROR") {
		t.Errorf("blocked %v, reasons %v", g.Blocked, g.Reasons)
	}
}

func TestFisherLess(t *testing.T) {
	for _, c := range []struct {
		a, an, b, bn int
		want         float64
	}{
		{7, 10, 10, 10, 120.0 / 1140},
		{5, 10, 10, 10, 252.0 / 15504},
		{10, 10, 10, 10, 1},
	} {
		if got := fisherLess(c.a, c.an, c.b, c.bn); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("fisherLess(%d/%d vs %d/%d) = %v, want %v", c.a, c.an, c.b, c.bn, got, c.want)
		}
	}
}

func TestWriteGate(t *testing.T) {
	base := gateBench("my-agent", 10, 10, around(400, 10)...)
	g := NewGate(base, gateBench("my-agent", 4, 10, around(480, 10)...), "my-agent", 0.10, false)
	var text, md bytes.Buffer
	WriteGate(&text, g, false)
	WriteGate(&md, g, true)
	for _, want := range []string{"gate BLOCKED: my-agent", "2 regression(s)", "response latency", "slower", "fewer passed", "basic-conversation: 6 of 10 failed", "hint:"} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("text lacks %q:\n%s", want, text.String())
		}
	}
	for _, want := range []string{"### rteval gate blocked: my-agent", "| test | measure |", "**slower**", "**fewer passed**", "  - hint:"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown lacks %q:\n%s", want, md.String())
		}
	}
}

// A paired gate compares two targets of one benchmark: the pull request's
// agent against main's, measured taking turns.
func TestPairedGate(t *testing.T) {
	b := gateBench("my-agent-main", 10, 10, around(400, 10)...)
	pr := gateBench("my-agent", 10, 10, around(480, 10)...)
	b.Targets = append(b.Targets, pr.Targets...)
	b.Aggregates = append(b.Aggregates, pr.Aggregates...)
	g := NewPairedGate(b, "my-agent-main", "my-agent", 0.10, false)
	if !g.Blocked || g.Regressed != 1 || g.Against != "my-agent-main" || g.Reasons[0] != "1 regression(s) against my-agent-main" {
		t.Fatalf("blocked %v, regressed %d, against %q, reasons %v", g.Blocked, g.Regressed, g.Against, g.Reasons)
	}
	var md bytes.Buffer
	WriteGate(&md, g, true)
	for _, want := range []string{"compared with my-agent-main, measured in the same run", "| test | measure | my-agent-main | my-agent |"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown lacks %q:\n%s", want, md.String())
		}
	}
	if g := NewPairedGate(b, "my-agent", "my-agent", 0.10, false); g.Blocked {
		t.Errorf("an agent against itself blocked: %v", g.Reasons)
	}
}
