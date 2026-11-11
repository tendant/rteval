package bench

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/adapter/canonical"
	"github.com/tendant/rteval/core/benchmark"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/evaluator"
	"github.com/tendant/rteval/report"
	"github.com/tendant/rteval/runner/functional"
	"github.com/tendant/rteval/testtarget"
)

const scenarioDoc = `version: v1
name: quick-turn
requires:
  all: [audio.input, audio.output, agent.realtime]
steps:
  - send_audio:
      file: utterance.wav
      realtime: true
  - wait_for:
      event: agent.audio.started
      timeout: 5s
oracles:
  - latency:
      from: user.audio.ended
      to: agent.audio.started
      lt: 3000ms
      metric: response_latency_ms
`

func setup(t *testing.T, benchDoc string) *benchmark.Benchmark {
	t.Helper()
	return setupScenario(t, scenarioDoc, benchDoc)
}

func setupScenario(t *testing.T, scenarioDoc, benchDoc string) *benchmark.Benchmark {
	t.Helper()
	dir := t.TempDir()
	wav, err := os.ReadFile("../../fixtures/utterance-300ms.wav")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "utterance.wav"), wav, 0o644)
	os.WriteFile(filepath.Join(dir, "quick-turn.yaml"), []byte(scenarioDoc), 0o644)
	os.WriteFile(filepath.Join(dir, "b.yaml"), []byte(benchDoc), 0o644)
	bm, err := benchmark.Load(filepath.Join(dir, "b.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return bm
}

func runner(t *testing.T) *functional.Runner {
	ad := session.NewRegistry()
	ad.Register(canonical.Adapter{})
	return &functional.Runner{Adapters: ad, Oracles: evaluator.DefaultRegistry(), Opts: functional.Options{Settle: 500 * time.Millisecond}}
}

func mock(t *testing.T) string {
	cfg := testtarget.DefaultConfig()
	cfg.ResponseDuration = 300 * time.Millisecond
	srv := httptest.NewServer(testtarget.Handler(cfg, nil))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func stat(b *report.Bench, tgt, metric string) report.BenchStat {
	for _, s := range b.Stats {
		if s.Target == tgt && s.Metric == metric {
			return s
		}
	}
	return report.BenchStat{}
}

func cmp(b *report.Bench, tgt, metric string) string {
	for _, c := range b.Comparisons {
		if c.Target == tgt && c.Metric == metric {
			return c.Verdict
		}
	}
	return ""
}

// The bench must order targets correctly, attribute the difference to
// the right part of the turn, and call identical targets identical.
func TestBenchOrdersAndSplits(t *testing.T) {
	base := mock(t)
	bm := setup(t, "version: v1\nname: t\nscenarios: [quick-turn.yaml]\nrepeat: 5\nwarmup: 1\nseed: 3\nmeasure:\n  output_vad: 0.01\n")
	targets := []target.Config{
		{Name: "fast", Adapter: canonical.Name, Endpoint: base + "/"},
		{Name: "slow", Adapter: canonical.Name, Endpoint: base + "/?response_delay=400ms"},
		{Name: "same", Adapter: canonical.Name, Endpoint: base + "/", Config: map[string]string{"output_vad_threshold": "0.2"}},
	}
	dir := filepath.Join(t.TempDir(), "bench")
	b, err := Run(context.Background(), bm, targets, Options{Runner: runner(t), Dir: dir, Version: "test", Probe: true, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	report.WriteBench(&buf, b)
	t.Log("\n" + buf.String())

	if b.ExitCode != 0 || len(b.Settings.RunOrder) != 15 {
		t.Fatalf("exit %d, %d sessions; warnings %v", b.ExitCode, len(b.Settings.RunOrder), b.Warnings)
	}
	// Interleaved: every round of three holds each target once, and the
	// rounds are not all in the same order.
	orders := map[string]bool{}
	for i := 0; i < 15; i += 3 {
		round := strings.Join(b.Settings.RunOrder[i:i+3], ",")
		for _, n := range []string{"fast/", "slow/", "same/"} {
			if !strings.Contains(round, n) {
				t.Errorf("round %d lacks %s: %s", i/3, n, round)
			}
		}
		orders[round] = true
	}
	if len(orders) < 2 {
		t.Errorf("rounds never shuffled: %v", b.Settings.RunOrder)
	}
	// The benchmark's measure pins the target's own setting.
	for _, tg := range b.Targets {
		if tg.Measure["output_vad_threshold"] != "0.01" || tg.ConnectProbe == nil {
			t.Errorf("%s: measure %v probe %v", tg.Name, tg.Measure, tg.ConnectProbe)
		}
	}
	if len(b.Warnings) != 0 {
		t.Errorf("warnings: %v", b.Warnings)
	}

	if s := stat(b, "fast", "response_latency_ms"); s.N != 5 || s.Median.Lo > s.Median.Value || s.Median.Hi < s.Median.Value {
		t.Errorf("fast: %+v", s)
	}
	for metric, want := range map[string]string{
		"response_latency_ms":     report.Slower,
		report.MetricGeneration:   report.Slower,
		report.MetricEOTDetection: report.Indistinct,
	} {
		if got := cmp(b, "slow", metric); got != want {
			t.Errorf("slow %s: %q, want %q", metric, got, want)
		}
	}
	if got := cmp(b, "same", "response_latency_ms"); got != report.Indistinct {
		t.Errorf("same: %q", got)
	}
	// The slowdown is in generation, about the 250ms added.
	g := stat(b, "slow", report.MetricGeneration).Median.Value - stat(b, "fast", report.MetricGeneration).Median.Value
	if g < 200 || g > 320 {
		t.Errorf("generation difference %.0fms, want ~250", g)
	}

	// bench.json round-trips and compares against itself as unchanged.
	loaded, err := report.LoadBench(dir)
	if err != nil || loaded == nil || loaded.Benchmark.SHA256 != b.Benchmark.SHA256 {
		t.Fatalf("load: %v %v", loaded, err)
	}
	aggs, err := report.LoadAggregates(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := report.Compare(aggs, aggs, 0.1)
	if c.Regressed != 0 || len(report.BenchWarnings(loaded, loaded)) != 0 {
		t.Errorf("self-compare: %+v", c)
	}
	medianRows := 0
	for _, r := range c.Rows {
		if r.Stat == "median" {
			medianRows++
		}
	}
	if medianRows == 0 {
		t.Error("compare did not use raw values")
	}
}

func TestMeasureDifferenceIsWarned(t *testing.T) {
	base := mock(t)
	bm := setup(t, "version: v1\nname: t\nscenarios: [quick-turn.yaml]\nrepeat: 1\norder: sequential\n")
	targets := []target.Config{
		{Name: "a", Adapter: canonical.Name, Endpoint: base + "/"},
		{Name: "b", Adapter: canonical.Name, Endpoint: base + "/", Config: map[string]string{"output_vad_threshold": "0.01"}},
	}
	b, err := Run(context.Background(), bm, targets, Options{Runner: runner(t), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Warnings) != 1 || !strings.Contains(b.Warnings[0], "output_vad_threshold differs") {
		t.Errorf("%v", b.Warnings)
	}
	if strings.Join(b.Settings.RunOrder, ",") != "a/quick-turn,b/quick-turn" {
		t.Errorf("%v", b.Settings.RunOrder)
	}
	if got := cmp(b, "b", "response_latency_ms"); got != report.TooFewRuns {
		t.Errorf("%q", got)
	}
}

// A target that answers after the scenario stopped waiting is not
// dropped from the figures: each session counts as at least the time it
// watched, the figures say they are lower bounds, and the run stays
// valid (exit 0) because a slow target is a result, not a broken run.
func TestBenchCountsTimeouts(t *testing.T) {
	doc := strings.Replace(scenarioDoc, "timeout: 5s", "timeout: 1500ms", 1)
	bm := setupScenario(t, doc, "version: v1\nname: t\nscenarios: [quick-turn.yaml]\nrepeat: 3\nwarmup: 0\nseed: 3\n")
	base := mock(t)
	targets := []target.Config{
		{Name: "fast", Adapter: canonical.Name, Endpoint: base + "/"},
		{Name: "mute", Adapter: canonical.Name, Endpoint: base + "/?response_delay=3s"},
	}
	b, err := Run(context.Background(), bm, targets, Options{Runner: runner(t), Dir: filepath.Join(t.TempDir(), "bench"), Version: "test", Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	report.WriteBench(&buf, b)
	t.Log("\n" + buf.String())
	if b.ExitCode != 0 {
		t.Errorf("exit %d: %v", b.ExitCode, b.Warnings)
	}
	s := stat(b, "mute", "response_latency_ms")
	if s.N != 3 || s.Censored != 3 || !s.MedianAtLeast || s.Median.Value < 1500 {
		t.Errorf("mute: %+v", s)
	}
	if f := stat(b, "fast", "response_latency_ms"); f.N != 3 || f.Censored != 0 {
		t.Errorf("fast: %+v", f)
	}
	if !strings.Contains(strings.Join(b.Warnings, ";"), "3 session(s) never produced") {
		t.Errorf("warnings: %v", b.Warnings)
	}
}
