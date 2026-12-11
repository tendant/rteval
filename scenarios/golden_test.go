// Package scenarios holds the L1 suite (design §41): every golden scenario
// runs against both in-repo mock protocols with the expected outcome, and
// known-bad mock configurations must FAIL on exactly the oracle that should
// catch them.
package scenarios

import (
	"context"
	"io/fs"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/adapter/asrhttp"
	"github.com/tendant/rteval/adapter/canonical"
	"github.com/tendant/rteval/adapter/external"
	"github.com/tendant/rteval/adapter/openailive"
	"github.com/tendant/rteval/adapter/pipecat"
	"github.com/tendant/rteval/adapter/texthttp"
	"github.com/tendant/rteval/adapter/ttshttp"
	"github.com/tendant/rteval/adapter/zoomva"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/evaluator"
	"github.com/tendant/rteval/evaluator/judge"
	"github.com/tendant/rteval/runner/functional"
	"github.com/tendant/rteval/testtarget"
)

func newRunner(t *testing.T, judgeURL ...string) *functional.Runner {
	t.Helper()
	ad := session.NewRegistry()
	ad.Register(asrhttp.Adapter{})
	ad.Register(canonical.Adapter{})
	ad.Register(external.Adapter{})
	ad.Register(openailive.Adapter{})
	ad.Register(zoomva.Adapter{})
	ad.Register(pipecat.Adapter{})
	ad.Register(texthttp.Adapter{})
	ad.Register(ttshttp.Adapter{})
	r := &functional.Runner{Adapters: ad, Oracles: evaluator.DefaultRegistry(),
		Opts: functional.Options{RunsDir: filepath.Join(t.TempDir(), "runs"), Logf: t.Logf}}
	if len(judgeURL) > 0 {
		jd, err := judge.NewClient(texthttp.Adapter{}, target.Config{Name: "mock-judge", Adapter: texthttp.Name, Endpoint: judgeURL[0], Config: map[string]string{"role": "text"}})
		if err != nil {
			t.Fatal(err)
		}
		r.Opts.Judge = jd
	}
	return r
}

// judgeURL is the mock judge next to the mock target at base (ws URL).
func judgeURL(base, query string) string {
	return "http" + strings.TrimPrefix(base, "ws") + "/judge" + query
}

// mockBase starts one server exposing both protocols and returns its ws URL.
func mockBase(t *testing.T) string {
	t.Helper()
	cfg := testtarget.DefaultConfig()
	cfg.ResponseDuration = 1500 * time.Millisecond // enough to interrupt; keeps L1 quick
	srv := httptest.NewServer(testtarget.Handler(cfg, nil))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

// targets mirrors targets.yaml against the in-process mock.
func targets(base string) map[string]target.Config {
	httpBase := "http" + strings.TrimPrefix(base, "ws")
	return map[string]target.Config{
		"mock": {Name: "mock", Adapter: canonical.Name, Endpoint: base + "/", Config: map[string]string{"state_url": httpBase + "/state?session={session}"}},
		"toy-agent": {Name: "toy-agent", Adapter: external.Name, Command: []string{"python3", "../bridges/toy_agent_bridge.py"},
			Capabilities: []capability.Capability{capability.AudioInput, capability.AudioOutput, capability.TextInput, capability.AgentRealtime,
				capability.AgentInterruption, capability.ObserveVAD, capability.ObserveResponse, capability.ObserveAgentText}},
		"mock-dialog":      {Name: "mock-dialog", Adapter: canonical.Name, Endpoint: base + "/?tool_mode=confirm", Config: map[string]string{"state_url": httpBase + "/state?session={session}"}},
		"mock-live":        {Name: "mock-live", Adapter: openailive.Name, Endpoint: base + "/live?require_auth=true", Config: map[string]string{"api_key": "mock", "audio_rate": "16000"}},
		"mock-live-duplex": {Name: "mock-live-duplex", Adapter: openailive.Name, Endpoint: base + "/live?stream_silence=true", Config: map[string]string{"audio_rate": "16000", "output_vad_threshold": "0.01"}},
		// burst=2: the L1 mock's 1.5 s reply is still being delivered when
		// barge-in-lifecycle interrupts it, so it is cancelled, not done.
		"mock-zoom":         {Name: "mock-zoom", Adapter: zoomva.Name, Endpoint: base + "/zoom?require_auth=true&burst=2", Config: map[string]string{"api_key": "mock", "playback": "realtime"}}, // no state_url, as for zoom-va
		"mock-pipecat":      {Name: "mock-pipecat", Adapter: pipecat.Name, Endpoint: base + "/pipecat", Config: map[string]string{"rtvi": "true"}},
		"mock-pipecat-bare": {Name: "mock-pipecat-bare", Adapter: pipecat.Name, Endpoint: base + "/pipecat?rtvi=false"},
		"mock-asr":          {Name: "mock-asr", Adapter: asrhttp.Name, Endpoint: "http" + strings.TrimPrefix(base, "ws") + "/asr"},
		"mock-tts":          {Name: "mock-tts", Adapter: ttshttp.Name, Endpoint: "http" + strings.TrimPrefix(base, "ws") + "/tts"},
		"mock-translate":    {Name: "mock-translate", Adapter: texthttp.Name, Endpoint: "http" + strings.TrimPrefix(base, "ws") + "/translate", Config: map[string]string{"response_path": "translation"}},
	}
}

func loadGoldens(t *testing.T) []*scenario.Scenario {
	t.Helper()
	files, err := filepath.Glob("golden/*.yaml")
	// Dialog scenarios live apart so a directory run against a plain
	// target does not pick them up; they need a confirm-first agent.
	dialog, _ := filepath.Glob("golden/dialog/*.yaml")
	files = append(files, dialog...)
	if err != nil || len(files) == 0 {
		t.Fatalf("no golden scenarios: %v", err)
	}
	var out []*scenario.Scenario
	for _, f := range files {
		sc, err := scenario.Load(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out = append(out, sc)
	}
	return out
}

// TestAllScenariosParse covers scenarios outside the golden suite (e.g.
// scenarios/real/, which only real targets can run).
func TestAllScenariosParse(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".yaml" {
			return err
		}
		sc, err := scenario.Load(path)
		if err != nil {
			t.Error(err)
			return nil
		}
		for _, st := range sc.Steps {
			if st.SendAudio != nil {
				if _, err := os.Stat(filepath.Join(filepath.Dir(path), st.SendAudio.File)); err != nil {
					t.Errorf("%s: %v", path, err)
				}
			}
		}
		if sc.User != nil {
			for _, r := range sc.User.Replies {
				if r.Say != nil && r.Say.Audio != "" {
					if _, err := os.Stat(filepath.Join(filepath.Dir(path), r.Say.Audio)); err != nil {
						t.Errorf("%s: reply %s: %v", path, r.ID, err)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func havePython() bool {
	_, err := exec.LookPath("python3")
	return err == nil
}

func hasTag(sc *scenario.Scenario, tag string) bool {
	for _, t := range sc.Tags {
		if t == tag {
			return true
		}
	}
	return false
}

func TestGolden(t *testing.T) {
	// Expected outcome per target; anything not listed must PASS.
	// The canonical mock answers text with audio, so basic-tts runs there
	// too; GPT-Live has no text input; the batch mocks skip everything but
	// their own scenario.
	agent := []string{"barge-in-basic", "barge-in-lifecycle", "basic-conversation", "conversation-lossy-network"}
	tools := []string{"tool-success", "tool-timeout"}
	asr := []string{"basic-asr", "asr-telephony", "asr-noisy"}
	skip := func(names ...string) map[string]result.Outcome {
		m := map[string]result.Outcome{}
		for _, n := range names {
			m[n] = result.SKIP
		}
		return m
	}
	// The mock is an action agent when offered tools; GPT-Live's delegation
	// carries no tool name, so tool scenarios skip there.
	expect := map[string]map[string]result.Outcome{
		"mock":      skip(append(asr, "basic-translation")...),
		"mock-live": skip(append(append(asr, tools...), "barge-in-lifecycle", "basic-tts", "basic-translation")...),
		// The Python example bridge: an agent with no tools.
		"toy-agent":        skip(append(append(asr, tools...), "basic-translation")...),
		"mock-live-duplex": skip(append(append(asr, tools...), "barge-in-lifecycle", "basic-tts", "basic-translation")...),
		// Zoom Voice Agent: full lifecycle and tools, but no text input.
		"mock-zoom": skip(append(asr, "basic-tts", "basic-translation")...),
		// Pipecat: audio, plus VAD and agent text with RTVI; no response
		// lifecycle, text input or tools.
		"mock-pipecat":      skip(append(append(asr, tools...), "barge-in-lifecycle", "basic-tts", "basic-translation")...),
		"mock-pipecat-bare": skip(append(append(asr, tools...), "barge-in-lifecycle", "basic-tts", "basic-translation")...),
		"mock-asr":          skip(append(append(agent, tools...), "basic-tts", "basic-translation")...),
		"mock-tts":          skip(append(append(append(agent, tools...), asr...), "basic-translation")...),
		"mock-translate":    skip(append(append(append(agent, tools...), asr...), "basic-tts")...),
	}
	base := mockBase(t)
	r := newRunner(t, judgeURL(base, ""))
	for name, tgt := range targets(base) {
		if name == "toy-agent" && !havePython() {
			t.Log("python3 not found: skipping the toy-agent bridge")
			continue
		}
		for _, sc := range loadGoldens(t) {
			// Dialog scenarios need a confirm-first agent; mock-dialog
			// runs only them (its tool behaviour would break the others).
			if hasTag(sc, "dialog") != (name == "mock-dialog") {
				continue
			}
			want := result.PASS
			if o, ok := expect[name][sc.Name]; ok {
				want = o
			}
			t.Run(name+"/"+sc.Name, func(t *testing.T) {
				res, err := r.Run(context.Background(), sc, tgt)
				if err != nil {
					t.Fatal(err)
				}
				for _, o := range res.Oracles {
					t.Logf("%-6s %s %v %s", o.Outcome, o.Name, o.Measured, o.Reason)
				}
				if res.Outcome != want {
					t.Fatalf("got %s (%s), want %s", res.Outcome, res.Reason, want)
				}
			})
		}
	}
}

func TestGoldenCatchesRegressions(t *testing.T) {
	base := mockBase(t)
	r := newRunner(t)
	cases := []struct {
		target, scenario, query, oracle string
	}{
		{"mock", "barge-in-basic", "?stop_latency=500ms", "latency(user.audio.started -> agent.audio.stopped, latest)"},
		{"mock", "barge-in-lifecycle", "?stop_latency=500ms", "latency(user.audio.started -> agent.audio.stopped, latest)"},
		{"mock", "basic-conversation", "?response_delay=2s", "latency(user.audio.ended -> agent.audio.started, first)"},
		{"mock-live", "barge-in-basic", "&stop_latency=500ms", "latency(user.audio.started -> agent.audio.stopped, latest)"},
		{"mock-live", "basic-conversation", "&response_delay=2s", "latency(user.audio.ended -> agent.audio.started, first)"},
		{"mock-live", "basic-conversation", "&error_after=500ms&response_delay=5s", "no_error"},
		{"mock-pipecat", "barge-in-basic", "?stop_latency=500ms", "latency(user.audio.started -> agent.audio.stopped, latest)"},
		{"mock-pipecat", "basic-conversation", "?response_delay=2s", "latency(user.audio.ended -> agent.audio.started, first)"},
		{"mock-pipecat-bare", "barge-in-basic", "&stop_latency=500ms", "latency(user.audio.started -> agent.audio.stopped, latest)"},
		{"mock-asr", "basic-asr", "?mutate=1,520:1,250", "entities(2 expected)"},
		{"mock-asr", "basic-asr", "?transcript=please+transfer+the+money+to+my+account+now", "wer(< 0.200)"},
		{"mock-asr", "basic-asr", "?status=503", "no_error"},
		{"mock-tts", "basic-tts", "?silent=true", "audio(output.wav)"},
		{"mock-tts", "basic-tts", "?clip=true", "audio(output.wav)"},
		{"mock-tts", "basic-tts", "?delay=6s", "latency(user.text.sent -> agent.audio.started, first)"},
		{"mock-tts", "basic-tts", "?status=500", "no_error"},
		{"mock-translate", "basic-translation", "?mutate=493817:493871", "entities(2 expected)"},
		{"mock-translate", "basic-translation", "?mutate=Konto:Account", "text_match(contains, translation.completed)"},
		{"mock-translate", "basic-translation", "?status=500", "no_error"},
		{"mock", "tool-timeout", "?tool_mode=retry", "tool_calls(payment.transfer == 1)"},
		{"mock-dialog", "dialog/booking-correction", "&ignore_corrections=true", "tool_calls(calendar.create == 1)"},
	}
	for _, c := range cases {
		tgt := targets(base)[c.target]
		tgt.Name = "bad"
		tgt.Endpoint += c.query
		sc, err := scenario.Load(filepath.Join("golden", c.scenario+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		t.Run(c.target+"/"+c.scenario+c.query, func(t *testing.T) {
			res, err := r.Run(context.Background(), sc, tgt)
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome != result.FAIL {
				t.Fatalf("expected FAIL, got %s: %s", res.Outcome, res.Reason)
			}
			for _, o := range res.Oracles {
				want := o.Name == c.oracle
				if want && o.Outcome != result.FAIL {
					t.Errorf("%s should FAIL, got %s", o.Name, o.Outcome)
				}
				if !want && o.Outcome == result.FAIL && c.oracle != "no_error" && !strings.HasPrefix(c.oracle, "wer") && !strings.HasPrefix(c.oracle, "tool_calls") {
					t.Errorf("%s should not FAIL: %s", o.Name, o.Reason)
				}
			}
		})
	}
}

// TestJudgeIsAdvisory: a judge that disagrees, or answers nonsense, is
// reported but does not change the outcome of a scenario whose blocking
// oracles pass; without a judge the oracle SKIPs.
func TestJudgeIsAdvisory(t *testing.T) {
	base := mockBase(t)
	sc, err := scenario.Load(filepath.Join("golden", "dialog", "booking-correction.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	tgt := targets(base)["mock-dialog"]
	for _, c := range []struct {
		query string
		judge result.Outcome
	}{{"", result.PASS}, {"?verdict=fail", result.FAIL}, {"?garbage=true", result.ERROR}, {"none", result.SKIP}} {
		t.Run(c.query, func(t *testing.T) {
			r := newRunner(t, judgeURL(base, c.query))
			if c.query == "none" {
				r = newRunner(t)
			}
			res, err := r.Run(context.Background(), sc, tgt)
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome != result.PASS {
				t.Fatalf("scenario %s (%s), want PASS", res.Outcome, res.Reason)
			}
			for _, o := range res.Oracles {
				if o.Name == "judge(confirmed_corrected)" {
					if o.Outcome != c.judge || !o.Advisory {
						t.Errorf("judge %s advisory=%v (%s), want %s", o.Outcome, o.Advisory, o.Reason, c.judge)
					}
					return
				}
			}
			t.Error("no judge oracle in the result")
		})
	}
}

// TestBridgeCatchesRegressions: the same goldens FAIL on exactly the right
// oracle when the bridge misbehaves, as they do for the in-repo mocks.
func TestBridgeCatchesRegressions(t *testing.T) {
	if !havePython() {
		t.Skip("python3 not found")
	}
	r := newRunner(t)
	for _, c := range []struct{ arg, scenario, oracle string }{
		{"--stop-latency=0.5", "barge-in-basic", "latency(user.audio.started -> agent.audio.stopped, latest)"},
		{"--response-delay=2.5", "basic-conversation", "latency(user.audio.ended -> agent.audio.started, first)"},
	} {
		tgt := targets("ws://unused")["toy-agent"]
		tgt.Command = append(append([]string{}, tgt.Command...), c.arg)
		sc, err := scenario.Load(filepath.Join("golden", c.scenario+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		t.Run(c.arg, func(t *testing.T) {
			res, err := r.Run(context.Background(), sc, tgt)
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome != result.FAIL {
				t.Fatalf("got %s (%s), want FAIL", res.Outcome, res.Reason)
			}
			for _, o := range res.Oracles {
				if (o.Name == c.oracle) != (o.Outcome == result.FAIL) {
					t.Errorf("%s: %s %s", o.Name, o.Outcome, o.Reason)
				}
			}
		})
	}
}

// Turn-taking scenarios (scenarios/turn-taking/) are not goldens: the
// mocks end a turn after 300 ms of silence and yield to any sound, so
// they cut the user off and stop for "uh-huh" by design. A mock that
// waits longer or ignores short sounds must PASS; the default must FAIL
// on exactly the check that catches it.
func TestTurnTaking(t *testing.T) {
	base := mockBase(t)
	r := newRunner(t)
	const (
		cutIn    = "count(agent.audio.started between user.audio.started and user.audio.ended == 0)"
		stopped  = "agent_speech(3s after user.audio.started, latest, >= 2s)"
		noCancel = "no client cancel" // the Zoom adapter cancels on any speech_started by default
	)
	cases := []struct {
		target, scenario, query string
		want                    result.Outcome
		failing                 string
		config                  string
	}{
		{"mock", "pause-in-turn", "?vad_silence=1500ms", result.PASS, "", ""},
		{"mock", "pause-in-turn", "", result.FAIL, cutIn, ""},
		{"mock-zoom", "pause-in-turn", "&vad_silence=1500ms", result.PASS, "", ""},
		{"mock-zoom", "pause-in-turn", "", result.FAIL, cutIn, ""},
		{"mock-pipecat", "pause-in-turn", "?vad_silence=1500ms", result.PASS, "", ""},
		{"mock-pipecat", "pause-in-turn", "", result.FAIL, cutIn, ""},
		{"mock-pipecat", "backchannel", "?response_duration=4s&min_barge_in=800ms", result.PASS, "", ""},
		{"mock-pipecat", "backchannel", "?response_duration=4s", result.FAIL, stopped, ""},
		// The L1 mock's replies last 1.5 s; the backchannel window is 3 s.
		{"mock", "backchannel", "?response_duration=4s&min_barge_in=800ms", result.PASS, "", ""},
		{"mock", "backchannel", "?response_duration=4s", result.FAIL, stopped, ""},
		{"mock", "noise-burst", "?response_duration=4s&min_barge_in=800ms", result.PASS, "", ""},
		{"mock", "noise-burst", "?response_duration=4s", result.FAIL, stopped, ""},
		{"mock-zoom", "backchannel", "&response_duration=4s&min_barge_in=800ms", result.PASS, "", noCancel},
		{"mock-zoom", "backchannel", "&response_duration=4s&min_barge_in=800ms", result.FAIL, stopped, ""},
	}
	for _, c := range cases {
		tgt := targets(base)[c.target]
		tgt.Endpoint += c.query
		if c.config == noCancel {
			cfg := map[string]string{"client_cancel": "false"}
			for k, v := range tgt.Config {
				cfg[k] = v
			}
			tgt.Config = cfg
		}
		sc, err := scenario.Load(filepath.Join("turn-taking", c.scenario+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		t.Run(c.target+"/"+c.scenario+c.query+c.config, func(t *testing.T) {
			res, err := r.Run(context.Background(), sc, tgt)
			if err != nil {
				t.Fatal(err)
			}
			var failed []string
			for _, o := range res.Oracles {
				t.Logf("%-6s %s %v %s", o.Outcome, o.Name, o.Measured, o.Reason)
				if o.Outcome == result.FAIL {
					failed = append(failed, o.Name)
				}
			}
			if res.Outcome != c.want {
				logTimeline(t, res.RunDir)
				t.Fatalf("got %s (%s), want %s", res.Outcome, res.Reason, c.want)
			}
			if c.failing != "" && (len(failed) != 1 || failed[0] != c.failing) {
				t.Errorf("failed oracles %v, want only %s", failed, c.failing)
			}
		})
	}
}

// logTimeline logs a run's events, to see why a turn-taking case failed.
func logTimeline(t *testing.T, dir string) {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "timeline.jsonl"))
	if err != nil {
		return
	}
	defer f.Close()
	recs, _ := timeline.ReadAll(f)
	for _, r := range recs {
		if r.Kind == timeline.KindEvent && r.Name != timeline.AgentText {
			t.Logf("%6dms %s %v", r.TNs/1e6, r.Name, r.Attributes["reason"])
		}
	}
}

// spokeAfter reports whether the agent started speaking after the last
// event named name in a run's timeline.
func spokeAfter(t *testing.T, dir, name string) bool {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "timeline.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	recs, err := timeline.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	seen, spoke := false, false
	for _, r := range recs {
		if r.Kind != timeline.KindEvent {
			continue
		}
		switch r.Name {
		case name:
			seen, spoke = true, false
		case timeline.AgentAudioStarted:
			spoke = spoke || seen
		}
	}
	return spoke
}

// TestInterruptionTopic: interruption-topic PASSes or FAILs on its
// blocking judge, and SKIPs without one (the mocks cannot answer about
// New York, so only the judge decides).
func TestInterruptionTopic(t *testing.T) {
	base := mockBase(t)
	sc, err := scenario.Load(filepath.Join("turn-taking", "interruption-topic.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mock", "mock-live", "mock-zoom", "mock-pipecat"} {
		for _, c := range []struct {
			query string
			want  result.Outcome
		}{{"", result.PASS}, {"?verdict=fail", result.FAIL}, {"none", result.SKIP}} {
			t.Run(name+"/"+c.query, func(t *testing.T) {
				r := newRunner(t, judgeURL(base, c.query))
				if c.query == "none" {
					r = newRunner(t)
				}
				res, err := r.Run(context.Background(), sc, targets(base)[name])
				if err != nil {
					t.Fatal(err)
				}
				for _, o := range res.Oracles {
					t.Logf("%-6s %s %v %s", o.Outcome, o.Name, o.Measured, o.Reason)
					if o.Name != "judge(followed_interruption)" && o.Outcome != result.PASS {
						t.Errorf("%s: %s (%s), want PASS", o.Name, o.Outcome, o.Reason)
					}
				}
				if res.Outcome != c.want {
					logTimeline(t, res.RunDir)
					t.Fatalf("got %s (%s), want %s", res.Outcome, res.Reason, c.want)
				}
			})
		}
	}
}

// TestDelegation runs the tool golden against the GPT-Live imitation in
// delegation mode, with the runner as its backend (benchmark B4b): the
// mock delegates with no name or arguments, the backend (the mock chat
// endpoint) calls calendar.create, and the call is scored and kept in the
// final state as a direct agent's would be.
func TestDelegation(t *testing.T) {
	base := mockBase(t)
	httpBase := "http" + strings.TrimPrefix(base, "ws")
	tgt := target.Config{Name: "mock-live-tools", Adapter: openailive.Name, Endpoint: base + "/live?delegate=true",
		// The backend takes 500 ms, as a model does: the mock's "Let me
		// check." and its answer are then apart, as GPT-Live's are.
		Config: map[string]string{"audio_rate": "16000", "backend_url": httpBase + "/backend?delay=500ms"}}
	sc, err := scenario.Load("golden/tool-success.yaml")
	if err != nil {
		t.Fatal(err)
	}
	res, err := newRunner(t).Run(context.Background(), sc, tgt)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range res.Oracles {
		t.Logf("%-6s %s %v %s", o.Outcome, o.Name, o.Measured, o.Reason)
	}
	if res.Outcome != result.PASS {
		logTimeline(t, res.RunDir)
		t.Fatalf("got %s (%s), want PASS", res.Outcome, res.Reason)
	}
	log, err := os.ReadFile(filepath.Join(res.RunDir, "backend.jsonl"))
	if err != nil || !strings.Contains(string(log), "calendar_create") {
		t.Errorf("backend log: %v %.300s", err, log)
	}

	// A slow backend: the agent is silent while it works, longer than the
	// scenario's 1 s wait_quiet. The run must wait for the answer and the
	// agent's reply instead of hanging up on them (2026-12-06: GPT-Live
	// reported context_injection_incomplete).
	tgt.Endpoint = base + "/live?delegate=true&tool_timeout=20s" // waits, as GPT-Live does
	tgt.Config["backend_url"] = httpBase + "/backend?delay=2s"
	res, err = newRunner(t).Run(context.Background(), sc, tgt)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.PASS {
		logTimeline(t, res.RunDir)
		t.Fatalf("slow backend: got %s (%s), want PASS", res.Outcome, res.Reason)
	}

	// The agent falls quiet for 2.5 s after the answer arrives, longer
	// than the scenario's 1 s wait_quiet, before it says the answer. The
	// run must wait for that speech instead of ending on the silence
	// (2026-12-08: GPT-Live's "Okay, looking at New York instead.", a
	// pause, then the answer, which the session had already closed on).
	tgt.Endpoint = base + "/live?delegate=true&answer_delay=2500ms"
	tgt.Config["backend_url"] = httpBase + "/backend?delay=500ms"
	res, err = newRunner(t).Run(context.Background(), sc, tgt)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.PASS || !spokeAfter(t, res.RunDir, timeline.DelegationAnswered) {
		logTimeline(t, res.RunDir)
		t.Fatalf("quiet before the answer: got %s (%s); want PASS with agent audio after %s",
			res.Outcome, res.Reason, timeline.DelegationAnswered)
	}

	// Without a backend the target offers no tools: the scenario SKIPs.
	tgt.Config = map[string]string{"audio_rate": "16000"}
	if res, _ := newRunner(t).Run(context.Background(), sc, tgt); res.Outcome != result.SKIP {
		t.Errorf("no backend: got %s, want SKIP", res.Outcome)
	}
}
