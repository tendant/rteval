package judge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tendant/rteval/artifact"
	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
	"gopkg.in/yaml.v3"
)

type fakeJudge struct {
	answer string
	err    error
	prompt string
}

func (f *fakeJudge) Identity() map[string]string {
	return map[string]string{"target": "fake", "model": "m1"}
}
func (f *fakeJudge) Ask(_ context.Context, p string) (string, error) {
	f.prompt = p
	return f.answer, f.err
}

func build(t *testing.T, doc string) *judgeOracle {
	t.Helper()
	var d scenario.Oracle
	if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	o, err := newJudge(d)
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	return o.(*judgeOracle)
}

func conversation() []timeline.Record {
	ev := func(name string, attrs map[string]any) timeline.Record {
		return timeline.Record{Kind: timeline.KindEvent, Name: name, Attributes: attrs}
	}
	return []timeline.Record{
		ev(timeline.UserAudioStarted, map[string]any{"text": "Tell me about San Francisco."}),
		ev(timeline.AgentText, map[string]any{"text": "San Fran", "final": false}),
		ev(timeline.AgentText, map[string]any{"text": "cisco began as a mission.", "final": false}),
		ev(timeline.UserAudioStarted, nil),
		ev(timeline.UserAudioEnded, nil),
		ev(timeline.AgentText, map[string]any{"text": "New York began as New Amsterdam.", "final": true}),
	}
}

const doc = "judge: {id: switched_city, rubric: 'The agent switches to New York.'}"

func TestJudgeVerdicts(t *testing.T) {
	cases := []struct {
		answer  string
		err     error
		want    result.Outcome
		reason  string
		blocked bool
	}{
		{`{"verdict":"pass","score":0.9,"reason":"it switched"}`, nil, result.PASS, "it switched", false},
		{"Sure:\n```json\n{\"verdict\": \"FAIL\", \"score\": 0.2, \"reason\": \"kept going\"}\n```", nil, result.FAIL, "kept going", false},
		{"looks fine to me", nil, result.ERROR, "no JSON object", false},
		{`{"verdict":"maybe","score":0.5}`, nil, result.ERROR, "not pass or fail", false},
		{"", errors.New("401"), result.ERROR, "judge: 401", false},
	}
	for _, c := range cases {
		f := &fakeJudge{answer: c.answer, err: c.err}
		r := build(t, doc).Evaluate(oracle.Input{Records: conversation(), Judge: f})
		if r.Outcome != c.want || !strings.Contains(r.Reason, c.reason) || !r.Advisory {
			t.Errorf("%q: got %s %q advisory=%v", c.answer, r.Outcome, r.Reason, r.Advisory)
		}
	}
	f := &fakeJudge{answer: `{"verdict":"pass","score":1,"reason":"ok"}`}
	r := build(t, doc).Evaluate(oracle.Input{Records: conversation(), Judge: f})
	for _, want := range []string{"The agent switches to New York.", "User: Tell me about San Francisco.\nAgent: San Francisco began as a mission.\nUser: [audio]\nAgent: New York began as New Amsterdam."} {
		if !strings.Contains(f.prompt, want) {
			t.Errorf("prompt missing %q:\n%s", want, f.prompt)
		}
	}
	if r.Measured["metric"] != "judge_switched_city" || r.Measured["value"] != 1.0 || r.Measured["model"] != "m1" || r.Measured["prompt_sha"] == "" {
		t.Errorf("%+v", r.Measured)
	}
	if b := build(t, "judge: {id: x, rubric: r, blocking: true}").Evaluate(oracle.Input{Judge: f}); b.Advisory {
		t.Error("blocking judge must not be advisory")
	}
}

func TestJudgeSkipsAndReuses(t *testing.T) {
	o := build(t, doc)
	dir := t.TempDir()
	if r := o.Evaluate(oracle.Input{Records: conversation(), RunDir: dir}); r.Outcome != result.SKIP {
		t.Fatalf("no judge: %s", r.Outcome)
	}
	// A stored verdict from the original run is reused offline.
	judged := o.Evaluate(oracle.Input{Records: conversation(), Judge: &fakeJudge{answer: `{"verdict":"fail","score":0,"reason":"no"}`}})
	b, _ := json.Marshal(result.ScenarioResult{Oracles: []result.OracleResult{judged}})
	if err := os.WriteFile(filepath.Join(dir, artifact.ResultFile), b, 0o644); err != nil {
		t.Fatal(err)
	}
	r := o.Evaluate(oracle.Input{Records: conversation(), RunDir: dir})
	if r.Outcome != result.FAIL || r.Measured["reused"] != true || r.Reason != "no" {
		t.Errorf("%+v", r)
	}
	// A reworded rubric is a different question: the old verdict is not reused.
	other := build(t, "judge: {id: switched_city, rubric: 'Something else.'}")
	if r := other.Evaluate(oracle.Input{Records: conversation(), RunDir: dir}); r.Outcome != result.SKIP {
		t.Errorf("reworded rubric reused a verdict: %+v", r)
	}
}

func TestBuildErrors(t *testing.T) {
	for doc, want := range map[string]string{
		"judge: {id: Bad-Id, rubric: r}": "lower-case",
		"judge: {id: ok}":                "rubric is required",
	} {
		var d scenario.Oracle
		yaml.Unmarshal([]byte(doc), &d)
		if _, err := newJudge(d); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", doc, err)
		}
	}
}
