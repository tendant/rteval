package scenario

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/core/capability"
)

const bargeIn = `
version: v1
name: barge-in-basic
tags: [agent, barge-in]
requires:
  all: [audio.input, audio.output, agent.realtime, agent.interruption]
steps:
  - send_audio:
      file: fixtures/weather-sf.wav
      realtime: true
  - wait_for:
      event: agent.audio.started
      timeout: 2s
  - sleep: 500ms
  - send_audio:
      file: fixtures/actually-new-york.wav
      realtime: true
  - send_text:
      text: hello
  - commit
oracles:
  - latency:
      from: user.audio.started
      to: agent.audio.stopped
      lt: 300ms
      occurrence: latest
  - no_error
`

func TestParseBargeIn(t *testing.T) {
	s, err := Parse([]byte(bargeIn))
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "barge-in-basic" || len(s.Steps) != 6 || len(s.Oracles) != 2 {
		t.Fatalf("%+v", s)
	}
	if !capability.NewSet(s.Requires.All...).Has(capability.AgentInterruption) {
		t.Error("requires")
	}
	if st := s.Steps[0]; st.Kind != StepSendAudio || !st.SendAudio.Realtime || st.SendAudio.File != "fixtures/weather-sf.wav" {
		t.Errorf("step0 %+v", st)
	}
	if st := s.Steps[1]; st.Kind != StepWaitFor || st.WaitFor.Timeout.D() != 2*time.Second {
		t.Errorf("step1 %+v", st)
	}
	if st := s.Steps[2]; st.Kind != StepSleep || st.Sleep.D() != 500*time.Millisecond {
		t.Errorf("step2 %+v", st)
	}
	if st := s.Steps[5]; st.Kind != StepCommit {
		t.Errorf("step5 %+v", st)
	}
	if o := s.Oracles[0]; o.Kind != "latency" || o.Params["lt"] != "300ms" {
		t.Errorf("oracle0 %+v", o)
	}
	var p struct {
		From string   `yaml:"from"`
		Lt   Duration `yaml:"lt"`
	}
	if err := s.Oracles[0].Decode(&p); err != nil || p.From != "user.audio.started" || p.Lt.D() != 300*time.Millisecond {
		t.Errorf("decode %+v %v", p, err)
	}
	if o := s.Oracles[1]; o.Kind != "no_error" || o.Params != nil {
		t.Errorf("oracle1 %+v", o)
	}
	if err := s.Oracles[1].Decode(&p); err != nil {
		t.Errorf("decode of bare oracle should be a no-op: %v", err)
	}
}

func TestToolsParse(t *testing.T) {
	s, err := Parse([]byte(`
version: v1
name: x
steps:
  - sleep: 1ms
tools:
  - name: calendar.create
    arguments: {date: "2026-09-25", time: "16:00"}
    result: {status: ok, event_id: e1}
    delay: 200ms
  - name: weather.lookup
    error: "service unavailable"
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Tools) != 2 || s.Tools[0].Arguments["date"] != "2026-09-25" || s.Tools[0].Delay.D() != 200*time.Millisecond || s.Tools[1].Error == "" {
		t.Errorf("%+v", s.Tools)
	}
	if _, err := Parse([]byte("version: v1\nname: x\nsteps:\n  - sleep: 1ms\ntools:\n  - name: a\n  - name: a\n")); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("got %v", err)
	}
}

func TestUserParse(t *testing.T) {
	s, err := Parse([]byte(`
version: v1
name: x
user:
  replies:
    - id: fix
      when: {agent_says: ["16:00"]}
      say: {text: "change time to 15:00", audio: fix.wav}
      max: 1
    - id: other
      end: true
steps:
  - converse: {quiet: 800ms, max_turns: 4, until: tool.completed, timeout: 30s}
`))
	if err != nil {
		t.Fatal(err)
	}
	c := s.Steps[0].Converse
	if s.User.Replies[0].Say.Audio != "fix.wav" || s.User.Replies[0].Max != 1 || !s.User.Replies[1].End ||
		c.Quiet.D() != 800*time.Millisecond || c.MaxTurns != 4 || c.Until != "tool.completed" {
		t.Errorf("%+v %+v", s.User, c)
	}
	head := "version: v1\nname: x\n"
	conv := "steps:\n  - converse: {quiet: 1s, timeout: 5s}\n"
	for doc, want := range map[string]string{
		head + conv: "needs a user block",
		head + "user:\n  replies:\n    - {id: a, end: true}\nsteps:\n  - sleep: 1s\n":                                       "no converse step",
		head + "user:\n  replies:\n    - {id: a, end: true}\n    - {id: b, end: true}\n" + conv:                             "must be last",
		head + "user:\n  replies:\n    - {id: a, when: {agent_says: [x]}}\n" + conv:                                         "say or end",
		head + "user:\n  replies:\n    - {id: a, end: true, say: {}}\n" + conv:                                              "text and/or audio",
		head + "user:\n  replies:\n    - {id: a, end: true}\nsteps:\n  - converse: {quiet: 1s, timeout: 5s, until: done}\n": "not a canonical event",
		head + "user:\n  replies:\n    - {id: a, end: true}\nsteps:\n  - converse: {quiet: 1s}\n":                           "timeout is required",
	} {
		if _, err := Parse([]byte(doc)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", doc, err, want)
		}
	}
}

func TestFaultsParse(t *testing.T) {
	s, err := Parse([]byte("version: v1\nname: x\nsteps:\n  - sleep: 1ms\nfaults:\n  - network: {latency: 150ms, jitter: 20ms}\n  - client: {disconnect_after: 2s}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Faults) != 2 || s.Faults[0].Network.Latency.D() != 150*time.Millisecond || s.Faults[1].Client.DisconnectAfter.D() != 2*time.Second {
		t.Errorf("%+v", s.Faults)
	}
}

func TestTransformParses(t *testing.T) {
	s, err := Parse([]byte("version: v1\nname: x\nsteps:\n  - send_audio: {file: a.wav, transform: {sample_rate: 8000, codec: g711u, snr_db: 10}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Steps[0].SendAudio.Transform
	if tr == nil || tr.SampleRate != 8000 || tr.Codec != "g711u" || tr.SNRDB == nil || *tr.SNRDB != 10 {
		t.Errorf("%+v", tr)
	}
}

func TestOracleDecodeAfterJSONRoundTrip(t *testing.T) {
	s, err := Parse([]byte(bargeIn))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(s)
	var back Scenario
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	var p struct {
		From       string   `yaml:"from"`
		Lt         Duration `yaml:"lt"`
		Occurrence string   `yaml:"occurrence"`
	}
	if err := back.Oracles[0].Decode(&p); err != nil {
		t.Fatal(err)
	}
	if p.From != "user.audio.started" || p.Lt.D() != 300*time.Millisecond || p.Occurrence != "latest" {
		t.Errorf("%+v", p)
	}
	if back.Steps[2].Sleep.D() != 500*time.Millisecond {
		t.Errorf("duration json round trip: %v", back.Steps[2].Sleep)
	}
}

func TestRejects(t *testing.T) {
	cases := []struct {
		name, doc, want string
	}{
		{"vendor endpoint", "version: v1\nname: x\nendpoint: wss://a\nsteps:\n  - sleep: 1s\n", "target configuration"},
		{"nested model", "version: v1\nname: x\nsteps:\n  - send_text: {text: hi, model: gpt}\n", "target configuration"},
		{"vendor event", "version: v1\nname: x\nsteps:\n  - wait_for: {event: response.audio.delta, timeout: 1s}\n", "not a canonical event"},
		{"unknown step", "version: v1\nname: x\nsteps:\n  - fly: {}\n", "unknown step"},
		{"unknown bare step", "version: v1\nname: x\nsteps:\n  - fly\n", "unknown step"},
		{"unknown capability", "version: v1\nname: x\nrequires: {all: [magic]}\nsteps:\n  - sleep: 1s\n", "unknown capability"},
		{"bad version", "version: v2\nname: x\nsteps:\n  - sleep: 1s\n", "unsupported scenario version"},
		{"no steps", "version: v1\nname: x\n", "at least one step"},
		{"no timeout", "version: v1\nname: x\nsteps:\n  - wait_for: {event: asr.final}\n", "timeout is required"},
		{"quiet no duration", "version: v1\nname: x\nsteps:\n  - wait_quiet: {timeout: 1s}\n", "duration is required"},
		{"bad codec", "version: v1\nname: x\nsteps:\n  - send_audio: {file: a.wav, transform: {codec: opus}}\n", "not supported"},
		{"empty transform", "version: v1\nname: x\nsteps:\n  - send_audio: {file: a.wav, transform: {}}\n", "no effect"},
		{"low rate", "version: v1\nname: x\nsteps:\n  - send_audio: {file: a.wav, transform: {sample_rate: 4000}}\n", ">= 8000"},
		{"empty fault", "version: v1\nname: x\nsteps:\n  - sleep: 1ms\nfaults:\n  - {}\n", "exactly one"},
		{"zero latency", "version: v1\nname: x\nsteps:\n  - sleep: 1ms\nfaults:\n  - network: {}\n", "positive latency"},
		{"bad duration", "version: v1\nname: x\nsteps:\n  - sleep: soon\n", "invalid duration"},
		{"multi-key step", "version: v1\nname: x\nsteps:\n  - sleep: 1s\n    send_text: {text: a}\n", "single-key"},
	}
	for _, c := range cases {
		_, err := Parse([]byte(c.doc))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestSayParse(t *testing.T) {
	s, err := Parse([]byte(`
version: v1
name: say
steps:
  - send_audio: {say: "Book a table for two.", realtime: true}
  - converse: {timeout: 10s}
user:
  replies:
    - id: spoken
      when: {agent_says: [shall i]}
      say: Yes, please.
    - id: typed
      say: {text: Bye.}
      end: true
`))
	if err != nil {
		t.Fatal(err)
	}
	if sa := s.Steps[0].SendAudio; sa.Say != "Book a table for two." || sa.File != "" {
		t.Errorf("send_audio %+v", sa)
	}
	if r := s.User.Replies[0].Say; r.Text != "Yes, please." || !r.Speak {
		t.Errorf("scalar say %+v, want spoken text", r)
	}
	if r := s.User.Replies[1].Say; r.Speak {
		t.Errorf("map say %+v spoken without speak: true", r)
	}

	for doc, want := range map[string]string{
		"version: v1\nname: x\nsteps:\n  - send_audio: {realtime: true}\n":                                                                    "exactly one of file or say",
		"version: v1\nname: x\nsteps:\n  - send_audio: {file: a.wav, say: Hi.}\n":                                                             "exactly one of file or say",
		"version: v1\nname: x\nsteps:\n  - send_audio: {say: Hi., voice: x}\n":                                                                "target configuration",
		"version: v1\nname: x\nsteps:\n  - converse: {timeout: 1s}\nuser:\n  replies:\n    - id: a\n      say: {audio: a.wav, speak: true}\n": "spoken reply needs text and no audio",
	} {
		if _, err := Parse([]byte(doc)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err %v, want %q", doc, err, want)
		}
	}
}
