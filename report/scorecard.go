package report

import (
	"fmt"
	"sort"
	"strings"

	"github.com/tendant/rteval/core/result"
)

// A scenario's checks say what a good agent does. In the report a check
// that does not hold is a finding about the agent, not a broken run, so
// sessions are sorted three ways instead of PASS/FAIL:
//
//   - showed: every check held: the agent did what the scenario asks;
//   - did not: the run was sound and a check did not hold;
//   - not measured: the run itself went wrong (ERROR, an error event, or
//     the stimulus never happened), so it says nothing about the agent.
//
// The CLI and exit codes keep PASS/FAIL: there an unmet expectation must
// still fail CI.
const (
	verdictShowed      = "showed"
	verdictDidNot      = "did not"
	verdictNotMeasured = "not measured"
)

// sessionVerdict classifies a session; problems explain a "not measured".
func sessionVerdict(s Session) (string, []string) {
	var problems []string
	if s.Outcome == result.ERROR {
		problems = append(problems, nonEmpty(s.Reason, "the run did not complete"))
	}
	for _, o := range s.Oracles {
		if o.Outcome == result.FAIL || o.Outcome == result.ERROR {
			if healthCheck(o) {
				problems = append(problems, o.Reason)
			}
		}
	}
	if len(problems) > 0 || s.Outcome == result.SKIP {
		return verdictNotMeasured, problems
	}
	for _, o := range s.Oracles {
		if !o.Advisory && (o.Outcome == result.FAIL || o.Outcome == result.ERROR) {
			return verdictDidNot, nil
		}
	}
	return verdictShowed, nil
}

// healthCheck reports whether a failed check is about the run rather
// than the agent: the target reported an error, or the event the check
// measures from never happened (the runner's own stimulus).
func healthCheck(o result.OracleResult) bool {
	return o.Name == "no_error" ||
		strings.HasPrefix(o.Reason, "missing_from_event") ||
		strings.HasPrefix(o.Reason, "missing_after_event")
}

func nonEmpty(s, def string) string {
	if s != "" {
		return s
	}
	return def
}

// verdictClass is the badge style for a verdict.
func verdictClass(v string) string {
	switch v {
	case verdictShowed:
		return "rate-hi"
	case verdictDidNot:
		return "rate-lo"
	}
	return "outcome-skip"
}

// rateClass shades a k/n cell: how often the good behaviour was seen.
func rateClass(k, n int) string {
	switch {
	case n == 0:
		return "outcome-skip"
	case k*5 >= n*4: // >= 80%
		return "rate-hi"
	case k*3 > n: // > 33%
		return "rate-mid"
	}
	return "rate-lo"
}

// --- scorecard: one row per scenario, how often each target showed it ---

type htmlScorecard struct {
	Targets []string
	Rows    []htmlScoreRow
}

type htmlScoreRow struct {
	Scenario, Behavior string
	Cells              []htmlScoreCell
}

type htmlScoreCell struct {
	Text, Class, Metric, Note string
}

func scorecard(sessions []Session, scenarios, targets []string) *htmlScorecard {
	present := map[string]bool{}
	for _, s := range sessions {
		present[s.Target] = true
	}
	sc := &htmlScorecard{}
	for _, t := range targets {
		if present[t] {
			sc.Targets = append(sc.Targets, t)
		}
	}
	for _, name := range scenarios {
		row := htmlScoreRow{Scenario: name, Behavior: behavior(sessions, name)}
		any := false
		for _, t := range sc.Targets {
			var showed, measured, broken int
			var metric string
			var values []float64
			for _, s := range sessions {
				if s.Scenario != name || s.Target != t {
					continue
				}
				any = true
				v, _ := sessionVerdict(s)
				switch v {
				case verdictNotMeasured:
					broken++
					continue
				case verdictShowed:
					showed++
				}
				measured++
				if m, val, ok := keyMetric(s); ok {
					metric = m
					values = append(values, val)
				}
			}
			cell := htmlScoreCell{Text: "–", Class: "outcome-skip"}
			if measured > 0 {
				cell = htmlScoreCell{Text: fmt.Sprintf("%d/%d", showed, measured), Class: rateClass(showed, measured)}
			}
			if len(values) > 0 {
				cell.Metric = fmt.Sprintf("median %s ms", num(round1(median(values))))
				cell.Note = metric
			}
			if broken > 0 {
				cell.Note = strings.TrimSpace(cell.Note + fmt.Sprintf(" · %d not measured", broken))
			}
			row.Cells = append(row.Cells, cell)
		}
		if any {
			sc.Rows = append(sc.Rows, row)
		}
	}
	if len(sc.Rows) == 0 {
		return nil
	}
	return sc
}

// behavior is the scenario's good behaviour in a few words (its
// `behavior:`), or its name.
func behavior(sessions []Session, scenario string) string {
	for _, s := range sessions {
		if s.Scenario == scenario && s.Behavior != "" {
			return s.Behavior
		}
	}
	return ""
}

// keyMetric is the session's first named measurement (an oracle's
// metric with a value), the figure a scorecard cell shows next to the
// rate.
func keyMetric(s Session) (string, float64, bool) {
	for _, o := range s.Oracles {
		name, _ := o.Measured["metric"].(string)
		if v, ok := o.Measured["value_ms"].(float64); ok && name != "" {
			return name, v, true
		}
	}
	return "", 0, false
}

func median(vs []float64) float64 {
	c := append([]float64(nil), vs...)
	sort.Float64s(c)
	n := len(c)
	if n%2 == 1 {
		return c[n/2]
	}
	return (c[n/2-1] + c[n/2]) / 2
}

// --- run health: what went wrong with the runs themselves ---

type htmlHealth struct {
	Sessions int
	Problems []htmlHealthItem
}

type htmlHealthItem struct {
	Scenario, Target, Dir, Reason string
}

func health(sessions []Session) *htmlHealth {
	h := &htmlHealth{Sessions: len(sessions)}
	for _, s := range sessions {
		if v, problems := sessionVerdict(s); v == verdictNotMeasured {
			h.Problems = append(h.Problems, htmlHealthItem{Scenario: s.Scenario, Target: s.Target, Dir: s.Dir,
				Reason: nonEmpty(strings.Join(problems, "; "), "skipped: the target lacks a capability the scenario needs")})
		}
	}
	return h
}
