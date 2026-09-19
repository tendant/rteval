package oracle

import (
	"strings"
	"testing"

	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

type stub struct{ out result.Outcome }

func (s stub) Name() string { return "stub" }
func (s stub) Evaluate([]timeline.Record) result.OracleResult {
	return result.OracleResult{Outcome: s.out}
}

func TestRegistryBuildAndEvaluate(t *testing.T) {
	r := NewRegistry()
	r.Register("ok", func(scenario.Oracle) (Oracle, error) { return stub{result.PASS}, nil })
	r.Register("bad", func(scenario.Oracle) (Oracle, error) { return stub{result.FAIL}, nil })

	s := &scenario.Scenario{Oracles: []scenario.Oracle{{Kind: "ok"}, {Kind: "bad"}}}
	os, err := r.Build(s)
	if err != nil {
		t.Fatal(err)
	}
	res := EvaluateAll(os, nil)
	if len(res) != 2 || res[0].Name != "stub" || result.Summarize(res) != result.FAIL {
		t.Errorf("%+v", res)
	}

	_, err = r.Build(&scenario.Scenario{Oracles: []scenario.Oracle{{Kind: "nope"}}})
	if err == nil || !strings.Contains(err.Error(), "unknown oracle kind") {
		t.Errorf("got %v", err)
	}
}
