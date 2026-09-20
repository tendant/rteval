package text

import (
	"strings"
	"testing"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
	"gopkg.in/yaml.v3"
)

func build(t *testing.T, doc string) oracle.Oracle {
	t.Helper()
	var d scenario.Oracle
	if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	o, err := New(d)
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	return o
}

func TestTextMatch(t *testing.T) {
	recs := []timeline.Record{{Kind: timeline.KindEvent, Name: timeline.TranslationCompleted, Attributes: map[string]any{"text": "Wo ist der Bahnhof?"}}}
	cases := []struct {
		doc    string
		recs   []timeline.Record
		want   result.Outcome
		reason string
	}{
		{"text_match: {expect: 'wo ist der bahnhof'}", recs, result.PASS, ""},
		{"text_match: {expect: 'Wo ist der Bahnhof?', mode: exact}", recs, result.PASS, ""},
		{"text_match: {expect: 'wo ist der bahnhof', mode: exact}", recs, result.FAIL, "exact mismatch"},
		{"text_match: {expect: 'Bahnhof', mode: contains}", recs, result.PASS, ""},
		{"text_match: {expect: 'Flughafen', mode: contains}", recs, result.FAIL, "contains mismatch"},
		{"text_match: {expect: 'x'}", nil, result.FAIL, "missing_text"},
		{"text_match: {expect: 'x', event: asr.final}", recs, result.FAIL, "missing_text: no asr.final"},
	}
	for _, c := range cases {
		r := build(t, c.doc).Evaluate(oracle.Input{Records: c.recs})
		if r.Outcome != c.want || !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%s: got %s %q want %s %q", c.doc, r.Outcome, r.Reason, c.want, c.reason)
		}
	}
	for _, doc := range []string{"text_match: {}", "text_match: {expect: x, mode: fuzzy}", "text_match: {expect: x, event: vendor.thing}"} {
		var d scenario.Oracle
		yaml.Unmarshal([]byte(doc), &d)
		if _, err := New(d); err == nil {
			t.Errorf("expected error for %s", doc)
		}
	}
}

func TestTranscript(t *testing.T) {
	recs := []timeline.Record{
		{Kind: timeline.KindEvent, Name: timeline.ASRPartial, Attributes: map[string]any{"text": "What is"}},
		{Kind: timeline.KindEvent, Name: timeline.ASRPartial, Attributes: map[string]any{"text": " the weather"}},
	}
	build := func(doc string) oracle.Oracle {
		var d scenario.Oracle
		yaml.Unmarshal([]byte(doc), &d)
		o, err := newTranscript(d)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	r := build("transcript: {event: asr.partial}").Evaluate(oracle.Input{Records: recs})
	if r.Outcome != result.PASS || r.Measured["output"] != "What is the weather" {
		t.Errorf("%+v", r)
	}
	if r := build("transcript").Evaluate(oracle.Input{Records: recs}); r.Outcome != result.FAIL {
		t.Errorf("asr.final absent should FAIL: %+v", r)
	}
	if r := build("transcript: {optional: true}").Evaluate(oracle.Input{}); r.Outcome != result.PASS {
		t.Errorf("optional should PASS: %+v", r)
	}
}
