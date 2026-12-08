package asr

import (
	"strings"
	"testing"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
	"gopkg.in/yaml.v3"
)

func TestNormalizeAndAlnum(t *testing.T) {
	if got := Normalize("  Transfer $1,520.35 to Account 493817!  "); got != "transfer 1 520 35 to account 493817" {
		t.Errorf("%q", got)
	}
	if got := Normalize("don't stop"); got != "don't stop" {
		t.Errorf("%q", got)
	}
	for _, in := range []string{"at 3 PM.", "at 3 p.m.", "at 3 P.M.", "at 3 p. m."} {
		if got := Normalize(in); got != "at 3 pm" {
			t.Errorf("Normalize(%q) = %q, want \"at 3 pm\"", in, got)
		}
	}
	if got := Normalize("a map, a m.o., 9 a.m"); got != "a map a m o 9 am" {
		t.Errorf("%q", got)
	}
	if Alnum("$1,520.35") != "152035" || Alnum("4 9 3 8 1 7") != "493817" {
		t.Error("alnum")
	}
}

func TestLevenshtein(t *testing.T) {
	cases := []struct {
		ref, hyp string
		ops      EditOps
	}{
		{"a b c", "a b c", EditOps{}},
		{"a b c", "a x c", EditOps{Sub: 1}},
		{"a b c", "a c", EditOps{Del: 1}},
		{"a b c", "a b x c", EditOps{Ins: 1}},
		{"a b c d", "b c x", EditOps{Sub: 1, Del: 1}},
		{"", "a b", EditOps{Ins: 2}},
		{"a b", "", EditOps{Del: 2}},
	}
	for _, c := range cases {
		if got := Levenshtein(strings.Fields(c.ref), strings.Fields(c.hyp)); got != c.ops {
			t.Errorf("%q -> %q: got %+v want %+v", c.ref, c.hyp, got, c.ops)
		}
	}
	if Rate(EditOps{Sub: 1}, 4) != 0.25 || Rate(EditOps{}, 0) != 0 || Rate(EditOps{Ins: 1}, 0) != 1 {
		t.Error("rate")
	}
}

func build(t *testing.T, doc string) oracle.Oracle {
	t.Helper()
	var d scenario.Oracle
	if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	r := oracle.NewRegistry()
	Register(r)
	os, err := r.Build(&scenario.Scenario{Oracles: []scenario.Oracle{d}})
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	return os[0]
}

func final(text string, ms int64) timeline.Record {
	return timeline.Record{Kind: timeline.KindEvent, Name: timeline.ASRFinal, TNs: ms * 1e6, Attributes: map[string]any{"text": text}}
}

func TestOracles(t *testing.T) {
	const ref = "Transfer $1,520.35 to account 493817."
	exact := []timeline.Record{final(ref, 100)}
	wrongAmount := []timeline.Record{final("Transfer $1,250.35 to account 493817.", 100)}
	dropped := []timeline.Record{final("Transfer 1520.35 to account", 100)}
	twoFinals := []timeline.Record{final("Transfer $1,520.35", 100), final("to account 493817.", 200)}

	cases := []struct {
		doc    string
		recs   []timeline.Record
		want   result.Outcome
		reason string
	}{
		{"wer: {reference: '" + ref + "', lt: 0.1}", exact, result.PASS, ""},
		{"wer: {reference: '" + ref + "', lt: 0.1}", nil, result.FAIL, "missing_transcript"},
		// "$1,520.35" normalises to 3 tokens; one swapped token of 7 = 0.143.
		{"wer: {reference: '" + ref + "', lt: 0.1}", wrongAmount, result.FAIL, "wer 0.143 is not < 0.100"},
		{"wer: {reference: '" + ref + "', lte: 0.143}", wrongAmount, result.PASS, ""},
		{"wer: {reference: '" + ref + "', lt: 0.1, source: concat}", twoFinals, result.PASS, ""},
		{"wer: {reference: '" + ref + "', lt: 0.1}", twoFinals, result.FAIL, "hypothesis: \"to account 493817.\""},
		{"cer: {reference: '" + ref + "', lt: 0.05}", exact, result.PASS, ""},
		{"cer: {reference: '" + ref + "', lt: 0.05}", wrongAmount, result.FAIL, "cer"},
		{"entities: {expect: ['$1,520.35', '4 9 3 8 1 7']}", exact, result.PASS, ""},
		{"entities: {expect: ['$1,520.35', '493817']}", wrongAmount, result.FAIL, "missing: [$1,520.35]"},
		{"entities: {expect: ['$1,520.35', '493817'], max_missing: 1}", wrongAmount, result.PASS, ""},
		{"entities: {expect: ['1520.35', '493817']}", dropped, result.FAIL, "missing: [493817]"},
		{"entities: {expect: ['493817']}", nil, result.FAIL, "missing_transcript"},
		{"entities: {expect: ['493817'], event: translation.completed}", []timeline.Record{{Kind: timeline.KindEvent, Name: timeline.TranslationCompleted, Attributes: map[string]any{"text": "Konto 493817"}}}, result.PASS, ""},
		{"entities: {expect: ['493817'], event: translation.completed}", exact, result.FAIL, "missing_transcript: no translation.completed"},
	}
	for _, c := range cases {
		r := build(t, c.doc).Evaluate(oracle.Input{Records: c.recs})
		if r.Outcome != c.want || !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%s: got %s %q (measured %v) want %s %q", c.doc, r.Outcome, r.Reason, r.Measured, c.want, c.reason)
		}
	}
}

func TestBuildErrors(t *testing.T) {
	r := oracle.NewRegistry()
	Register(r)
	for _, doc := range []string{
		"wer: {lt: 0.1}",
		"wer: {reference: x}",
		"wer: {reference: x, lt: 0.1, lte: 0.2}",
		"wer: {reference: x, lt: 0.1, source: sometimes}",
		"entities: {}",
		"entities: {expect: ['$$$']}",
		"entities: {expect: ['x'], event: vendor.thing}",
		"wer: {reference: x, lt: 0.1, event: nope}",
	} {
		var d scenario.Oracle
		if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Build(&scenario.Scenario{Oracles: []scenario.Oracle{d}}); err == nil {
			t.Errorf("expected error for %s", doc)
		}
	}
}
