package report

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tendant/rteval/core/metrics"
	"github.com/tendant/rteval/core/result"
)

func agg(sc, tg string, out result.Outcome, m map[string][]float64) Aggregate {
	a := Aggregate{Scenario: sc, Target: tg, Outcome: out, Runs: 1, Outcomes: map[result.Outcome]int{out: 1}, Metrics: metrics.Set{}}
	for k, v := range m {
		a.Metrics[k] = metrics.Summarize(v)
	}
	return a
}

func TestCompare(t *testing.T) {
	base := []Aggregate{
		agg("barge-in", "live", result.PASS, map[string][]float64{"barge_in_latency_ms": {200, 250}, "usage_audio_seconds": {5}}),
		agg("asr", "x", result.PASS, map[string][]float64{"wer": {0.1}}),
		agg("gone", "x", result.PASS, nil),
	}
	cand := []Aggregate{
		agg("barge-in", "live", result.FAIL, map[string][]float64{"barge_in_latency_ms": {300, 400}, "usage_audio_seconds": {5}}),
		agg("asr", "x", result.PASS, map[string][]float64{"wer": {0.05}}),
		agg("new", "x", result.PASS, nil),
	}
	c := Compare(base, cand, 0.1)
	if c.Regressed != 2 || c.Improved != 1 { // outcome + latency regressed; wer improved
		t.Errorf("regressed=%d improved=%d rows=%+v", c.Regressed, c.Improved, c.Rows)
	}
	if len(c.OnlyInBase) != 1 || len(c.OnlyInCand) != 1 {
		t.Errorf("%v %v", c.OnlyInBase, c.OnlyInCand)
	}
	var buf bytes.Buffer
	WriteComparison(&buf, c)
	out := buf.String()
	for _, want := range []string{"REGRESSED", "improved", "+60.0%", "only in baseline", "only in candidate", "2 regressed, 1 improved"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestLoadAggregates(t *testing.T) {
	dir := t.TempDir()
	// A directory of run dirs with result.json.
	for i, out := range []result.Outcome{result.PASS, result.FAIL} {
		d := filepath.Join(dir, "runs", "r"+string(rune('a'+i)))
		os.MkdirAll(d, 0o755)
		r := result.ScenarioResult{Scenario: "s", Target: "t", Outcome: out,
			Oracles: []result.OracleResult{{Measured: map[string]any{"metric": "m_ms", "value_ms": float64(10 * (i + 1))}}}}
		b, _ := jsonMarshal(r)
		os.WriteFile(filepath.Join(d, "result.json"), b, 0o644)
	}
	aggs, err := LoadAggregates(filepath.Join(dir, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(aggs) != 1 || aggs[0].Runs != 2 || aggs[0].Outcome != result.FAIL || aggs[0].Metrics["m_ms"].Max != 20 {
		t.Errorf("%+v", aggs)
	}
	// A summary JSON.
	if err := WriteJSON(filepath.Join(dir, "summary.json"), aggs); err != nil {
		t.Fatal(err)
	}
	aggs2, err := LoadAggregates(filepath.Join(dir, "summary.json"))
	if err != nil || len(aggs2) != 1 {
		t.Errorf("%v %+v", err, aggs2)
	}
	if _, err := LoadAggregates(filepath.Join(dir, "nope")); err == nil {
		t.Error("missing path should fail")
	}
}

func TestCompareJudges(t *testing.T) {
	b := agg("dialog", "x", result.PASS, map[string][]float64{"judge_switched": {1, 1, 1, 1}})
	b.Judges = map[string]string{"judge(switched)": "judge-a gpt-4o-mini abc123"}
	c := agg("dialog", "x", result.PASS, map[string][]float64{"judge_switched": {1, 0, 1, 0}})
	c.Judges = map[string]string{"judge(switched)": "judge-a gpt-4o-mini def456"}
	cmp := Compare([]Aggregate{b}, []Aggregate{c}, 0.1)
	if cmp.Regressed != 1 || len(cmp.Warnings) != 1 || !strings.Contains(cmp.Warnings[0], "different judge") {
		t.Fatalf("regressed=%d warnings=%v rows=%+v", cmp.Regressed, cmp.Warnings, cmp.Rows)
	}
	var buf bytes.Buffer
	WriteComparison(&buf, cmp)
	for _, want := range []string{"pass rate 1", "pass rate 0.5", "-50.0%", "warning:"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("missing %q in:\n%s", want, buf.String())
		}
	}
}
