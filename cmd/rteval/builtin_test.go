package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tendant/rteval"
	"github.com/tendant/rteval/core/benchmark"
	"github.com/tendant/rteval/core/scenario"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "rteval-cache-")
	if err != nil {
		panic(err)
	}
	os.Setenv("RTEVAL_CACHE", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// Every built-in benchmark loads from the unpacked bundle, with its
// scenarios and their fixtures: nothing points outside the bundle.
func TestBuiltinBenchmarksLoad(t *testing.T) {
	for _, f := range bundleGlob("benchmarks/*.yaml") {
		p := resolve(stemOf(f), kindBenchmark)
		if !strings.Contains(p, "bundle-") {
			t.Fatalf("%s resolved to %s, not the bundle", stemOf(f), p)
		}
		if _, err := benchmark.Load(p); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	for _, f := range append(bundleGlob("scenarios/*/*.yaml"), bundleGlob("scenarios/*/*/*.yaml")...) {
		sc, err := scenario.Load(resolve(f, kindScenario))
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		for _, st := range sc.Steps {
			if st.SendAudio != nil {
				if _, err := os.Stat(st.SendAudio.File); err != nil {
					t.Errorf("%s: %v", f, err)
				}
			}
		}
	}
}

func TestResolve(t *testing.T) {
	dir, err := builtinDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ arg, kind, want string }{
		{"voice-agent-full", kindBenchmark, "benchmarks/voice-agent-full.yaml"},
		{"benchmarks/smoke.yaml", kindBenchmark, "benchmarks/smoke.yaml"},
		{"smoke", kindProfile, "profiles/smoke.yaml"},
		{"barge-in-basic", kindScenario, "scenarios/golden/barge-in-basic.yaml"},
		{"booking-correction", kindScenario, "scenarios/golden/dialog/booking-correction.yaml"},
		{"turn-taking", kindScenario, "scenarios/turn-taking"},
		{"scenarios/golden/", kindScenario, "scenarios/golden"},
		{"history-sf.wav", kindScenario, "fixtures/history-sf.wav"},
	} {
		if got := resolve(c.arg, c.kind); got != filepath.Join(dir, filepath.FromSlash(c.want)) {
			t.Errorf("resolve(%q, %s) = %s, want %s", c.arg, c.kind, got, c.want)
		}
	}
	// A path on disk wins, and an unknown name is left for the caller to report.
	local := filepath.Join(t.TempDir(), "barge-in-basic")
	os.WriteFile(local, nil, 0o644)
	if got := resolve(local, kindScenario); got != local {
		t.Errorf("an existing path resolved to %s", got)
	}
	if got := resolve("no-such-thing", kindScenario); got != "no-such-thing" {
		t.Errorf("an unknown name resolved to %s", got)
	}
}

func TestParseDotEnv(t *testing.T) {
	got := map[string]string{}
	err := parseDotEnv(strings.NewReader(`
# a comment
OPENAI_API_KEY=sk-1
export ZOOM_API_KEY="z 2"
QUOTED='q'
 SPACED = s
no equals sign
EMPTY=
`), func(k, v string) { got[k] = v })
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"OPENAI_API_KEY": "sk-1", "ZOOM_API_KEY": "z 2", "QUOTED": "q", "SPACED": "s", "EMPTY": ""}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestLoadDotEnvKeepsSetVariables(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	os.WriteFile(p, []byte("RTEVAL_TEST_A=file\nRTEVAL_TEST_B=file\n"), 0o600)
	t.Setenv("RTEVAL_TEST_A", "shell")
	os.Unsetenv("RTEVAL_TEST_B")
	t.Cleanup(func() { os.Unsetenv("RTEVAL_TEST_B") })
	if err := loadDotEnv(p); err != nil {
		t.Fatal(err)
	}
	if a, b := os.Getenv("RTEVAL_TEST_A"), os.Getenv("RTEVAL_TEST_B"); a != "shell" || b != "file" {
		t.Errorf("A=%q B=%q, want shell and file", a, b)
	}
}

func TestEnvExample(t *testing.T) {
	b, err := rteval.Bundle.ReadFile(defaultTargets)
	if err != nil {
		t.Fatal(err)
	}
	ex := string(envExample(string(b)))
	for _, want := range []string{"\nOPENAI_API_KEY=\n", "\nZOOM_API_KEY=\n", "# OPENAI_LIVE_MODEL=gpt-live-1\n"} {
		if !strings.Contains(ex, want) {
			t.Errorf(".env.example lacks %q:\n%s", want, ex)
		}
	}
}

func TestInitWritesAndRefusesToOverwrite(t *testing.T) {
	dir := t.TempDir()
	if code := cmdInit(nil, []string{dir}); code != 0 {
		t.Fatalf("init exited %d", code)
	}
	for _, f := range []string{"targets.yaml", ".env.example", "bridges/livekit_bridge.py"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Error(err)
		}
	}
	if code := cmdInit(nil, []string{dir}); code == 0 {
		t.Error("a second init overwrote without --force")
	}
	if code := cmdInit(nil, []string{dir, "--scenarios", "--force"}); code != 0 {
		t.Fatalf("init --scenarios --force exited %d", code)
	}
	if _, err := scenario.Load(filepath.Join(dir, "scenarios", "golden", "barge-in-basic.yaml")); err != nil {
		t.Error(err)
	}
}

func TestFirstComment(t *testing.T) {
	doc := "# Hearing in clean, phone and noisy audio (benchmark B5,\n# docs/x.md). More.\n#\n# usage\nversion: v1\n"
	if got := firstComment(doc); got != "Hearing in clean, phone and noisy audio" {
		t.Errorf("got %q", got)
	}
}

// Each answer to init's question yields a targets file that loads, with
// my-agent where the answer has one.
func TestInitAgent(t *testing.T) {
	for _, k := range agentKinds {
		t.Run(k.key, func(t *testing.T) {
			dir := t.TempDir()
			args := []string{dir, "--agent", k.key}
			if k.endpoint != "" {
				args = append(args, "--endpoint", "wss://agent.example/ws")
			}
			if code := cmdInit(nil, args); code != 0 {
				t.Fatalf("init exited %d", code)
			}
			tf, err := loadTargets(filepath.Join(dir, "targets.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			tgt, err := tf.Get(myAgent)
			if k.entry == nil {
				if err == nil {
					t.Fatalf("%s added %s", k.key, myAgent)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if k.endpoint != "" && tgt.Endpoint != "wss://agent.example/ws" && tgt.Config["url"] != "wss://agent.example/ws" {
				t.Errorf("endpoint %q, url %q", tgt.Endpoint, tgt.Config["url"])
			}
			if k.key == "bridge" {
				if _, err := os.Stat(filepath.Join(dir, myBridge)); err != nil {
					t.Error(err)
				}
			}
		})
	}
	if code := cmdInit(nil, []string{t.TempDir(), "--agent", "nosuch"}); code == 0 {
		t.Error("an unknown --agent was accepted")
	}
	if code := cmdInit(nil, []string{t.TempDir(), "--agent", "pipecat", "--endpoint", "http://x"}); code == 0 {
		t.Error("a non-WebSocket endpoint was accepted")
	}
}

func TestAskAgent(t *testing.T) {
	var out strings.Builder
	k, ep, err := askAgent(strings.NewReader("9\n1\nhttp://no\n\n"), &out)
	if err != nil || k.key != "pipecat" || ep != "ws://localhost:8765" {
		t.Fatalf("got %q %q %v\n%s", k.key, ep, err, out.String())
	}
	if !strings.Contains(out.String(), "answer a number") || !strings.Contains(out.String(), "not a WebSocket URL") {
		t.Errorf("bad answers were not explained:\n%s", out.String())
	}
	if k, _, err := askAgent(strings.NewReader("\n"), &out); err != nil || k.key != "none" {
		t.Errorf("the default: %q %v", k.key, err)
	}
	if k, _, err := askAgent(strings.NewReader("bridge\n"), &out); err != nil || k.key != "bridge" {
		t.Errorf("by name: %q %v", k.key, err)
	}
	if _, _, err := askAgent(strings.NewReader(""), &out); err == nil {
		t.Error("end of input was taken as an answer")
	}
}
