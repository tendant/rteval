// Package asr implements reference oracles for speech recognition
// (design §17, §18):
//
//   - wer: {reference: "...", lt: 0.1}          # word error rate
//   - cer: {reference: "...", lt: 0.05}         # character error rate
//   - entities: {expect: ["$1,520.35", "493817"]}   # entity fidelity
//
// The hypothesis is the `text` attribute of the latest asr.final event
// (`source: concat` joins every occurrence instead; `event:
// translation.completed` reads another text-carrying event, so the same
// oracles judge translations). References are normalised with Normalize;
// entities are compared with Alnum.
package asr

import (
	"fmt"
	"strings"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

// Oracle kinds.
const (
	KindWER      = "wer"
	KindCER      = "cer"
	KindEntities = "entities"
)

// Register adds the ASR oracles to r.
func Register(r *oracle.Registry) {
	r.Register(KindWER, func(d scenario.Oracle) (oracle.Oracle, error) { return newRate(KindWER, d) })
	r.Register(KindCER, func(d scenario.Oracle) (oracle.Oracle, error) { return newRate(KindCER, d) })
	r.Register(KindEntities, newEntities)
}

// Hypothesis extracts the text under test from a timeline: the `text`
// attribute of the given event (default asr.final), latest occurrence or
// all concatenated.
func Hypothesis(recs []timeline.Record, source, event string) (string, bool) {
	if event == "" {
		event = timeline.ASRFinal
	}
	finals := timeline.Events(recs, event)
	if len(finals) == 0 {
		return "", false
	}
	text := func(r timeline.Record) string { t, _ := r.Attributes["text"].(string); return t }
	if source == "concat" {
		var parts []string
		for _, r := range finals {
			parts = append(parts, text(r))
		}
		return strings.Join(parts, " "), true
	}
	return text(finals[len(finals)-1]), true
}

// --- wer / cer ---

type rateParams struct {
	Reference string   `yaml:"reference"`
	Lt        *float64 `yaml:"lt"`
	Lte       *float64 `yaml:"lte"`
	Source    string   `yaml:"source"`
	Event     string   `yaml:"event"`
	Metric    string   `yaml:"metric"`
}

type rate struct {
	kind string
	p    rateParams
}

func newRate(kind string, decl scenario.Oracle) (oracle.Oracle, error) {
	var p rateParams
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Reference) == "" {
		return nil, fmt.Errorf("reference is required")
	}
	if p.Lt == nil && p.Lte == nil {
		return nil, fmt.Errorf("lt or lte is required")
	}
	if p.Lt != nil && p.Lte != nil {
		return nil, fmt.Errorf("lt and lte are mutually exclusive")
	}
	if p.Source != "" && p.Source != "latest" && p.Source != "concat" {
		return nil, fmt.Errorf("source: unknown %q (latest|concat)", p.Source)
	}
	if p.Event != "" && !timeline.KnownEvents[p.Event] {
		return nil, fmt.Errorf("event: %q is not a canonical event", p.Event)
	}
	if p.Metric == "" {
		p.Metric = kind
	}
	return &rate{kind: kind, p: p}, nil
}

func (o *rate) Name() string {
	thr, strict := o.threshold()
	op := "<"
	if !strict {
		op = "<="
	}
	return fmt.Sprintf("%s(%s %.3f)", o.kind, op, thr)
}

func (o *rate) threshold() (float64, bool) {
	if o.p.Lt != nil {
		return *o.p.Lt, true
	}
	return *o.p.Lte, false
}

func (o *rate) Evaluate(in oracle.Input) result.OracleResult {
	recs := in.Records
	res := result.OracleResult{Name: o.Name(), Measured: map[string]any{"metric": o.p.Metric}}
	hyp, ok := Hypothesis(recs, o.p.Source, o.p.Event)
	if !ok {
		res.Outcome = result.FAIL
		res.Reason = "missing_transcript: no " + eventName(o.p.Event) + " event"
		return res
	}
	var ops EditOps
	var refLen int
	switch o.kind {
	case KindWER:
		ref, h := Words(o.p.Reference), Words(hyp)
		ops, refLen = Levenshtein(ref, h), len(ref)
	default:
		ref, h := []rune(Normalize(o.p.Reference)), []rune(Normalize(hyp))
		ops, refLen = Levenshtein(ref, h), len(ref)
	}
	r := Rate(ops, refLen)
	res.Measured["value"] = r
	res.Measured["substitutions"] = ops.Sub
	res.Measured["deletions"] = ops.Del
	res.Measured["insertions"] = ops.Ins
	res.Measured["reference_len"] = refLen
	res.Measured["hypothesis"] = hyp
	thr, strict := o.threshold()
	pass := r < thr
	if !strict {
		pass = r <= thr
	}
	if pass {
		res.Outcome = result.PASS
		return res
	}
	res.Outcome = result.FAIL
	op := "<"
	if !strict {
		op = "<="
	}
	res.Reason = fmt.Sprintf("%s %.3f is not %s %.3f (S=%d D=%d I=%d over %d); hypothesis: %q",
		o.kind, r, op, thr, ops.Sub, ops.Del, ops.Ins, refLen, hyp)
	return res
}

// --- entities ---

type entitiesParams struct {
	Expect []string `yaml:"expect"`
	Source string   `yaml:"source"`
	Event  string   `yaml:"event"`
	// MaxMissing tolerates this many absent entities (default 0).
	MaxMissing int `yaml:"max_missing"`
}

type entities struct{ p entitiesParams }

func newEntities(decl scenario.Oracle) (oracle.Oracle, error) {
	var p entitiesParams
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if len(p.Expect) == 0 {
		return nil, fmt.Errorf("expect: at least one entity is required")
	}
	for _, e := range p.Expect {
		if Alnum(e) == "" {
			return nil, fmt.Errorf("expect: %q has no letters or digits", e)
		}
	}
	if p.Event != "" && !timeline.KnownEvents[p.Event] {
		return nil, fmt.Errorf("event: %q is not a canonical event", p.Event)
	}
	return &entities{p: p}, nil
}

func (o *entities) Name() string { return fmt.Sprintf("entities(%d expected)", len(o.p.Expect)) }

// Evaluate checks each expected entity appears, as a contiguous
// alphanumeric run, in the hypothesis. This catches the dangerous case
// where WER is low but a number or ID is wrong (design §18).
func (o *entities) Evaluate(in oracle.Input) result.OracleResult {
	recs := in.Records
	res := result.OracleResult{Name: o.Name(), Measured: map[string]any{"metric": "entity_error_rate"}}
	hyp, ok := Hypothesis(recs, o.p.Source, o.p.Event)
	if !ok {
		res.Outcome = result.FAIL
		res.Reason = "missing_transcript: no " + eventName(o.p.Event) + " event"
		return res
	}
	key := Alnum(hyp)
	var missing []string
	for _, e := range o.p.Expect {
		if !strings.Contains(key, Alnum(e)) {
			missing = append(missing, e)
		}
	}
	res.Measured["value"] = float64(len(missing)) / float64(len(o.p.Expect))
	res.Measured["missing"] = missing
	res.Measured["hypothesis"] = hyp
	if len(missing) <= o.p.MaxMissing {
		res.Outcome = result.PASS
		return res
	}
	res.Outcome = result.FAIL
	res.Reason = fmt.Sprintf("%d of %d entities missing: %v; hypothesis: %q", len(missing), len(o.p.Expect), missing, hyp)
	return res
}

func eventName(event string) string {
	if event == "" {
		return timeline.ASRFinal
	}
	return event
}
