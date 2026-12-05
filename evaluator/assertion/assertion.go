// Package assertion implements structural and timeline oracles that need
// no thresholds (design §16):
//
//   - no_error                                   # no `error` event recorded
//   - event_exists: {event: asr.final}            # at least one
//   - count: {event: tool.requested, eq: 1}       # eq | min | max
//   - count: {event: user.reply, eq: 1, attrs: {id: correct_time}}
//     (attrs restricts both to events whose attributes equal these)
//   - count: {event: agent.audio.started, eq: 0,
//     between: {from: user.audio.started, to: user.audio.ended}}
//     (between counts only events stamped after the first from and before
//     the first to that follows it; the agent did not cut the user off)
//   - event_order: {events: [vad.eot, agent.audio.started]}
package assertion

import (
	"fmt"
	"sort"
	"strings"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

// Oracle kinds.
const (
	KindNoError     = "no_error"
	KindEventExists = "event_exists"
	KindCount       = "count"
	KindEventOrder  = "event_order"
)

// Register adds all assertion oracles to r.
func Register(r *oracle.Registry) {
	r.Register(KindNoError, newNoError)
	r.Register(KindEventExists, newEventExists)
	r.Register(KindCount, newCount)
	r.Register(KindEventOrder, newEventOrder)
}

// --- no_error ---

type noError struct{}

func newNoError(scenario.Oracle) (oracle.Oracle, error) { return noError{}, nil }

func (noError) Name() string { return KindNoError }

func (noError) Evaluate(in oracle.Input) result.OracleResult {
	recs := in.Records
	errs := timeline.Events(recs, timeline.Error)
	res := result.OracleResult{Name: KindNoError, Outcome: result.PASS, Measured: map[string]any{"errors": len(errs)}}
	if len(errs) > 0 {
		res.Outcome = result.FAIL
		first := errs[0]
		res.Reason = fmt.Sprintf("%d error event(s); first at t=%dms: %v %v", len(errs), first.TNs/1e6, first.Attributes["code"], first.Attributes["message"])
	}
	return res
}

// --- count / event_exists ---

type countParams struct {
	Event string `yaml:"event"`
	Eq    *int   `yaml:"eq"`
	Min   *int   `yaml:"min"`
	Max   *int   `yaml:"max"`
	// Attrs restricts matching to events whose attributes equal these
	// values (compared as text, so `turn: 2` matches an int or a string).
	Attrs map[string]any `yaml:"attrs"`
	// Between restricts matching to a window: after the first From event
	// and before the first To event stamped after it (the end of the
	// recording when there is none).
	Between *window `yaml:"between"`
}

type window struct {
	From string `yaml:"from"`
	To   string `yaml:"to"`
}

// bounds returns the window in ns; ok is false when From never occurred.
func (w *window) bounds(recs []timeline.Record) (from, to int64, ok bool) {
	starts := timeline.Events(recs, w.From)
	if len(starts) == 0 {
		return 0, 0, false
	}
	from, to = starts[0].TNs, int64(1<<62)
	for _, r := range timeline.Events(recs, w.To) {
		if r.TNs > from {
			to = r.TNs
			break
		}
	}
	return from, to, true
}

func (p countParams) matching(recs []timeline.Record) int {
	lo, hi := int64(-1<<62), int64(1<<62)
	if p.Between != nil {
		var ok bool
		if lo, hi, ok = p.Between.bounds(recs); !ok {
			return 0
		}
	}
	n := 0
	for _, r := range timeline.Events(recs, p.Event) {
		if r.TNs <= lo || r.TNs >= hi {
			continue
		}
		ok := true
		for k, want := range p.Attrs {
			got, present := r.Attributes[k]
			if !present || fmt.Sprint(got) != fmt.Sprint(want) {
				ok = false
				break
			}
		}
		if ok {
			n++
		}
	}
	return n
}

func (p countParams) subject() string {
	if p.Between != nil {
		return p.attrSubject() + " between " + p.Between.From + " and " + p.Between.To
	}
	return p.attrSubject()
}

func (p countParams) attrSubject() string {
	if len(p.Attrs) == 0 {
		return p.Event
	}
	keys := make([]string, 0, len(p.Attrs))
	for k := range p.Attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var kv []string
	for _, k := range keys {
		kv = append(kv, fmt.Sprintf("%s=%v", k, p.Attrs[k]))
	}
	return p.Event + "{" + strings.Join(kv, ",") + "}"
}

func (p countParams) checkWindow() error {
	if p.Between == nil {
		return nil
	}
	for _, e := range []string{p.Between.From, p.Between.To} {
		if !timeline.KnownEvents[e] {
			return fmt.Errorf("between: %q is not a canonical event", e)
		}
	}
	return nil
}

type count struct {
	kind string
	p    countParams
}

func newEventExists(decl scenario.Oracle) (oracle.Oracle, error) {
	var p countParams
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if !timeline.KnownEvents[p.Event] {
		return nil, fmt.Errorf("event: %q is not a canonical event", p.Event)
	}
	if p.Min == nil {
		one := 1
		p.Min = &one
	}
	if err := p.checkWindow(); err != nil {
		return nil, err
	}
	return &count{kind: KindEventExists, p: p}, nil
}

func newCount(decl scenario.Oracle) (oracle.Oracle, error) {
	var p countParams
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if !timeline.KnownEvents[p.Event] {
		return nil, fmt.Errorf("event: %q is not a canonical event", p.Event)
	}
	if p.Eq == nil && p.Min == nil && p.Max == nil {
		return nil, fmt.Errorf("one of eq, min, max is required")
	}
	if err := p.checkWindow(); err != nil {
		return nil, err
	}
	return &count{kind: KindCount, p: p}, nil
}

func (c *count) Name() string {
	var parts []string
	if c.p.Eq != nil {
		parts = append(parts, fmt.Sprintf("== %d", *c.p.Eq))
	}
	if c.p.Min != nil {
		parts = append(parts, fmt.Sprintf(">= %d", *c.p.Min))
	}
	if c.p.Max != nil {
		parts = append(parts, fmt.Sprintf("<= %d", *c.p.Max))
	}
	return fmt.Sprintf("%s(%s %s)", c.kind, c.p.subject(), strings.Join(parts, ", "))
}

func (c *count) Evaluate(in oracle.Input) result.OracleResult {
	recs := in.Records
	n := c.p.matching(recs)
	res := result.OracleResult{Name: c.Name(), Outcome: result.PASS, Measured: map[string]any{"count": n}}
	var why []string
	if c.p.Eq != nil && n != *c.p.Eq {
		why = append(why, fmt.Sprintf("want == %d", *c.p.Eq))
	}
	if c.p.Min != nil && n < *c.p.Min {
		why = append(why, fmt.Sprintf("want >= %d", *c.p.Min))
	}
	if c.p.Max != nil && n > *c.p.Max {
		why = append(why, fmt.Sprintf("want <= %d", *c.p.Max))
	}
	if len(why) > 0 {
		res.Outcome = result.FAIL
		res.Reason = fmt.Sprintf("%s occurred %d time(s); %s", c.p.subject(), n, strings.Join(why, ", "))
	}
	return res
}

// --- event_order ---

type orderParams struct {
	Events []string `yaml:"events"`
}

type eventOrder struct{ p orderParams }

func newEventOrder(decl scenario.Oracle) (oracle.Oracle, error) {
	var p orderParams
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if len(p.Events) < 2 {
		return nil, fmt.Errorf("events: at least two events are required")
	}
	for _, e := range p.Events {
		if !timeline.KnownEvents[e] {
			return nil, fmt.Errorf("events: %q is not a canonical event", e)
		}
	}
	return &eventOrder{p: p}, nil
}

func (o *eventOrder) Name() string { return "event_order(" + strings.Join(o.p.Events, " -> ") + ")" }

// Evaluate checks that each event has an occurrence after the previous
// matched occurrence (a subsequence match on first-fit occurrences).
func (o *eventOrder) Evaluate(in oracle.Input) result.OracleResult {
	recs := in.Records
	res := result.OracleResult{Name: o.Name(), Outcome: result.PASS}
	var after int64 = -1
	for i, name := range o.p.Events {
		r, ok := timeline.FirstAfter(recs, name, after)
		if !ok {
			res.Outcome = result.FAIL
			if i == 0 {
				res.Reason = fmt.Sprintf("%s never occurred", name)
			} else {
				res.Reason = fmt.Sprintf("%s did not occur after %s (t=%dms)", name, o.p.Events[i-1], after/1e6)
			}
			return res
		}
		after = r.TNs
	}
	return res
}
