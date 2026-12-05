package report

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/core/metrics"
	"github.com/tendant/rteval/core/result"
)

func TestReliability(t *testing.T) {
	aggs := []Aggregate{
		{Scenario: "a", Target: "live", Runs: 10, Outcomes: map[result.Outcome]int{result.PASS: 9, result.FAIL: 1},
			Censored: map[string][]float64{"response_latency_ms": {6658}, "eot_detection_ms": {6658}},
			Metrics:  metrics.Set{"usage_audio_seconds": metrics.Summarize([]float64{10, 10, 10, 10, 10, 10, 10, 10, 10, 10})}},
		{Scenario: "b", Target: "live", Runs: 10, Outcomes: map[result.Outcome]int{result.PASS: 9, result.ERROR: 1},
			Metrics: metrics.Set{"usage_audio_seconds": metrics.Summarize([]float64{5, 5, 5, 5, 5, 5, 5, 5, 5, 5})}},
		{Scenario: "a", Target: "zoom", Runs: 10, Outcomes: map[result.Outcome]int{result.PASS: 10}},
	}
	rs := ReliabilityFromAggregates(aggs, []string{"live", "zoom"})
	if len(rs) != 2 {
		t.Fatalf("got %d rows", len(rs))
	}
	live, zoom := rs[0], rs[1]
	// A session censored on two metrics is one session that never answered.
	if live.Sessions != 20 || live.Errors != 1 || live.NoAnswer != 1 || live.BilledText() != "7.5 s/session" {
		t.Errorf("live: %+v %q", live, live.BilledText())
	}
	if live.ErrorText() != "1 (5%)" || zoom.ErrorText() != "0" || zoom.BilledText() != "not reported" {
		t.Errorf("texts: %q %q %q", live.ErrorText(), zoom.ErrorText(), zoom.BilledText())
	}
	var buf bytes.Buffer
	writeReliability(&buf, rs)
	for _, want := range []string{"no answer", "1 (5%)", "7.5 s/session", "not reported"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("text lacks %q:\n%s", want, buf.String())
		}
	}

	// From sessions, billed audio is also per minute of session.
	sessions := []Session{
		{Target: "live", Outcome: result.PASS, Billed: true, BilledS: 20, Length: 30 * time.Second},
		{Target: "live", Outcome: result.FAIL, Billed: true, BilledS: 10, Length: 30 * time.Second,
			Oracles: []result.OracleResult{{Name: "latency", Outcome: result.FAIL, Measured: map[string]any{result.AtLeastKey: 6000.0}}}},
	}
	r := ReliabilityFromSessions(sessions, []string{"live", "zoom"})
	if len(r) != 1 || r[0].NoAnswer != 1 || r[0].BilledText() != "15 s/session, 30 s per session minute" {
		t.Errorf("sessions: %+v %q", r, r[0].BilledText())
	}
}
