package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/tendant/rteval"

	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/report"
)

// The workflow the gate writes is valid YAML, runs the gate on the named
// target, and is not overwritten without --force.
func TestGateWorkflow(t *testing.T) {
	for _, c := range []struct {
		paired bool
		run    string
	}{
		{false, "rteval gate voice-agent-latency --target bot --baseline baseline"},
		{true, "rteval gate voice-agent-latency --target bot --against bot-main"},
	} {
		t.Run(fmt.Sprint("paired=", c.paired), func(t *testing.T) { testGateWorkflow(t, c.paired, c.run) })
	}
}

func testGateWorkflow(t *testing.T, paired bool, run string) {
	t.Chdir(t.TempDir())
	if code := writeGateWorkflow("bot", "", paired, false); code != 0 {
		t.Fatalf("exit %d", code)
	}
	raw, err := os.ReadFile(gateWorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	gate := ""
	for _, s := range wf.Jobs["gate"].Steps {
		if s.Name == "Gate" {
			gate = s.Run
		}
	}
	if !strings.Contains(gate, run) {
		t.Errorf("gate step runs %q", gate)
	}
	if strings.Contains(string(raw), myAgent) {
		t.Error("my-agent left in a workflow for target bot")
	}
	if code := writeGateWorkflow("bot", "", paired, false); code == 0 {
		t.Error("overwrote the workflow without --force")
	}
	if code := writeGateWorkflow("", "", paired, true); code != 0 {
		t.Errorf("--force: exit %d", code)
	}
}

// A missing baseline is the first run, not an error; a gate's output
// directory carries the commit it measured; anything else is refused.
func TestLoadBaseline(t *testing.T) {
	dir := t.TempDir()
	if b, _, err := loadBaseline(filepath.Join(dir, "none")); b != nil || err != nil {
		t.Errorf("missing baseline: %v, %v", b, err)
	}
	if _, _, err := loadBaseline(dir); err == nil {
		t.Error("an empty directory loaded as a baseline")
	}
	b := &report.Bench{Targets: []report.BenchTarget{{Name: "my-agent"}}}
	b.Benchmark.Name, b.Benchmark.SHA256 = "smoke", "abc"
	if err := writeGateOutput(dir, b, report.NewGate(nil, b, "my-agent", 0.1, false)); err != nil {
		t.Fatal(err)
	}
	var g report.Gate
	raw, err := os.ReadFile(filepath.Join(dir, gateFile))
	if err != nil || json.Unmarshal(raw, &g) != nil || g.Target != "my-agent" {
		t.Fatalf("gate.json: %v %s", err, raw)
	}
	g.Commit = "c0ffee"
	raw, _ = json.Marshal(g)
	os.WriteFile(filepath.Join(dir, gateFile), raw, 0o644)
	for _, p := range []string{dir, filepath.Join(dir, report.BenchFile)} {
		got, commit, err := loadBaseline(p)
		if err != nil || got == nil || got.Benchmark.Name != "smoke" || commit != "c0ffee" {
			t.Errorf("%s: %v, %q, %v", p, got, commit, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "summary.md")); err != nil {
		t.Error(err)
	}
}

func TestAgentAddr(t *testing.T) {
	for _, c := range []struct {
		t    target.Config
		want string
	}{
		{target.Config{Endpoint: "ws://localhost:8765"}, "localhost:8765"},
		{target.Config{Endpoint: "wss://agent.example/ws"}, "agent.example:443"},
		{target.Config{Config: map[string]string{"url": "ws://localhost:7880"}}, "localhost:7880"},
		{target.Config{Command: []string{"python3", "bridge.py"}}, ""},
	} {
		if got := agentAddr(c.t); got != c.want {
			t.Errorf("agentAddr(%+v) = %q, want %q", c.t, got, c.want)
		}
	}
}

func TestModuleVersion(t *testing.T) {
	info := func(v string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Main: debug.Module{Version: v}}, true }
	}
	for _, c := range []struct{ set, module, want string }{
		{"v1.0.0-3-gabc", "v0.1.0", "v1.0.0-3-gabc"}, // make build sets it
		{"dev", "v0.1.0", "v0.1.0"},                  // go install ...@v0.1.0
		{"dev", "(devel)", "dev"},                    // go build in a clone
	} {
		if got := moduleVersion(c.set, info(c.module)); got != c.want {
			t.Errorf("moduleVersion(%q, %q) = %q, want %q", c.set, c.module, got, c.want)
		}
	}
}

// --start fills in the start step, so the workflow runs as written.
func TestGateWorkflowStart(t *testing.T) {
	t.Chdir(t.TempDir())
	if code := writeGateWorkflow("", "uv run bot.py > agent.log 2>&1 &", false, false); code != 0 {
		t.Fatalf("exit %d", code)
	}
	raw, _ := os.ReadFile(gateWorkflowPath)
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range wf.Jobs["gate"].Steps {
		if s.Name == "Start the agent" {
			found = s.Run == "uv run bot.py > agent.log 2>&1 &"
		}
	}
	if !found || strings.Contains(string(raw), "EDIT") || strings.Contains(string(raw), "exit 1") {
		t.Errorf("start step not filled in:\n%s", raw)
	}
}

func TestPinRteval(t *testing.T) {
	raw, err := rteval.Bundle.ReadFile(gateWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ version, want string }{
		{"v0.1.0", "rteval@v0.1.0\n"},
		{"v0.1.1-0.20261216101500-c91d874abcde", "rteval@v0.1.1-0.20261216101500-c91d874abcde\n"},
		{"v0.0.0-20261213232956-e6e902ce0b99", "rteval@v0.0.0-20261213232956-e6e902ce0b99\n"},
		{"dev", "rteval@main\n"},
		{"v0.1.0-3-gc91d874", "rteval@main\n"}, // make build past a tag
		{"v0.1.0-dirty", "rteval@main\n"},      // make build with changes
		{"c91d874", "rteval@main\n"},           // make build with no tag
	} {
		got := pinRteval(string(raw), tc.version)
		if !strings.Contains(got, "cmd/"+tc.want) {
			t.Errorf("%s: want install of %q:\n%s", tc.version, tc.want, got)
		}
		if pinned := tc.want != "rteval@main\n"; pinned == strings.Contains(got, "in place of @main") {
			t.Errorf("%s: install comment not matched to the version", tc.version)
		}
	}
}
