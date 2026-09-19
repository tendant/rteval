package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tendant/rteval/core/metrics"
	"github.com/tendant/rteval/core/result"
)

func res(sc, tgt string, out result.Outcome, latency float64, usage float64) result.ScenarioResult {
	r := result.ScenarioResult{Scenario: sc, Target: tgt, Outcome: out, RunDir: "runs/x"}
	if latency > 0 {
		r.Oracles = []result.OracleResult{{Measured: map[string]any{"metric": "barge_in_latency_ms", "value_ms": latency}}}
	}
	if usage > 0 {
		r.Metrics = metrics.Set{"usage_audio_seconds": metrics.Summarize([]float64{usage})}
	}
	if out == result.FAIL {
		r.Reason = "too slow"
	}
	return r
}

func TestBuildAndRender(t *testing.T) {
	results := []result.ScenarioResult{
		res("barge-in", "mock", result.PASS, 80, 0),
		res("barge-in", "mock", result.PASS, 82, 0),
		res("barge-in", "live", result.FAIL, 2544, 9),
		res("barge-in", "live", result.PASS, 255, 5),
		res("conversation", "live", result.SKIP, 0, 0),
	}
	aggs := Build(results)
	if len(aggs) != 3 {
		t.Fatalf("%d aggregates", len(aggs))
	}
	mock := aggs[0]
	if mock.Runs != 2 || mock.Outcome != result.PASS || mock.Metrics["barge_in_latency_ms"].Max != 82 {
		t.Errorf("%+v", mock)
	}
	live := aggs[1]
	if live.Outcome != result.FAIL || live.Outcomes[result.PASS] != 1 || live.Metrics["usage_audio_seconds"].Sum != 14 || len(live.Reasons) != 1 {
		t.Errorf("%+v", live)
	}
	if aggs[2].Outcome != result.SKIP {
		t.Errorf("%+v", aggs[2])
	}
	if ExitCode(aggs) != result.ExitFail {
		t.Error("exit code")
	}

	var buf bytes.Buffer
	WriteRepeats(&buf, aggs)
	out := buf.String()
	for _, want := range []string{"barge-in -> mock  x2: 2 PASS", "p50 80", "max 82", "barge-in -> live  x2: 1 PASS, 1 FAIL", "total 14 s over 2 run(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("repeats output missing %q:\n%s", want, out)
		}
	}

	buf.Reset()
	WriteMatrix(&buf, aggs)
	out = buf.String()
	for _, want := range []string{"outcome", "PASS 2/2", "FAIL 1/2", "barge_in_latency_ms (p50/p95)", "255/2544", "usage_audio_seconds (total)", "SKIP"} {
		if !strings.Contains(out, want) {
			t.Errorf("matrix output missing %q:\n%s", want, out)
		}
	}
	dir := t.TempDir()
	if err := WriteJSON(dir+"/summary.json", aggs); err != nil {
		t.Fatal(err)
	}
}
