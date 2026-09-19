package load

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/adapter/canonical"
	"github.com/tendant/rteval/core/loadprofile"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/evaluator"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/runner/functional"
	"github.com/tendant/rteval/testtarget"
)

func setup(t *testing.T, mockCfg testtarget.Config) (string, target.Config, *Runner) {
	t.Helper()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sc"), 0o755)
	os.MkdirAll(filepath.Join(dir, "fixtures"), 0o755)
	media.WriteWAVFile(filepath.Join(dir, "fixtures", "u.wav"), media.Default, media.Tone(media.Default, 300, 0.5, 300*time.Millisecond))
	os.WriteFile(filepath.Join(dir, "sc", "talk.yaml"), []byte(`
version: v1
name: talk
requires: {all: [audio.input, audio.output, agent.realtime]}
steps:
  - send_audio: {file: ../fixtures/u.wav, realtime: true}
  - wait_for: {event: agent.audio.started, timeout: 5s}
oracles:
  - latency: {from: user.audio.ended, to: agent.audio.started, lt: 2s, metric: response_latency_ms}
  - no_error
`), 0o644)
	os.WriteFile(filepath.Join(dir, "sc", "text.yaml"), []byte(`
version: v1
name: text
requires: {all: [text.input, audio.output]}
steps:
  - send_text: {text: hi}
  - wait_for: {event: agent.audio.started, timeout: 5s}
oracles: [no_error]
`), 0o644)
	srv := httptest.NewServer(testtarget.New(mockCfg))
	t.Cleanup(srv.Close)
	ad := session.NewRegistry()
	ad.Register(canonical.Adapter{})
	fr := &functional.Runner{Adapters: ad, Oracles: evaluator.DefaultRegistry(), Opts: functional.Options{Settle: 200 * time.Millisecond}}
	r := &Runner{Functional: fr, Opts: Options{RunsDir: filepath.Join(dir, "runs"), ProgressEvery: time.Second, Grace: 10 * time.Second, Progress: func(l string) { t.Log(l) }}}
	return dir, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: "ws" + strings.TrimPrefix(srv.URL, "http")}, r
}

func fastMock() testtarget.Config {
	c := testtarget.DefaultConfig()
	c.VADSilence = 100 * time.Millisecond
	c.ResponseDelay = 50 * time.Millisecond
	c.ResponseDuration = 300 * time.Millisecond
	return c
}

func TestLoadRun(t *testing.T) {
	dir, tgt, r := setup(t, fastMock())
	p, err := loadprofile.Parse([]byte(`
version: v1
name: smoke
users: 5
ramp_up: 1s
duration: 3s
scenarios: [sc]
mix: {talk: 70, text: 30}
think_time: 100ms
`))
	if err != nil {
		t.Fatal(err)
	}
	p.Path = filepath.Join(dir, "p.yaml")
	sum, err := r.Run(context.Background(), p, tgt)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Outcome != OutcomeValid {
		t.Fatalf("%s: %s", sum.Outcome, sum.Reason)
	}
	if sum.Sessions < 10 || sum.Outcomes[result.PASS] != sum.Sessions {
		t.Errorf("sessions=%d outcomes=%v", sum.Sessions, sum.Outcomes)
	}
	if sum.Generator.PeakActive < 3 || sum.Generator.PeakActive > 5 {
		t.Errorf("peak active %d", sum.Generator.PeakActive)
	}
	// The state model saw speech on both sides at some point.
	f, _ := os.ReadFile(filepath.Join(sum.RunDir, "timeseries.jsonl"))
	if !strings.Contains(string(f), `"user_speaking":`) || !strings.Contains(string(f), `"agent_speaking":`) {
		t.Error("time series lacks the state model")
	}
	sawUser, sawAgent := false, false
	for _, line := range strings.Split(string(f), "\n") {
		if strings.Contains(line, `"user_speaking":0`) == false && strings.Contains(line, `"user_speaking":`) {
			sawUser = true
		}
		if strings.Contains(line, `"agent_speaking":0`) == false && strings.Contains(line, `"agent_speaking":`) {
			sawAgent = true
		}
	}
	if !sawUser || !sawAgent {
		t.Errorf("state model never saw speech: user=%v agent=%v", sawUser, sawAgent)
	}
	names := map[string]bool{}
	for _, a := range sum.Aggregates {
		names[a.Scenario] = true
		if a.Scenario == "talk" && a.Metrics["response_latency_ms"].Count == 0 {
			t.Error("talk should carry latency metrics")
		}
	}
	if !names["talk"] || !names["text"] {
		t.Errorf("mix not honoured: %v", names)
	}
	// Passing sessions leave no artifacts; the run dir has its summary.
	entries, _ := os.ReadDir(filepath.Join(sum.RunDir, "sessions"))
	if len(entries) != 0 {
		t.Errorf("expected no kept artifacts, got %d", len(entries))
	}
	for _, f := range []string{"load.json", "timeseries.jsonl"} {
		if _, err := os.Stat(filepath.Join(sum.RunDir, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	if ExitCode(sum) != result.ExitOK {
		t.Error("exit code")
	}
}

func TestLoadKeepsFailedArtifactsAndFlagsInvalid(t *testing.T) {
	cfg := fastMock()
	cfg.ResponseDelay = 3 * time.Second // exceeds the scenario's 2s budget
	dir, tgt, r := setup(t, cfg)
	p, _ := loadprofile.Parse([]byte(`
version: v1
name: slow
users: 2
duration: 2s
scenarios: [sc]
mix: {talk: 1}
max_scheduler_lag_ms: 0.0001
`))
	p.Path = filepath.Join(dir, "p.yaml")
	sum, err := r.Run(context.Background(), p, tgt)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Outcomes[result.FAIL] == 0 || sum.FailureRate == 0 {
		t.Errorf("expected failures: %v", sum.Outcomes)
	}
	entries, _ := os.ReadDir(filepath.Join(sum.RunDir, "sessions"))
	if len(entries) != sum.Outcomes[result.FAIL] {
		t.Errorf("kept %d artifacts for %d failures", len(entries), sum.Outcomes[result.FAIL])
	}
	// An absurd lag threshold marks the run invalid regardless of results.
	if sum.Outcome != OutcomeInvalid || ExitCode(sum) != result.ExitError {
		t.Errorf("expected INVALID, got %s (%s)", sum.Outcome, sum.Reason)
	}
}
