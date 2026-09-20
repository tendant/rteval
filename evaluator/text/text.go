// Package text implements reference oracles on text output, primarily for
// translation (design §17):
//
//	text_match:
//	  expect: "Wo ist der Bahnhof?"
//	  mode: normalized        # normalized (default) | exact | contains
//	  event: translation.completed   # default; any text-carrying event
//	  source: latest          # latest | concat
//
// normalized compares after lowercasing and stripping punctuation;
// contains checks the normalised expectation appears in the normalised
// output. For numbers, names and IDs that must survive translation, use
// the entities oracle with `event: translation.completed`.
package text

import (
	"fmt"
	"strings"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/evaluator/asr"
)

// Kind is the oracle kind.
const Kind = "text_match"

// Register adds the text oracles to r.
func Register(r *oracle.Registry) {
	r.Register(Kind, New)
	r.Register(KindTranscript, newTranscript)
}

type params struct {
	Expect string `yaml:"expect"`
	Mode   string `yaml:"mode"`
	Event  string `yaml:"event"`
	Source string `yaml:"source"`
}

// Oracle is a configured text check.
type Oracle struct{ p params }

// New builds the oracle from its declaration.
func New(decl scenario.Oracle) (oracle.Oracle, error) {
	var p params
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Expect) == "" {
		return nil, fmt.Errorf("expect is required")
	}
	switch p.Mode {
	case "":
		p.Mode = "normalized"
	case "normalized", "exact", "contains":
	default:
		return nil, fmt.Errorf("mode: unknown %q (normalized|exact|contains)", p.Mode)
	}
	if p.Event == "" {
		p.Event = timeline.TranslationCompleted
	}
	if !timeline.KnownEvents[p.Event] {
		return nil, fmt.Errorf("event: %q is not a canonical event", p.Event)
	}
	if p.Source != "" && p.Source != "latest" && p.Source != "concat" {
		return nil, fmt.Errorf("source: unknown %q (latest|concat)", p.Source)
	}
	return &Oracle{p: p}, nil
}

// Name implements oracle.Oracle.
func (o *Oracle) Name() string { return fmt.Sprintf("text_match(%s, %s)", o.p.Mode, o.p.Event) }

// Evaluate implements oracle.Oracle.
func (o *Oracle) Evaluate(in oracle.Input) result.OracleResult {
	res := result.OracleResult{Name: o.Name(), Measured: map[string]any{}}
	got, ok := asr.Hypothesis(in.Records, o.p.Source, o.p.Event)
	if !ok {
		res.Outcome = result.FAIL
		res.Reason = "missing_text: no " + o.p.Event + " event"
		return res
	}
	res.Measured["output"] = got
	var match bool
	switch o.p.Mode {
	case "exact":
		match = got == o.p.Expect
	case "contains":
		match = strings.Contains(asr.Normalize(got), asr.Normalize(o.p.Expect))
	default:
		match = asr.Normalize(got) == asr.Normalize(o.p.Expect)
	}
	if match {
		res.Outcome = result.PASS
		return res
	}
	res.Outcome = result.FAIL
	res.Reason = fmt.Sprintf("%s mismatch: got %q, expected %q", o.p.Mode, got, o.p.Expect)
	return res
}

// --- transcript ---

// KindTranscript is the oracle that surfaces the text a target produced
// (transcript, translation, or the agent's own words when the target
// reports them). It PASSes when the event exists and puts the text in
// Measured["output"]; with `optional: true` it never fails, so a report can
// show what was heard without asserting on it.
const KindTranscript = "transcript"

type transcriptParams struct {
	Event    string `yaml:"event"`
	Optional bool   `yaml:"optional"`
}

type transcript struct{ p transcriptParams }

func newTranscript(decl scenario.Oracle) (oracle.Oracle, error) {
	var p transcriptParams
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if p.Event == "" {
		p.Event = timeline.ASRFinal
	}
	if !timeline.KnownEvents[p.Event] {
		return nil, fmt.Errorf("event: %q is not a canonical event", p.Event)
	}
	return &transcript{p: p}, nil
}

func (o *transcript) Name() string { return "transcript(" + o.p.Event + ")" }

func (o *transcript) Evaluate(in oracle.Input) result.OracleResult {
	res := result.OracleResult{Name: o.Name(), Outcome: result.PASS, Measured: map[string]any{}}
	text, ok := asr.Hypothesis(in.Records, "concat", o.p.Event)
	if !ok {
		if o.p.Optional {
			res.Measured["output"] = ""
			return res
		}
		res.Outcome = result.FAIL
		res.Reason = "no " + o.p.Event + " produced"
		return res
	}
	res.Measured["output"] = strings.Join(strings.Fields(text), " ")
	return res
}
