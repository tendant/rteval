package scenarios

import (
	"os"
	"strings"
	"testing"

	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/evaluator"
)

// TestScenarioDocsComplete: docs/scenarios.md, the reference for writing
// scenarios, names every step, check, event and capability the parser
// accepts, so adding one without documenting it fails here.
func TestScenarioDocsComplete(t *testing.T) {
	b, err := os.ReadFile("../docs/scenarios.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	check := func(what string, names []string) {
		for _, n := range names {
			if !strings.Contains(doc, "`"+n+"`") {
				t.Errorf("docs/scenarios.md does not document the %s `%s`", what, n)
			}
		}
	}
	check("step", scenario.StepKinds)
	check("check", evaluator.DefaultRegistry().Kinds())
	var events []string
	for e := range timeline.KnownEvents {
		events = append(events, e)
	}
	check("event", events)
	var caps []string
	for _, c := range capability.Known.Sorted() {
		caps = append(caps, string(c))
	}
	check("capability", caps)
}
