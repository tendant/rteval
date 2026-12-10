package functional

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/adapter/canonical"
	"github.com/tendant/rteval/artifact"
	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/evaluator"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/testtarget"
)

const bargeIn = `
version: v1
name: barge-in-basic
requires:
  all: [audio.input, audio.output, agent.realtime, agent.interruption]
steps:
  - send_audio: {file: fixtures/utt1.wav, realtime: true}
  - wait_for: {event: agent.audio.started, timeout: 2s}
  - sleep: 300ms
  - send_audio: {file: fixtures/utt2.wav, realtime: true}
oracles:
  - latency:
      from: user.audio.started
      to: agent.audio.stopped
      lt: 300ms
      occurrence: latest
      metric: barge_in_latency_ms
  - event_order: {events: [vad.eot, agent.audio.started, agent.response.cancelled]}
  - count: {event: agent.response.cancelled, eq: 1}
  - no_error
`

func fixtures(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "fixtures"), 0o755)
	for name, d := range map[string]time.Duration{"utt1.wav": 400 * time.Millisecond, "utt2.wav": 300 * time.Millisecond} {
		if err := media.WriteWAVFile(filepath.Join(dir, "fixtures", name), media.Default, media.Tone(media.Default, 300, 0.5, d)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "barge-in.yaml"), []byte(bargeIn), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func mock(t *testing.T, cfg testtarget.Config) string {
	t.Helper()
	srv := httptest.NewServer(testtarget.New(cfg))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func fastMock() testtarget.Config {
	c := testtarget.DefaultConfig()
	c.VADSilence = 150 * time.Millisecond
	c.ResponseDelay = 100 * time.Millisecond
	c.StopLatency = 60 * time.Millisecond
	return c
}

func newRunner(t *testing.T, dir string) *Runner {
	t.Helper()
	ad := session.NewRegistry()
	ad.Register(canonical.Adapter{})
	return &Runner{Adapters: ad, Oracles: evaluator.DefaultRegistry(), Opts: Options{RunsDir: filepath.Join(dir, "runs"), Logf: t.Logf}}
}

func TestBargeInPass(t *testing.T) {
	dir := fixtures(t)
	sc, err := scenario.Load(filepath.Join(dir, "barge-in.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	r := newRunner(t, dir)
	res, err := r.Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: mock(t, fastMock())})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.PASS {
		t.Fatalf("outcome %s: %s\n%+v", res.Outcome, res.Reason, res.Oracles)
	}
	for _, o := range res.Oracles {
		t.Logf("  %-70s %s %v", o.Name, o.Outcome, o.Measured)
	}

	// Artifact is complete and replayable.
	d, recs, err := artifact.Open(res.RunDir)
	if err != nil {
		t.Fatal(err)
	}
	if d.Run.Outcome != result.PASS || d.Run.SessionID == "" || d.Run.Scenario.Name != "barge-in-basic" {
		t.Errorf("run.json %+v", d.Run)
	}
	for _, f := range []string{"result.json", "metrics.json", "media/input-1.wav", "media/input-2.wav", "media/output.wav"} {
		if _, err := os.Stat(filepath.Join(res.RunDir, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	_, out, err := media.ReadWAVFile(filepath.Join(res.RunDir, "media/output.wav"))
	if err != nil || len(out) == 0 {
		t.Errorf("output.wav: %v len=%d", err, len(out))
	}

	// Client-observed events are present and ordered; scheduler lag sampled.
	for _, name := range []string{timeline.SessionCreated, timeline.SessionConnected, timeline.UserAudioStarted, timeline.UserAudioEnded,
		timeline.AgentAudioStarted, timeline.AgentAudioStopped, timeline.SessionClosed} {
		if len(timeline.Events(recs, name)) == 0 {
			t.Errorf("no %s in timeline", name)
		}
	}
	if n := len(timeline.Events(recs, timeline.UserAudioStarted)); n != 2 {
		t.Errorf("user.audio.started x%d", n)
	}
	lag := timeline.Samples(recs, "scheduler_lag_ms")
	if len(lag) != 20+15 { // 400ms + 300ms at 20ms frames
		t.Errorf("scheduler_lag samples %d", len(lag))
	}
	for _, s := range lag {
		if *s.Value > 50 {
			t.Errorf("scheduler lag %.1fms is suspicious", *s.Value)
		}
	}
	// Re-evaluating the artifact yields the same verdict (replay).
	oracles, _ := r.Oracles.Build(d.Run.Scenario)
	for i, o := range oracles {
		if got := o.Evaluate(oracle.Input{Records: recs, MediaDir: filepath.Join(res.RunDir, "media")}).Outcome; got != res.Oracles[i].Outcome {
			t.Errorf("replay %s: %s vs %s", o.Name(), got, res.Oracles[i].Outcome)
		}
	}
}

func TestSlowStopFails(t *testing.T) {
	dir := fixtures(t)
	sc, _ := scenario.Load(filepath.Join(dir, "barge-in.yaml"))
	cfg := fastMock()
	cfg.StopLatency = 500 * time.Millisecond
	res, err := newRunner(t, dir).Run(context.Background(), sc, target.Config{Name: "slow", Adapter: canonical.Name, Endpoint: mock(t, cfg)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.FAIL {
		t.Fatalf("outcome %s %+v", res.Outcome, res.Oracles)
	}
	lat := res.Oracles[0]
	if lat.Outcome != result.FAIL || !strings.Contains(lat.Reason, "the limit is under 300 ms") {
		t.Errorf("latency oracle %+v", lat)
	}
	// The utterance's own EOT (300ms audio + 150ms silence) cancels the
	// response before the 500ms stop timer, so the measured value lands
	// around 400-450ms: still a clear regression against the 300ms budget.
	if v, _ := lat.Measured["value_ms"].(float64); v < 350 || v > 600 {
		t.Errorf("measured %.0fms, expected roughly 400-450", v)
	}
	// The other oracles still pass: only the latency regressed.
	for _, o := range res.Oracles[1:] {
		if o.Outcome != result.PASS {
			t.Errorf("%s: %s %s", o.Name, o.Outcome, o.Reason)
		}
	}
}

func TestWaitForTimeoutIsFail(t *testing.T) {
	dir := fixtures(t)
	sc, _ := scenario.Parse([]byte(`
version: v1
name: never-responds
steps:
  - send_text: {text: hi}
  - wait_for: {event: tool.requested, timeout: 200ms}
oracles: [no_error]
`))
	sc.Path = filepath.Join(dir, "x.yaml")
	res, err := newRunner(t, dir).Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: mock(t, fastMock())})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.FAIL || !strings.Contains(res.Reason, "timeout") {
		t.Errorf("%s %q", res.Outcome, res.Reason)
	}
}

func TestSkipAndError(t *testing.T) {
	dir := fixtures(t)
	r := newRunner(t, dir)
	sc, _ := scenario.Parse([]byte("version: v1\nname: translate\nrequires: {all: [translation.text]}\nsteps:\n  - sleep: 1ms\n"))
	res, err := r.Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: "ws://unused"})
	if err != nil || res.Outcome != result.SKIP || !strings.Contains(res.Reason, "translation.text") {
		t.Errorf("skip: %v %+v", err, res)
	}

	sc2, _ := scenario.Parse([]byte("version: v1\nname: x\nsteps:\n  - sleep: 1ms\n"))
	res, err = r.Run(context.Background(), sc2, target.Config{Name: "down", Adapter: canonical.Name, Endpoint: "ws://127.0.0.1:1"})
	if err == nil || res.Outcome != result.ERROR {
		t.Errorf("unreachable: %v %+v", err, res)
	}
	if _, statErr := os.Stat(filepath.Join(res.RunDir, "timeline.jsonl")); statErr != nil {
		t.Error("ERROR runs should still leave an artifact")
	}

	res, err = r.Run(context.Background(), sc2, target.Config{Name: "bad", Adapter: "nope"})
	if err == nil || res.Outcome != result.ERROR {
		t.Errorf("unknown adapter: %v %+v", err, res)
	}
	if res.RunDir != "" {
		t.Error("no artifact expected before adapter resolution")
	}

	sc3, _ := scenario.Parse([]byte("version: v1\nname: x\nsteps:\n  - sleep: 1ms\noracles:\n  - magic\n"))
	res, err = r.Run(context.Background(), sc3, target.Config{Name: "mock", Adapter: canonical.Name})
	if err == nil || res.Outcome != result.ERROR || !strings.Contains(err.Error(), "unknown oracle") {
		t.Errorf("bad oracle: %v %+v", err, res)
	}
}

func TestMetrics(t *testing.T) {
	v := 7.5
	recs := []timeline.Record{
		{Kind: timeline.KindSample, Name: "usage_audio_seconds", Value: new(float64)},
		{Kind: timeline.KindSample, Name: "usage_audio_seconds", Value: &v},
		{Kind: timeline.KindSample, Name: "scheduler_lag_ms", Value: &v},
		{Kind: timeline.KindSample, Name: "scheduler_lag_ms", Value: new(float64)},
	}
	m := Metrics([]result.OracleResult{{Measured: map[string]any{"metric": "a", "value_ms": 10.0}}, {Measured: map[string]any{"metric": "a", "values_ms": []float64{20, 30}}}, {Measured: nil}}, recs)
	if m["a"].Count != 3 || m["a"].Max != 30 {
		t.Errorf("%+v", m)
	}
	if m["usage_audio_seconds"].Count != 1 || m["usage_audio_seconds"].Max != 7.5 {
		t.Errorf("usage should be the last cumulative value: %+v", m["usage_audio_seconds"])
	}
	if m["scheduler_lag_ms"].Count != 2 {
		t.Errorf("lag: %+v", m["scheduler_lag_ms"])
	}
}

func TestWaitForCursorSemantics(t *testing.T) {
	// Two consecutive wait_for on the same event must match successive
	// occurrences, and a wait_for after an action must see events the action
	// produced synchronously.
	dir := fixtures(t)
	sc, _ := scenario.Parse([]byte(`
version: v1
name: cursor
steps:
  - send_text: {text: one}
  - wait_for: {event: agent.audio.started, timeout: 3s}
  - wait_for: {event: agent.audio.stopped, timeout: 10s}
  - send_text: {text: two}
  - wait_for: {event: agent.audio.started, timeout: 3s}
oracles:
  - count: {event: agent.audio.started, eq: 2}
`))
	sc.Path = filepath.Join(dir, "x.yaml")
	cfg := fastMock()
	cfg.ResponseDuration = 300 * time.Millisecond
	// No quiet on the step: the target's turn_quiet applies.
	res, err := newRunner(t, dir).Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: mock(t, cfg),
		Config: map[string]string{"turn_quiet": "300ms"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.PASS {
		t.Fatalf("%s: %s %+v", res.Outcome, res.Reason, res.Oracles)
	}
}

func TestWaitForAbortsOnFatalError(t *testing.T) {
	// The mock errors 300ms in; wait_for must not sit out its 10s timeout.
	dir := fixtures(t)
	sc, _ := scenario.Parse([]byte(`
version: v1
name: fatal
steps:
  - send_text: {text: hi}
  - wait_for: {event: tool.requested, timeout: 10s}
oracles: [no_error]
`))
	sc.Path = filepath.Join(dir, "x.yaml")
	cfg := fastMock()
	cfg.ErrorAfter = 300 * time.Millisecond
	start := time.Now()
	res, err := newRunner(t, dir).Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: mock(t, cfg)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.FAIL || !strings.Contains(res.Reason, "fatal error") {
		t.Errorf("%s %q", res.Outcome, res.Reason)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %v; should abort promptly", d)
	}
}

func TestInjectedLatencyShowsInMeasurements(t *testing.T) {
	// The mock answers ~150ms after EOT; with 200ms one-way latency the
	// client-observed response latency grows by roughly one round trip.
	dir := fixtures(t)
	sc, _ := scenario.Parse([]byte(`
version: v1
name: latency
steps:
  - send_audio: {file: fixtures/utt1.wav, realtime: true}
  - wait_for: {event: agent.audio.started, timeout: 5s}
oracles:
  - latency: {from: user.audio.ended, to: agent.audio.started, lt: 5s, metric: response_latency_ms}
faults:
  - network: {latency: 200ms}
`))
	sc.Path = filepath.Join(dir, "x.yaml")
	url := mock(t, fastMock())
	r := newRunner(t, dir)
	res, err := r.Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: url})
	if err != nil {
		t.Fatal(err)
	}
	withFault := res.Oracles[0].Measured["value_ms"].(float64)

	sc.Faults = nil
	res2, _ := r.Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: url})
	baseline := res2.Oracles[0].Measured["value_ms"].(float64)
	if delta := withFault - baseline; delta < 300 || delta > 600 {
		t.Errorf("latency delta %.0fms (with %.0f, without %.0f); expected ~400ms round trip", delta, withFault, baseline)
	}
	recs, _ := os.ReadFile(filepath.Join(res.RunDir, "timeline.jsonl"))
	if !strings.Contains(string(recs), `"faults":"network(latency=200ms)"`) {
		t.Error("session.created should carry the fault description")
	}
	if lag := res.Metrics["scheduler_lag_ms"]; lag.P95 > 20 {
		t.Errorf("injected latency inflated scheduler lag to p95 %.1fms; it must not stall the sender", lag.P95)
	}
}

func TestClientDisconnectFailsPromptly(t *testing.T) {
	dir := fixtures(t)
	sc, _ := scenario.Parse([]byte(`
version: v1
name: vanish
steps:
  - send_audio: {file: fixtures/utt1.wav, realtime: true}
  - wait_for: {event: agent.audio.started, timeout: 5s}
  - wait_quiet: {duration: 500ms, timeout: 20s}
oracles: [no_error]
faults:
  - client: {disconnect_after: 700ms}
`))
	sc.Path = filepath.Join(dir, "x.yaml")
	start := time.Now()
	res, err := newRunner(t, dir).Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: mock(t, fastMock())})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.FAIL {
		t.Errorf("expected FAIL, got %s: %s", res.Outcome, res.Reason)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v; a vanished connection must fail fast, not wait out timeouts", d)
	}
}

func TestConverseUnmatchedTurnIsFail(t *testing.T) {
	dir := fixtures(t)
	sc, err := scenario.Parse([]byte(`
version: v1
name: unexpected-agent
user:
  replies:
    - id: confirm
      when: {agent_says: ["shall i"]}
      say: {text: "yes"}
steps:
  - send_text: {text: hi}
  - converse: {quiet: 300ms, timeout: 10s}
oracles: [no_error]
`))
	if err != nil {
		t.Fatal(err)
	}
	sc.Path = filepath.Join(dir, "x.yaml")
	cfg := fastMock()
	cfg.ResponseDuration = 300 * time.Millisecond
	res, err := newRunner(t, dir).Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: mock(t, cfg)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.FAIL || !strings.Contains(res.Reason, `no reply matches the agent's turn "(response)"`) {
		t.Errorf("%s %q", res.Outcome, res.Reason)
	}
}

func TestConverseEndsOnEndReply(t *testing.T) {
	dir := fixtures(t)
	sc, err := scenario.Parse([]byte(`
version: v1
name: chat
user:
  replies:
    - id: again
      when: {agent_says: ["(response)"]}
      say: {text: "tell me more"}
      max: 2
    - id: bye
      end: true
steps:
  - send_text: {text: hi}
  - converse: {timeout: 20s}
oracles:
  - count: {event: user.reply, eq: 2, attrs: {id: again}}
  - count: {event: user.reply, eq: 1, attrs: {id: bye, turn: 3}}
  - count: {event: user.text.sent, eq: 3}
`))
	if err != nil {
		t.Fatal(err)
	}
	sc.Path = filepath.Join(dir, "x.yaml")
	cfg := fastMock()
	cfg.ResponseDuration = 300 * time.Millisecond
	// No quiet on the step: the target's turn_quiet applies.
	res, err := newRunner(t, dir).Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: mock(t, cfg),
		Config: map[string]string{"turn_quiet": "300ms"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.PASS {
		for _, o := range res.Oracles {
			t.Logf("%s %s %s", o.Outcome, o.Name, o.Reason)
		}
		t.Errorf("%s %q", res.Outcome, res.Reason)
	}
}

func TestAgentTextJoinsFragments(t *testing.T) {
	rec := timeline.NewRecorder(time.Now())
	for _, p := range []struct {
		text  string
		final bool
	}{{"Shall I", true}, {"book San Fran", false}, {"cisco at ", false}, {"4 pm?", false}} {
		rec.Event(timeline.AgentText, timeline.WithAttr("text", p.text), timeline.WithAttr("final", p.final))
	}
	e := &executor{rec: rec}
	if got := e.agentText(0); got != "Shall I book San Francisco at 4 pm?" {
		t.Errorf("got %q", got)
	}
}

func TestBadTurnQuietIsError(t *testing.T) {
	dir := fixtures(t)
	sc, _ := scenario.Parse([]byte("version: v1\nname: x\nsteps:\n  - send_text: {text: hi}\n"))
	sc.Path = filepath.Join(dir, "x.yaml")
	res, _ := newRunner(t, dir).Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: mock(t, fastMock()),
		Config: map[string]string{"turn_quiet": "soon"}})
	if res.Outcome != result.ERROR || !strings.Contains(res.Reason, "turn_quiet") {
		t.Errorf("%s %q", res.Outcome, res.Reason)
	}
}
