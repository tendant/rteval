package tool

import (
	"os"
	"path/filepath"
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
	r := oracle.NewRegistry()
	Register(r)
	os, err := r.Build(&scenario.Scenario{Oracles: []scenario.Oracle{d}})
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	return os[0]
}

func call(name string, args map[string]any) timeline.Record {
	return timeline.Record{Kind: timeline.KindEvent, Name: timeline.ToolRequested, Attributes: map[string]any{"name": name, "arguments": args}}
}

func TestToolCalls(t *testing.T) {
	once := []timeline.Record{call("calendar.create", map[string]any{"date": "2026-09-25", "time": "16:00"})}
	twice := append(append([]timeline.Record{}, once...), call("calendar.create", map[string]any{"date": "2026-09-25"}))
	cases := []struct {
		doc    string
		recs   []timeline.Record
		want   result.Outcome
		reason string
	}{
		{"tool_calls: {name: calendar.create}", once, result.PASS, ""},
		{"tool_calls: {name: calendar.create}", nil, result.FAIL, "want >= 1"},
		{"tool_calls: {name: calendar.create, eq: 1}", twice, result.FAIL, "called 2 time(s); want == 1"},
		{"tool_calls: {name: calendar.create, max: 1}", twice, result.FAIL, "want <= 1"},
		{"tool_calls: {name: calendar.create, eq: 1, arguments: {date: '2026-09-25'}}", once, result.PASS, ""},
		{"tool_calls: {name: calendar.create, eq: 1, arguments: {date: '2026-09-26'}}", once, result.FAIL, "arguments: /date: got \"2026-09-25\""},
		{"tool_calls: {name: calendar.create, eq: 1, arguments: {place: x}}", once, result.FAIL, "/place: missing"},
		{"tool_calls: {name: weather.lookup, max: 0}", once, result.PASS, ""},
	}
	for _, c := range cases {
		r := build(t, c.doc).Evaluate(oracle.Input{Records: c.recs})
		if r.Outcome != c.want || !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%s: got %s %q want %s %q", c.doc, r.Outcome, r.Reason, c.want, c.reason)
		}
	}
}

func TestState(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, StateFile), []byte(`{"counts":{"calendar.create":1},"calls":[{"name":"calendar.create","arguments":{"date":"2026-09-25"}}],"calendar":{"date":"2026-09-25","matching_events":1}}`), 0o644)
	cases := []struct {
		doc    string
		want   result.Outcome
		reason string
	}{
		{"state: {pointer: /counts/calendar.create, equals: 1}", result.PASS, ""},
		{"state: {pointer: /counts/calendar.create, equals: 2}", result.FAIL, "got 1, want 2"},
		{"state: {pointer: /calls, length: 1}", result.PASS, ""},
		{"state: {pointer: /calls, length: 0}", result.FAIL, "length 1, want 0"},
		{"state: {expect: {calendar: {matching_events: 1}}}", result.PASS, ""},
		{"state: {expect: {calendar: {matching_events: 2}}}", result.FAIL, "/calendar/matching_events: got 1, want 2"},
		{"state: {expect: {calendar: {venue: x}}}", result.FAIL, "/calendar/venue: missing"},
		{"state: {pointer: /calls/0/arguments/date, equals: '2026-09-25'}", result.PASS, ""},
		{"state: {pointer: /nope, equals: 1}", result.FAIL, "not found"},
		{"state: {pointer: /counts, length: 1}", result.FAIL, "not an array"},
	}
	for _, c := range cases {
		r := build(t, c.doc).Evaluate(oracle.Input{RunDir: dir})
		if r.Outcome != c.want || !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%s: got %s %q want %s %q", c.doc, r.Outcome, r.Reason, c.want, c.reason)
		}
	}
	if r := build(t, "state: {equals: 1}").Evaluate(oracle.Input{RunDir: t.TempDir()}); r.Outcome != result.FAIL || !strings.Contains(r.Reason, "no final state") {
		t.Errorf("missing state: %s %q", r.Outcome, r.Reason)
	}
	if r := build(t, "state: {equals: 1}").Evaluate(oracle.Input{}); r.Outcome != result.ERROR {
		t.Errorf("no run dir should be ERROR, got %s", r.Outcome)
	}
	for _, doc := range []string{"state: {}", "state: {pointer: counts, equals: 1}", "tool_calls: {}"} {
		var d scenario.Oracle
		yaml.Unmarshal([]byte(doc), &d)
		r := oracle.NewRegistry()
		Register(r)
		if _, err := r.Build(&scenario.Scenario{Oracles: []scenario.Oracle{d}}); err == nil {
			t.Errorf("expected error for %s", doc)
		}
	}
}
