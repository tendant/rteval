package result

import "testing"

func TestSummarize(t *testing.T) {
	cases := []struct {
		name string
		in   []Outcome
		want Outcome
	}{
		{"empty", nil, PASS},
		{"all pass", []Outcome{PASS, PASS}, PASS},
		{"one fail", []Outcome{PASS, FAIL}, FAIL},
		{"error beats fail", []Outcome{FAIL, ERROR, PASS}, ERROR},
		{"skip is not pass", []Outcome{PASS, SKIP}, SKIP},
		{"fail beats skip", []Outcome{SKIP, FAIL}, FAIL},
	}
	for _, c := range cases {
		var ors []OracleResult
		for _, o := range c.in {
			ors = append(ors, OracleResult{Outcome: o})
		}
		if got := Summarize(ors); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

func TestExitCode(t *testing.T) {
	cases := []struct {
		name string
		in   []Outcome
		want int
	}{
		{"empty", nil, ExitOK},
		{"pass+skip", []Outcome{PASS, SKIP}, ExitOK},
		{"fail", []Outcome{PASS, FAIL}, ExitFail},
		{"error beats fail", []Outcome{FAIL, ERROR}, ExitError},
	}
	for _, c := range cases {
		var rs []ScenarioResult
		for _, o := range c.in {
			rs = append(rs, ScenarioResult{Outcome: o})
		}
		if got := ExitCode(rs); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
}

func TestSummarizeIgnoresAdvisory(t *testing.T) {
	got := Summarize([]OracleResult{{Outcome: PASS}, {Outcome: FAIL, Advisory: true}, {Outcome: ERROR, Advisory: true}})
	if got != PASS {
		t.Errorf("got %s", got)
	}
	if Summarize([]OracleResult{{Outcome: FAIL}, {Outcome: PASS, Advisory: true}}) != FAIL {
		t.Error("a non-advisory FAIL still fails")
	}
}
