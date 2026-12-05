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
	// A run that broke: an ERROR measures nothing about the target.
	writeRun(t, filepath.Join(archive, "run-c"), result.ScenarioResult{Scenario: "pause-in-turn", Target: "zoom", Outcome: result.ERROR,
		Reason: "open session: 401"}, nil)
	run := `{"scenario":{"behavior":"Waits through a pause","description":"The user pauses mid-sentence.","oracles":[{"kind":"count","params":{"label":"Agent waited for the user to finish"}},{"kind":"no_error"}]}}`
	for _, d := range []string{"run-a", "run-b"} {
		if err := os.WriteFile(filepath.Join(archive, d, "run.json"), []byte(run), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	aggs := []Aggregate{{Scenario: "pause-in-turn", Target: "zoom", Runs: 3, Outcome: result.ERROR,
		Outcomes: map[result.Outcome]int{result.PASS: 1, result.FAIL: 1, result.ERROR: 1},
		RunDirs:  []string{"runs/bench-x/run-a", "runs/bench-x/run-b", "runs/bench-x/run-c", "runs/bench-x/gone"}}}

	sessions := LoadSessions(filepath.Join(archive, "bench.json"), aggs)
	if len(sessions) != 3 {
		t.Fatalf("loaded %d sessions, want 3 (the missing one skipped)", len(sessions))
	}
	var buf bytes.Buffer
	if err := WriteHTML(&buf, HTMLInput{Aggs: aggs, Sessions: sessions, Source: "x"}); err != nil {
		t.Fatal(err)
	}
	page := buf.String()
	for _, want := range []string{
		// Scorecard: the behaviour, 1 of 2 measured sessions, the ERROR
		// left out and listed under run health.
		"<h2>Scorecard</h2>", "Waits through a pause", "1/2", "1 not measured", "<h2>Run health</h2>", "open session: 401",
		// Scenario text and the check's expectation in plain words.
		"The user pauses mid-sentence.", "Agent waited for the user to finish",
		"showed the behaviour", "did not", "not measured", "<b>Expected:</b> Agent waited for the user to finish. <b>Got:</b> occurred 1 time(s)",
		"zoom: occurred 1 time(s)", "zoom (3 sessions)", "user audio sent",
		"target hears speech", "agent audio heard", `class="eot"`, "reply cancelled at 2.70 s"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	for _, bad := range []string{"<script", "FAIL", "<h2>Outcomes</h2>", "<h2>Failures</h2>"} {
		if strings.Contains(page, bad) {
			t.Errorf("page contains %q", bad)
		}
	}
}
