package latency

import (
	"github.com/tendant/rteval/core/oracle"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
	"gopkg.in/yaml.v3"
)

func decl(t *testing.T, doc string) scenario.Oracle {
	t.Helper()
	var o scenario.Oracle
	if err := yaml.Unmarshal([]byte(doc), &o); err != nil {
		t.Fatal(err)
	}
	return o
}

func recsAt(ms ...any) []timeline.Record {
	// pairs of (name, ms)
	var out []timeline.Record
	for i := 0; i+1 < len(ms); i += 2 {
		out = append(out, timeline.Record{Kind: timeline.KindEvent, Name: ms[i].(string), TNs: int64(ms[i+1].(int)) * int64(time.Millisecond)})
	}
	return out
}

func TestEvaluate(t *testing.T) {
	recs := recsAt(
		timeline.UserAudioStarted, 0,
		timeline.AgentAudioStarted, 400,
		timeline.UserAudioStarted, 1000,
		timeline.AgentAudioStopped, 1150,
		timeline.AgentAudioStarted, 1500,
	)
	cases := []struct {
		name, doc string
		want      result.Outcome
		reason    string
	}{
		{"latest passes", "latency: {from: user.audio.started, to: agent.audio.stopped, lt: 300ms, occurrence: latest}", result.PASS, ""},
		{"latest strict fails", "latency: {from: user.audio.started, to: agent.audio.stopped, lt: 150ms, occurrence: latest}", result.FAIL, "took 150 ms; the limit is under 150 ms"},
		{"latest lte passes", "latency: {from: user.audio.started, to: agent.audio.stopped, lte: 150ms, occurrence: latest}", result.PASS, ""},
		{"first to is far", "latency: {from: user.audio.started, to: agent.audio.stopped, lt: 300ms}", result.FAIL, "the limit is under 300 ms"},
		{"first eot", "latency: {from: user.audio.started, to: agent.audio.started, lt: 500ms}", result.PASS, ""},
		{"all one over", "latency: {from: user.audio.started, to: agent.audio.started, lt: 450ms, occurrence: all}", result.FAIL, "took 500 ms; the limit is under 450 ms"},
		{"all pass", "latency: {from: user.audio.started, to: agent.audio.started, lt: 600ms, occurrence: all}", result.PASS, ""},
		{"nth 2", "latency: {from: user.audio.started, to: agent.audio.started, lt: 600ms, occurrence: nth, nth: 2}", result.PASS, ""},
		{"missing from", "latency: {from: vad.eot, to: agent.audio.started, lt: 1s}", result.FAIL, "missing_from_event"},
		{"missing to", "latency: {from: agent.audio.started, to: agent.audio.stopped, lt: 1s, occurrence: latest}", result.FAIL, "missing_to_event"},
	}
	for _, c := range cases {
		o, err := New(decl(t, c.doc))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		r := o.Evaluate(oracle.Input{Records: recs})
		if r.Outcome != c.want || !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%s: got %s %q want %s %q (measured %v)", c.name, r.Outcome, r.Reason, c.want, c.reason, r.Measured)
		}
	}
	o, _ := New(decl(t, "latency: {from: user.audio.started, to: agent.audio.stopped, lt: 300ms, occurrence: latest, metric: barge_in_latency_ms}"))
	r := o.Evaluate(oracle.Input{Records: recs})
	if r.Measured["metric"] != "barge_in_latency_ms" || r.Measured["value_ms"] != 150.0 {
		t.Errorf("measured %v", r.Measured)
	}
}

func TestNewErrors(t *testing.T) {
	for _, doc := range []string{
		"latency: {from: response.audio.delta, to: agent.audio.stopped, lt: 1s}",
		"latency: {from: user.audio.started, to: agent.audio.stopped}",
		"latency: {from: user.audio.started, to: agent.audio.stopped, lt: 1s, lte: 2s}",
		"latency: {from: user.audio.started, to: agent.audio.stopped, lt: 1s, occurrence: sometimes}",
		"latency: {from: user.audio.started, to: agent.audio.stopped, lt: 1s, occurrence: nth}",
	} {
		if _, err := New(decl(t, doc)); err == nil {
			t.Errorf("expected error for %s", doc)
		}
	}
}

// agent.audio.stopped is stamped with its last frame's arrival, so an
// agent that stops within a frame of the interruption is recorded after it
// but stamped just before; that is a stop at 0 ms, not a miss. A stop
// stamped well before (the agent had already finished) still does not
// match.
func TestBackdatedStop(t *testing.T) {
	o, err := New(decl(t, "latency: {from: user.audio.started, to: agent.audio.stopped, lt: 300ms, occurrence: latest}"))
	if err != nil {
		t.Fatal(err)
	}
	race := recsAt(
		timeline.AgentAudioStarted, 400,
		timeline.UserAudioStarted, 1000,
		timeline.AgentAudioStopped, 998,
		timeline.AgentAudioStarted, 1500,
		timeline.AgentAudioStopped, 4000,
	)
	r := o.Evaluate(oracle.Input{Records: race})
	if r.Outcome != result.PASS || r.Measured["value_ms"] != 0.0 {
		t.Errorf("race: %v %v %s", r.Outcome, r.Measured["value_ms"], r.Reason)
	}
	early := recsAt(
		timeline.AgentAudioStarted, 400,
		timeline.UserAudioStarted, 1000,
		timeline.AgentAudioStopped, 800, // silence gap noticed it late
		timeline.AgentAudioStarted, 1500,
		timeline.AgentAudioStopped, 4000,
	)
	r = o.Evaluate(oracle.Input{Records: early})
	if r.Outcome != result.FAIL || r.Measured["value_ms"] != 3000.0 {
		t.Errorf("early: %v %v", r.Outcome, r.Measured["value_ms"])
	}
}

// A missing to-event leaves a lower bound: the time from the from-event
// to the end of the recording. A missing from-event leaves nothing.
func TestCensored(t *testing.T) {
	recs := recsAt(
		timeline.UserAudioEnded, 3000,
		timeline.SessionClosed, 9650,
	)
	o, err := New(decl(t, "latency: {from: user.audio.ended, to: agent.audio.started, lt: 2s, metric: response_latency_ms}"))
	if err != nil {
		t.Fatal(err)
	}
	r := o.Evaluate(oracle.Input{Records: recs})
	if r.Outcome != result.FAIL || r.Measured[result.AtLeastKey] != 6650.0 || r.Measured["value_ms"] != nil {
		t.Errorf("censored: %v %v", r.Outcome, r.Measured)
	}
	sr := result.ScenarioResult{Oracles: []result.OracleResult{r}}
	if c := sr.CensoredValues()["response_latency_ms"]; len(c) != 1 || c[0] != 6650 {
		t.Errorf("CensoredValues: %v", c)
	}
	if len(sr.MetricValues()) != 0 || len(sr.UnmeasuredMetrics()) != 0 {
		t.Errorf("values %v unmeasured %v", sr.MetricValues(), sr.UnmeasuredMetrics())
	}

	o, _ = New(decl(t, "latency: {from: vad.eot, to: agent.audio.started, lt: 1s, metric: x_ms}"))
	sr = result.ScenarioResult{Oracles: []result.OracleResult{o.Evaluate(oracle.Input{Records: recs})}}
	if u := sr.UnmeasuredMetrics(); len(u) != 1 || u[0] != "x_ms" {
		t.Errorf("unmeasured: %v", u)
	}
}
