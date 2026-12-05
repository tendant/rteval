package latency

import (
	"strings"
	"testing"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/timeline"
)

func TestAgentSpeech(t *testing.T) {
	const doc = "agent_speech: {after: user.audio.started, occurrence: latest, window: 3s, gte: 2s, metric: talk_ms}"
	const (
		us, ue = timeline.UserAudioStarted, timeline.UserAudioEnded
		as, ae = timeline.AgentAudioStarted, timeline.AgentAudioStopped
	)
	cases := []struct {
		name string
		recs []timeline.Record
		want result.Outcome
		ms   float64
	}{
		// Keeps talking through the backchannel at 2000, with a 400 ms
		// pause between sentences: 3000 - 400 = 2600 ms.
		{"talks on", recsAt(us, 0, ue, 1500, as, 1600, us, 2000, ue, 2400, ae, 3500, as, 3900, ae, 9000), result.PASS, 2600},
		// Yields 300 ms after the backchannel.
		{"yields", recsAt(us, 0, ue, 1500, as, 1600, us, 2000, ae, 2300, ue, 2400), result.FAIL, 300},
		// Yields, then answers the backchannel after a 1.5 s gap: the new
		// reply is not credited, only the 300 ms before yielding.
		{"yields then answers", recsAt(us, 0, ue, 1500, as, 1600, us, 2000, ae, 2300, ue, 2400, as, 3800, ae, 6000), result.FAIL, 300},
		// A sentence pause just when the sound starts: the reply resumes
		// within max_gap and counts from there (2300 to 5000).
		{"in a pause", recsAt(us, 0, as, 1000, ae, 1900, us, 2000, ue, 2400, as, 2300, ae, 9000), result.PASS, 2700},
		// Yields, and a new reply starts 400 ms later, inside max_gap: the
		// target's agent.response.started marks it as new.
		{"fast new reply", recsAt(us, 0, as, 1000, us, 2000, ae, 2100, ue, 2300, timeline.AgentResponseStarted, 2480, as, 2500, ae, 9000), result.FAIL, 100},
		// Nothing playing when the sound starts.
		{"silent", recsAt(us, 0, as, 500, ae, 1000, us, 2000, ue, 2400, as, 3500, ae, 9000), result.FAIL, 0},
		// Audio still playing when the recording ends at 4500: 2500.
		{"open at end", recsAt(us, 0, as, 1600, us, 2000, ue, 4500), result.PASS, 2500},
	}
	for _, c := range cases {
		o, err := NewSpeech(decl(t, doc))
		if err != nil {
			t.Fatal(err)
		}
		r := o.Evaluate(oracle.Input{Records: c.recs})
		if r.Outcome != c.want || r.Measured["value_ms"] != c.ms || r.Measured["metric"] != "talk_ms" {
			t.Errorf("%s: got %s %v %q, want %s %v ms", c.name, r.Outcome, r.Measured, r.Reason, c.want, c.ms)
		}
		if c.want == result.FAIL && !strings.Contains(r.Reason, "want >= 2s") {
			t.Errorf("%s: reason %q", c.name, r.Reason)
		}
	}
	for _, bad := range []string{
		"agent_speech: {after: vendor.x, window: 3s, gte: 2s}",
		"agent_speech: {after: user.audio.started, gte: 2s}",
		"agent_speech: {after: user.audio.started, window: 1s, gte: 2s}",
		"agent_speech: {after: user.audio.started, window: 3s, gte: 2s, occurrence: all}",
		"agent_speech: {after: user.audio.started, window: 3s, gte: 2s, max_gap: -1s}",
	} {
		if _, err := NewSpeech(decl(t, bad)); err == nil {
			t.Errorf("expected error for %s", bad)
		}
	}
}
