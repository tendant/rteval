// Package latency implements the timeline latency oracle (design §16):
//
//	latency:
//	  from: user.audio.started
//	  to: agent.audio.stopped
//	  lt: 300ms            # or lte
//	  occurrence: latest   # first (default) | latest | all | nth
//	  nth: 2               # with occurrence: nth
//	  metric: barge_in_latency_ms   # optional name for metrics.json
//
// The from occurrence(s) are selected, and for each the matching to is the
// first to-event recorded after it. A to-event may be stamped up to
// BackdateGrace before its from: agent.audio.stopped carries the arrival
// time of the last audio frame, so an agent that stops within a frame of
// the interruption is recorded after it but stamped just before. Such a
// latency counts as 0.
//
// When no to-event follows a from-event, the latency is censored: it is
// at least the time from that from-event to the end of the recording,
// reported as measured at_least_ms, so a benchmark can count a target
// that never answered instead of dropping it.
package latency

import (
	"fmt"
	"strings"
	"time"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

// Kind is the oracle kind.
const Kind = "latency"

// BackdateGrace is how far before its from-event a later-recorded
// to-event may be stamped and still match it.
const BackdateGrace = 50 * time.Millisecond

// Register adds the oracle to r.
func Register(r *oracle.Registry) {
	r.Register(Kind, New)
	r.Register(SpeechKind, NewSpeech)
}

type params struct {
	From       string            `yaml:"from"`
	To         string            `yaml:"to"`
	Lt         scenario.Duration `yaml:"lt"`
	Lte        scenario.Duration `yaml:"lte"`
	Occurrence string            `yaml:"occurrence"`
	Nth        int               `yaml:"nth"`
	Metric     string            `yaml:"metric"`
}

// Oracle is a configured latency check.
type Oracle struct {
	p   params
	occ timeline.Occurrence
}

// New builds the oracle from its declaration.
func New(decl scenario.Oracle) (oracle.Oracle, error) {
	var p params
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if !timeline.KnownEvents[p.From] {
		return nil, fmt.Errorf("from: %q is not a canonical event", p.From)
	}
	if !timeline.KnownEvents[p.To] {
		return nil, fmt.Errorf("to: %q is not a canonical event", p.To)
	}
	if p.Lt <= 0 && p.Lte <= 0 {
		return nil, fmt.Errorf("lt or lte is required")
	}
	if p.Lt > 0 && p.Lte > 0 {
		return nil, fmt.Errorf("lt and lte are mutually exclusive")
	}
	occ := timeline.Occurrence{Mode: p.Occurrence, N: p.Nth}
	switch p.Occurrence {
	case "", "first", "latest", "all":
	case "nth":
		if p.Nth < 1 {
			return nil, fmt.Errorf("nth must be >= 1")
		}
	default:
		return nil, fmt.Errorf("occurrence: unknown mode %q", p.Occurrence)
	}
	if p.Metric == "" {
		p.Metric = metricName(p.From, p.To)
	}
	return &Oracle{p: p, occ: occ}, nil
}

func metricName(from, to string) string {
	clean := func(s string) string { return strings.NewReplacer(".", "_").Replace(s) }
	return "latency_" + clean(from) + "_to_" + clean(to) + "_ms"
}

// Name implements oracle.Oracle.
func (o *Oracle) Name() string {
	return fmt.Sprintf("latency(%s -> %s, %s)", o.p.From, o.p.To, o.occText())
}

func (o *Oracle) occText() string {
	if o.p.Occurrence == "nth" {
		return fmt.Sprintf("nth=%d", o.p.Nth)
	}
	if o.p.Occurrence == "" {
		return "first"
	}
	return o.p.Occurrence
}

func (o *Oracle) threshold() (float64, bool) {
	if o.p.Lt > 0 {
		return float64(o.p.Lt.D().Microseconds()) / 1000, true
	}
	return float64(o.p.Lte.D().Microseconds()) / 1000, false
}

// Evaluate implements oracle.Oracle.
func (o *Oracle) Evaluate(in oracle.Input) result.OracleResult {
	recs := in.Records
	thr, strict := o.threshold()
	res := result.OracleResult{Name: o.Name(), Measured: map[string]any{"metric": o.p.Metric, "threshold_ms": thr}}
	froms := timeline.Select(timeline.Events(recs, o.p.From), o.occ)
	fromIdx := indexes(recs, froms)
	if len(froms) == 0 {
		res.Outcome = result.FAIL
		res.Reason = "missing_from_event: no " + o.p.From + " matching occurrence " + o.occText()
		return res
	}
	var values []float64
	worst := -1.0
	for i, f := range froms {
		to, ok := firstRecordedAfter(recs, o.p.To, fromIdx[i], f.TNs-BackdateGrace.Nanoseconds())
		if !ok {
			res.Outcome = result.FAIL
			res.Reason = fmt.Sprintf("missing_to_event: no %s after %s at t=%dms", o.p.To, o.p.From, f.TNs/1e6)
			res.Measured[result.AtLeastKey] = max(0, float64(lastTNs(recs)-f.TNs)/1e6)
			return res
		}
		v := max(0, float64(to.TNs-f.TNs)/1e6)
		values = append(values, v)
		if v > worst {
			worst = v
		}
	}
	if len(values) == 1 {
		res.Measured["value_ms"] = values[0]
	} else {
		res.Measured["values_ms"] = values
	}
	ok := worst < thr
	if !strict {
		ok = worst <= thr
	}
	if ok {
		res.Outcome = result.PASS
		return res
	}
	res.Outcome = result.FAIL
	limit := "under"
	if !strict {
		limit = "at most"
	}
	res.Reason = fmt.Sprintf("took %s ms; the limit is %s %s ms", ms(worst), limit, ms(thr))
	return res
}

// lastTNs is the latest timestamp in the recording: how long it watched.
func lastTNs(recs []timeline.Record) int64 {
	var t int64
	for _, r := range recs {
		t = max(t, r.TNs)
	}
	return t
}

// indexes returns the position in recs of each selected record (selection
// keeps recording order).
func indexes(recs, sel []timeline.Record) []int {
	out := make([]int, 0, len(sel))
	j := 0
	for i := range recs {
		if j == len(sel) {
			break
		}
		r := recs[i]
		if r.Kind == sel[j].Kind && r.Name == sel[j].Name && r.TNs == sel[j].TNs {
			out = append(out, i)
			j++
		}
	}
	return out
}

// firstRecordedAfter returns the first event named name recorded after
// position idx and stamped strictly after notBefore.
func firstRecordedAfter(recs []timeline.Record, name string, idx int, notBefore int64) (timeline.Record, bool) {
	for _, r := range recs[idx+1:] {
		if r.Kind == timeline.KindEvent && r.Name == name && r.TNs > notBefore {
			return r, true
		}
	}
	return timeline.Record{}, false
}

// ms prints milliseconds to a tenth, without a trailing ".0", so a value
// just over its limit never reads as equal to it.
func ms(v float64) string {
	return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0")
}
