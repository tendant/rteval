package latency

// The agent_speech oracle measures how much the agent spoke in a window
// after an event (design: benchmark B3, docs/benchmark-priorities.md):
//
//	agent_speech:
//	  after: user.audio.started    # the backchannel
//	  occurrence: latest           # first (default) | latest | nth
//	  window: 3s
//	  gte: 2s                      # PASS when it spoke at least this long
//	  max_gap: 700ms               # default; longer silence ends the reply
//	  metric: talk_after_backchannel_ms
//
// Only the reply playing when the event happens counts: the agent audio
// interval in progress then (or starting within max_gap after it), and
// each following interval that starts within max_gap of the previous
// one. So a pause between sentences costs only its own length, while an
// agent that stops and then starts a new reply (answering the "uh-huh")
// is not credited with the new reply. Where the target reports
// agent.response.started, one between two intervals always marks a new
// reply, however short the gap. An interval still open when the
// recording ends runs to the end.

import (
	"fmt"
	"strings"
	"time"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

// SpeechKind is the agent_speech oracle kind.
const SpeechKind = "agent_speech"

type speechParams struct {
	After      string            `yaml:"after"`
	Occurrence string            `yaml:"occurrence"`
	Nth        int               `yaml:"nth"`
	Window     scenario.Duration `yaml:"window"`
	Gte        scenario.Duration `yaml:"gte"`
	MaxGap     scenario.Duration `yaml:"max_gap"`
	Metric     string            `yaml:"metric"`
}

// Speech is a configured agent_speech check.
type Speech struct {
	p   speechParams
	occ timeline.Occurrence
}

// NewSpeech builds the oracle from its declaration.
func NewSpeech(decl scenario.Oracle) (oracle.Oracle, error) {
	var p speechParams
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if !timeline.KnownEvents[p.After] {
		return nil, fmt.Errorf("after: %q is not a canonical event", p.After)
	}
	if p.Window <= 0 {
		return nil, fmt.Errorf("window is required")
	}
	if p.Gte <= 0 || p.Gte > p.Window {
		return nil, fmt.Errorf("gte is required and must not exceed window")
	}
	switch p.Occurrence {
	case "", "first", "latest":
	case "nth":
		if p.Nth < 1 {
			return nil, fmt.Errorf("nth must be >= 1")
		}
	default:
		return nil, fmt.Errorf("occurrence: %q is not first, latest or nth", p.Occurrence)
	}
	if p.MaxGap < 0 {
		return nil, fmt.Errorf("max_gap must not be negative")
	}
	if p.MaxGap == 0 {
		p.MaxGap = scenario.Duration(700 * time.Millisecond)
	}
	if p.Metric == "" {
		p.Metric = "agent_speech_after_" + strings.ReplaceAll(p.After, ".", "_") + "_ms"
	}
	return &Speech{p: p, occ: timeline.Occurrence{Mode: p.Occurrence, N: p.Nth}}, nil
}

// Name implements oracle.Oracle.
func (o *Speech) Name() string {
	occ := o.p.Occurrence
	if occ == "" {
		occ = "first"
	}
	if occ == "nth" {
		occ = fmt.Sprintf("nth=%d", o.p.Nth)
	}
	return fmt.Sprintf("agent_speech(%s after %s, %s, >= %s)", o.p.Window.D(), o.p.After, occ, o.p.Gte.D())
}

// Evaluate implements oracle.Oracle.
func (o *Speech) Evaluate(in oracle.Input) result.OracleResult {
	recs := in.Records
	res := result.OracleResult{Name: o.Name(), Measured: map[string]any{"metric": o.p.Metric,
		"threshold_ms": float64(o.p.Gte.D().Microseconds()) / 1000}}
	sel := timeline.Select(timeline.Events(recs, o.p.After), o.occ)
	if len(sel) == 0 {
		res.Outcome = result.FAIL
		res.Reason = "missing_after_event: no " + o.p.After
		return res
	}
	from := sel[0].TNs
	to := from + o.p.Window.D().Nanoseconds()
	gap := o.p.MaxGap.D().Nanoseconds()
	var spoke int64
	starts := timeline.Events(recs, timeline.AgentResponseStarted)
	newReply := func(after, upTo int64) bool {
		for _, r := range starts {
			if r.TNs > after && r.TNs <= upTo {
				return true
			}
		}
		return false
	}
	var last int64 = -1 // end of the reply's latest interval
	for _, sp := range agentIntervals(recs) {
		switch {
		case last < 0 && sp.b <= from:
			continue // over before the event
		case last < 0 && sp.a > from+gap:
			// Nothing playing at the event: no reply to keep going.
		case last >= 0 && (sp.a-last > gap || newReply(last, sp.a)):
			// A new reply, not this one continuing.
		default:
			a, b := max(sp.a, from), min(sp.b, to)
			if b > a {
				spoke += b - a
			}
			last = sp.b
			continue
		}
		break
	}
	v := float64(spoke) / 1e6
	res.Measured["value_ms"] = v
	if spoke >= o.p.Gte.D().Nanoseconds() {
		res.Outcome = result.PASS
		return res
	}
	res.Outcome = result.FAIL
	res.Reason = fmt.Sprintf("agent spoke %.0fms of the %s after %s; want >= %s", v, o.p.Window.D(), o.p.After, o.p.Gte.D())
	return res
}

type interval struct{ a, b int64 }

// agentIntervals pairs agent.audio.started and agent.audio.stopped in
// order; one still open runs to the end of the recording.
func agentIntervals(recs []timeline.Record) []interval {
	var out []interval
	open := int64(-1)
	for _, r := range recs {
		if r.Kind != timeline.KindEvent {
			continue
		}
		switch r.Name {
		case timeline.AgentAudioStarted:
			if open < 0 {
				open = r.TNs
			}
		case timeline.AgentAudioStopped:
			if open >= 0 {
				out = append(out, interval{open, r.TNs})
				open = -1
			}
		}
	}
	if open >= 0 {
		out = append(out, interval{open, lastTNs(recs)})
	}
	return out
}
