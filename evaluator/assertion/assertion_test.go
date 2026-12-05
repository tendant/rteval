package assertion

import (
	"strings"
	"testing"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
	"gopkg.in/yaml.v3"
)

func build(t *testing.T, doc string) oracle.Oracle {
	t.Helper()
	var d scenario.Oracle
	if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	r := oracle.NewRegistry()
	Register(r)
	os, err := r.Build(&scenario.Scenario{Oracles: []scenario.Oracle{d}})
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	return os[0]
}

func ev(name string, ms int64, attrs map[string]any) timeline.Record {
	return timeline.Record{Kind: timeline.KindEvent, Name: name, TNs: ms * 1e6, Attributes: attrs}
}

func TestOracles(t *testing.T) {
	clean := []timeline.Record{
		ev(timeline.VADEOT, 100, nil), ev(timeline.AgentAudioStarted, 400, nil),
		ev(timeline.ToolRequested, 500, nil), ev(timeline.AgentAudioStopped, 900, nil),
	}
	replies := []timeline.Record{
		ev(timeline.UserReply, 100, map[string]any{"id": "correct_time", "turn": 1}),
		ev(timeline.UserReply, 200, map[string]any{"id": "confirm", "turn": 2}),
	}
	// The agent cuts in during a pause: its audio starts before the
	// user's turn ends. The answer after the turn is outside the window.
	cutIn := []timeline.Record{
		ev(timeline.UserAudioStarted, 0, nil), ev(timeline.AgentAudioStarted, 1500, nil),
		ev(timeline.UserAudioEnded, 3000, nil), ev(timeline.AgentAudioStarted, 3800, nil),
	}
	waited := []timeline.Record{cutIn[0], cutIn[2], cutIn[3]}
	withErr := append(append([]timeline.Record{}, clean...), ev(timeline.Error, 950, map[string]any{"code": "boom", "message": "x"}))

	cases := []struct {
		doc    string
		recs   []timeline.Record
		want   result.Outcome
		reason string
	}{
		{"no_error", clean, result.PASS, ""},
		{"no_error", withErr, result.FAIL, "boom"},
		{"event_exists: {event: tool.requested}", clean, result.PASS, ""},
		{"event_exists: {event: tool.failed}", clean, result.FAIL, "occurred 0"},
		{"count: {event: tool.requested, eq: 1}", clean, result.PASS, ""},
		{"count: {event: tool.requested, eq: 2}", clean, result.FAIL, "want == 2"},
		{"count: {event: tool.requested, max: 0}", clean, result.FAIL, "want <= 0"},
		{"count: {event: tool.requested, min: 1, max: 1}", clean, result.PASS, ""},
		{"count: {event: user.reply, eq: 1, attrs: {id: correct_time}}", replies, result.PASS, ""},
		{"count: {event: user.reply, eq: 1, attrs: {id: confirm, turn: 2}}", replies, result.PASS, ""},
		{"count: {event: user.reply, eq: 1, attrs: {id: confirm, turn: 1}}", replies, result.FAIL, "user.reply{id=confirm,turn=1} occurred 0"},
		{"event_exists: {event: user.reply, attrs: {id: bye}}", replies, result.FAIL, "occurred 0"},
		{"count: {event: agent.audio.started, eq: 0, between: {from: user.audio.started, to: user.audio.ended}}", waited, result.PASS, ""},
		{"count: {event: agent.audio.started, eq: 0, between: {from: user.audio.started, to: user.audio.ended}}", cutIn, result.FAIL, "agent.audio.started between user.audio.started and user.audio.ended occurred 1"},
		{"count: {event: agent.audio.started, eq: 2, between: {from: user.audio.started, to: user.audio.ended}}", []timeline.Record{cutIn[0], cutIn[1], cutIn[3]}, result.PASS, ""}, // no to: open to the end
		{"count: {event: agent.audio.started, eq: 0, between: {from: vad.eot, to: user.audio.ended}}", cutIn, result.PASS, ""},
		{"event_order: {events: [vad.eot, agent.audio.started, agent.audio.stopped]}", clean, result.PASS, ""},
		{"event_order: {events: [agent.audio.started, vad.eot]}", clean, result.FAIL, "did not occur after"},
		{"event_order: {events: [tool.failed, vad.eot]}", clean, result.FAIL, "never occurred"},
	}
	for _, c := range cases {
		r := build(t, c.doc).Evaluate(oracle.Input{Records: c.recs})
		if r.Outcome != c.want || !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%s: got %s %q want %s %q", c.doc, r.Outcome, r.Reason, c.want, c.reason)
		}
	}
}

func TestBuildErrors(t *testing.T) {
	r := oracle.NewRegistry()
	Register(r)
	for _, doc := range []string{
		"event_exists: {event: response.done}",
		"count: {event: tool.requested}",
		"event_order: {events: [vad.eot]}",
		"event_order: {events: [vad.eot, vendor.thing]}",
		"count: {event: agent.audio.started, eq: 0, between: {from: user.audio.started, to: vendor.thing}}",
	} {
		var d scenario.Oracle
		if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Build(&scenario.Scenario{Oracles: []scenario.Oracle{d}}); err == nil {
			t.Errorf("expected error for %s", doc)
		}
	}
}
