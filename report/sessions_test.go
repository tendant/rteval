package report

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/timeline"
)

// writeRun writes a minimal run directory: result.json and timeline.jsonl.
func writeRun(t *testing.T, dir string, r result.ScenarioResult, recs []timeline.Record) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r)
	if err := os.WriteFile(filepath.Join(dir, "result.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	var tl bytes.Buffer
	w := timeline.NewWriter(&tl)
	for _, rec := range recs {
		w.Write(rec)
	}
	if err := w.Err(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "timeline.jsonl"), tl.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func evAt(name string, ms int64) timeline.Record {
	return timeline.Record{Kind: timeline.KindEvent, Name: name, TNs: ms * 1e6}
}

// The report shows each check's pass count per target and a timeline per
// session, finding run directories next to an archived benchmark.
func TestHTMLSessions(t *testing.T) {
	const cutIn = "count(agent.audio.started between user.audio.started and user.audio.ended == 0)"
	archive := t.TempDir()
	recs := []timeline.Record{
		evAt(timeline.UserAudioStarted, 1000), evAt(timeline.VADSpeechStarted, 1300), evAt(timeline.VADSpeechEnded, 2900),
		evAt(timeline.VADEOT, 2900), evAt(timeline.AgentResponseStarted, 2910), evAt(timeline.AgentResponseCancelled, 3700),
		evAt(timeline.UserAudioEnded, 4700), evAt(timeline.AgentAudioStarted, 6000), evAt(timeline.AgentAudioStopped, 13000),
	}
	writeRun(t, filepath.Join(archive, "run-a"), result.ScenarioResult{Scenario: "pause-in-turn", Target: "zoom", Outcome: result.PASS,
		Oracles: []result.OracleResult{{Name: cutIn, Outcome: result.PASS}, {Name: "no_error", Outcome: result.PASS}}}, recs)
	writeRun(t, filepath.Join(archive, "run-b"), result.ScenarioResult{Scenario: "pause-in-turn", Target: "zoom", Outcome: result.FAIL,
		Oracles: []result.OracleResult{{Name: cutIn, Outcome: result.FAIL, Reason: "occurred 1 time(s)"}, {Name: "no_error", Outcome: result.PASS}}}, recs)
	aggs := []Aggregate{{Scenario: "pause-in-turn", Target: "zoom", Runs: 2, Outcome: result.FAIL,
		Outcomes: map[result.Outcome]int{result.PASS: 1, result.FAIL: 1},
		RunDirs:  []string{"runs/bench-x/run-a", "runs/bench-x/run-b", "runs/bench-x/gone"}}}

	sessions := LoadSessions(filepath.Join(archive, "bench.json"), aggs)
	if len(sessions) != 2 {
		t.Fatalf("loaded %d sessions, want 2 (the missing one skipped)", len(sessions))
	}
	var buf bytes.Buffer
	if err := WriteHTML(&buf, HTMLInput{Aggs: aggs, Sessions: sessions, Source: "x"}); err != nil {
		t.Fatal(err)
	}
	page := buf.String()
	for _, want := range []string{"1/2 pass", "zoom: occurred 1 time(s)", "zoom (2 sessions)", "user audio sent",
		"target hears speech", "agent audio heard", `class="eot"`, "reply cancelled at 3.70 s"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(page, "<script") {
		t.Error("page has a script")
	}
}
