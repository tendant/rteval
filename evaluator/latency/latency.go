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
// first to-event recorded after it.
package latency

import (
	"fmt"
	"strings"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

// Kind is the oracle kind.
const Kind = "latency"

// Register adds the oracle to r.
func Register(r *oracle.Registry) { r.Register(Kind, New) }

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
	if len(froms) == 0 {
		res.Outcome = result.FAIL
		res.Reason = "missing_from_event: no " + o.p.From + " matching occurrence " + o.occText()
		return res
	}
	var values []float64
	worst := -1.0
	for _, f := range froms {
		to, ok := timeline.FirstAfter(recs, o.p.To, f.TNs)
		if !ok {
			res.Outcome = result.FAIL
			res.Reason = fmt.Sprintf("missing_to_event: no %s after %s at t=%dms", o.p.To, o.p.From, f.TNs/1e6)
			return res
		}
		v := float64(to.TNs-f.TNs) / 1e6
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
	op := "<"
	if !strict {
		op = "<="
	}
	res.Reason = fmt.Sprintf("%.1fms is not %s %.1fms", worst, op, thr)
	return res
}
