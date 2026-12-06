package report

import (
	"strings"
	"testing"

	"github.com/tendant/rteval/core/result"
)

func TestConditions(t *testing.T) {
	sess := func(scenario, dir string, phone, amount bool, outcome result.Outcome) Session {
		o := func(ok bool) result.OracleResult {
			if ok {
				return result.OracleResult{Name: "state", Outcome: result.PASS}
			}
			return result.OracleResult{Name: "state", Outcome: result.FAIL}
		}
		s := Session{Scenario: scenario, Target: "zoom", Dir: "runs/" + dir, Outcome: outcome, VariantOf: "hearing-details",
			Oracles: []result.OracleResult{o(phone), o(amount), {Name: "no_error", Outcome: result.PASS}},
			Labels:  []string{"phone number", "amount", "no errors"}}
		if outcome == result.ERROR {
			s.Reason = "dial failed"
		}
		return s
	}
	sessions := []Session{
		// Run 1: the phone number is right everywhere; the amount is
		// misheard in noise.
		sess("hearing-clean", "1a", true, true, result.PASS),
		sess("hearing-phone", "1b", true, true, result.PASS),
		sess("hearing-noisy", "1c", true, false, result.FAIL),
		// Run 2: the phone line run broke, so run 2 counts in no "all".
		sess("hearing-clean", "2a", true, true, result.PASS),
		sess("hearing-phone", "2b", false, false, result.ERROR),
		sess("hearing-noisy", "2c", true, true, result.PASS),
	}
	cs := conditions(sessions, []string{"hearing-clean", "hearing-phone", "hearing-noisy"}, []string{"zoom"})
	if len(cs) != 1 {
		t.Fatalf("groups %d", len(cs))
	}
	c := cs[0]
	if strings.Join(c.Header, ",") != "clean,phone,noisy,all" || len(c.Rows) != 2 {
		t.Fatalf("header %v rows %d", c.Header, len(c.Rows))
	}
	got := map[string]string{}
	for _, r := range c.Rows {
		var cells []string
		for _, x := range r.Cells {
			cells = append(cells, x.Text)
		}
		got[r.Check] = strings.Join(cells, " ")
	}
	if got["phone number"] != "2/2 1/1 2/2 1/1" || got["amount"] != "2/2 1/1 1/2 0/1" {
		t.Errorf("rows %v", got)
	}
	// One scenario alone is not a group.
	if cs := conditions(sessions[:1], []string{"hearing-clean"}, []string{"zoom"}); len(cs) != 0 {
		t.Errorf("single condition grouped: %v", cs)
	}
}
