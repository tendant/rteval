package report

import (
	"strings"
	"testing"
)

func TestFramework(t *testing.T) {
	cases := []struct {
		adapter string
		command []string
		want    string
	}{
		{"pipecat", nil, Pipecat},
		{"external", []string{"uv", "run", "--script", "bridges/livekit_bridge.py"}, LiveKit},
		{"external", []string{"python3", "/abs/livekit_bridge.py"}, LiveKit},
		{"external", []string{"python3", "bridges/toy_agent_bridge.py"}, ""},
		{"canonical", nil, ""},
	}
	for _, c := range cases {
		if got := Framework(c.adapter, c.command); got != c.want {
			t.Errorf("Framework(%s, %v) = %q, want %q", c.adapter, c.command, got, c.want)
		}
	}
}

func TestHint(t *testing.T) {
	for _, c := range []struct{ fw, scenario, want string }{
		{LiveKit, "barge-in-basic", "aec_warmup_duration"},
		{LiveKit, "pause-in-turn-noisy", "min_delay"},
		{Pipecat, "basic-conversation", "LocalSmartTurnAnalyzerV3"},
		{Pipecat, "noise-burst", "min_volume"},
	} {
		if h := Hint(c.fw, c.scenario); !strings.Contains(h, c.want) {
			t.Errorf("Hint(%s, %s) = %q, want it to mention %s", c.fw, c.scenario, h, c.want)
		}
	}
	if h := Hint("", "barge-in-basic"); h != "" {
		t.Errorf("a hint without a framework: %q", h)
	}
	if h := Hint(Pipecat, "hearing-clean"); h != "" {
		t.Errorf("a hint for a test with none: %q", h)
	}
}

func TestWrap(t *testing.T) {
	got := Wrap("one two three four", "  ", 10)
	if got != "  one two\n  three\n  four\n" {
		t.Errorf("got %q", got)
	}
	if Wrap("", "  ", 10) != "" {
		t.Error("empty text wrapped to a line")
	}
}
