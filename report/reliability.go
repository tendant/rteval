package report

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/tendant/rteval/core/result"
)

// Reliability is what a target cost and how often it worked, over every
// session of a report (benchmark B6, docs/benchmark-priorities.md):
//
//   - Errors are runs that went wrong (ERROR): a broken run, which in a
//     benchmark invalidates it;
//   - NoAnswer are runs where an agent event a check waited for never
//     came (a censored measurement): a result about the target, counted
//     as a lower bound in the figures;
//   - BilledS is the billed audio the target reported (usage), when it
//     reports any; SessionS the sessions' wall time, for a per-minute rate.
type Reliability struct {
	Target             string
	Sessions, Errors   int
	NoAnswer           int
	BilledS, SessionS  float64
	Billed, HaveLength bool
}

// ReliabilityFromAggregates computes it from aggregates alone (a
// benchmark keeps censored values; billed usage is per run).
func ReliabilityFromAggregates(aggs []Aggregate, targets []string) []Reliability {
	by := map[string]*Reliability{}
	for _, t := range targets {
		by[t] = &Reliability{Target: t}
	}
	for _, a := range aggs {
		r := by[a.Target]
		if r == nil {
			continue
		}
		r.Sessions += a.Runs
		r.Errors += a.Outcomes[result.ERROR]
		most := 0 // a session censored on several metrics counts once
		for _, vs := range a.Censored {
			most = max(most, len(vs))
		}
		r.NoAnswer += most
		if u, ok := a.Metrics["usage_audio_seconds"]; ok && u.Count > 0 {
			r.Billed = true
			r.BilledS += u.Sum
		}
	}
	return ordered(by, targets)
}

// ReliabilityFromSessions computes it from the run directories, which
// also give session length.
func ReliabilityFromSessions(sessions []Session, targets []string) []Reliability {
	by := map[string]*Reliability{}
	for _, t := range targets {
		by[t] = &Reliability{Target: t, HaveLength: true}
	}
	for _, s := range sessions {
		r := by[s.Target]
		if r == nil {
			continue
		}
		r.Sessions++
		if s.Outcome == result.ERROR {
			r.Errors++
		}
		for _, o := range s.Oracles {
			if neverAnswered(o) {
				r.NoAnswer++
				break
			}
		}
		if s.Billed {
			r.Billed = true
			r.BilledS += s.BilledS
		}
		r.SessionS += s.Length.Seconds()
	}
	return ordered(by, targets)
}

func ordered(by map[string]*Reliability, targets []string) []Reliability {
	var out []Reliability
	for _, t := range targets {
		if r := by[t]; r != nil && r.Sessions > 0 {
			out = append(out, *r)
		}
	}
	return out
}

// Rates in words, shared by the text and HTML reports.

func (r Reliability) ErrorText() string    { return countRate(r.Errors, r.Sessions) }
func (r Reliability) NoAnswerText() string { return countRate(r.NoAnswer, r.Sessions) }

// BilledText is billed audio per session, and per minute of session when
// lengths are known; "not reported" when the target reports no usage.
func (r Reliability) BilledText() string {
	if !r.Billed {
		return "not reported"
	}
	s := fmt.Sprintf("%s s/session", one(r.BilledS/float64(r.Sessions)))
	if r.HaveLength && r.SessionS > 0 {
		s += fmt.Sprintf(", %s s per session minute", one(r.BilledS/r.SessionS*60))
	}
	return s
}

func countRate(k, n int) string {
	if k == 0 {
		return "0"
	}
	return fmt.Sprintf("%d (%s%%)", k, one(float64(k)*100/float64(n)))
}

// one formats with at most one decimal: 7.5, 30, 0.4.
func one(v float64) string { return strconv.FormatFloat(round1(v), 'f', -1, 64) }

// neverAnswered reports whether a check waited for an agent event that
// never came: censored (at_least_ms), or, in runs from before censoring
// was recorded, a missing_to_event reason.
func neverAnswered(o result.OracleResult) bool {
	if _, ok := o.Measured[result.AtLeastKey]; ok {
		return true
	}
	return strings.HasPrefix(o.Reason, "missing_to_event")
}

// writeReliability prints the table under a text benchmark report.
func writeReliability(w io.Writer, rs []Reliability) {
	if len(rs) == 0 {
		return
	}
	tw := 8
	for _, r := range rs {
		tw = max(tw, len(r.Target))
	}
	fmt.Fprintf(w, "\n%-*s  %8s  %-10s  %-12s  %s\n", tw, "target", "sessions", "errors", "no answer", "billed audio")
	for _, r := range rs {
		fmt.Fprintf(w, "%-*s  %8d  %-10s  %-12s  %s\n", tw, r.Target, r.Sessions, r.ErrorText(), r.NoAnswerText(), r.BilledText())
	}
	fmt.Fprintln(w, strings.TrimSpace(`
errors: sessions that could not run (not counted against the agent; fix and rerun). no answer: the agent never did something a check waited for (counted as at least the time waited).`))
}
