package report

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tendant/rteval/core/result"
)

// Variants of one task in different audio (variant_of: clean, phone,
// noisy) are scored together, as τ-Entity scores a spoken detail: per
// check, its rate in each condition, and how often it held in all of
// them, sessions paired by run order (benchmark B5).

type htmlConditions struct {
	Group   string
	Targets []string
	// Header is the condition columns under each target: the variants'
	// names (the group's own name left out of them), then "all".
	Header []string
	Span   int
	Rows   []htmlCondRow
}

type htmlCondRow struct {
	Check string
	Cells []htmlScoreCell // per target: one per condition, then all
}

func conditions(sessions []Session, scenarios, targets []string) []htmlConditions {
	// A group is a variant_of name; its members, the scenarios naming it
	// and the scenario of that name itself.
	groupOf := map[string]string{}
	for _, s := range sessions {
		if s.VariantOf != "" {
			groupOf[s.Scenario] = s.VariantOf
		}
	}
	members := map[string][]string{}
	var groups []string
	for _, name := range scenarios {
		g := groupOf[name]
		if g == "" {
			if !isGroup(groupOf, name) {
				continue
			}
			g = name
		}
		if members[g] == nil {
			groups = append(groups, g)
		}
		members[g] = append(members[g], name)
	}
	var out []htmlConditions
	for _, g := range groups {
		conds := members[g]
		if len(conds) < 2 {
			continue
		}
		c := htmlConditions{Group: g, Span: len(conds) + 1}
		for _, name := range conds {
			c.Header = append(c.Header, conditionName(g, name))
		}
		c.Header = append(c.Header, "all")
		present := map[string]bool{}
		for _, s := range sessions {
			if contains(conds, s.Scenario) {
				present[s.Target] = true
			}
		}
		for _, t := range targets {
			if present[t] {
				c.Targets = append(c.Targets, t)
			}
		}
		checks := conditionChecks(sessions, conds)
		for _, check := range checks {
			row := htmlCondRow{Check: check}
			for _, t := range c.Targets {
				// held[cond][i]: did the check hold in the i-th measured
				// session; nil when that session is not measured.
				held := make([][]*bool, len(conds))
				for ci, name := range conds {
					for _, s := range runOrder(sessions, name, t) {
						if v, _ := sessionVerdict(s); v == verdictNotMeasured {
							held[ci] = append(held[ci], nil)
							continue
						}
						h, ok := checkHeld(s, check)
						if !ok {
							held[ci] = append(held[ci], nil)
							continue
						}
						held[ci] = append(held[ci], &h)
					}
				}
				for ci := range conds {
					k, n := 0, 0
					for _, h := range held[ci] {
						if h != nil {
							n++
							if *h {
								k++
							}
						}
					}
					row.Cells = append(row.Cells, rateCell(k, n))
				}
				row.Cells = append(row.Cells, rateCell(allConditions(held)))
			}
			c.Rows = append(c.Rows, row)
		}
		out = append(out, c)
	}
	return out
}

func isGroup(groupOf map[string]string, name string) bool {
	for _, g := range groupOf {
		if g == name {
			return true
		}
	}
	return false
}

// conditionName is a variant's column heading: its name without the
// group's prefix ("hearing-phone" in hearing-details is "phone"; the
// group's own scenario is "default").
func conditionName(group, name string) string {
	if name == group {
		return "default"
	}
	for _, p := range []string{group + "-", strings.SplitN(group, "-", 2)[0] + "-"} {
		if strings.HasPrefix(name, p) {
			return strings.TrimPrefix(name, p)
		}
	}
	return name
}

// conditionChecks lists the checks the variants judge, by label (or
// oracle name), in the first variant's order. Run-health checks and
// advisory ones are left out: they do not say whether the agent heard.
func conditionChecks(sessions []Session, conds []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, name := range conds {
		for _, s := range sessions {
			if s.Scenario != name {
				continue
			}
			for i, o := range s.Oracles {
				key := checkKey(s, i)
				if o.Advisory || o.Name == "no_error" || seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, key)
			}
		}
	}
	return out
}

func checkKey(s Session, i int) string {
	if l := s.label(i); l != "" {
		return l
	}
	return s.Oracles[i].Name
}

func checkHeld(s Session, check string) (bool, bool) {
	for i, o := range s.Oracles {
		if checkKey(s, i) == check {
			return o.Outcome == result.PASS, true
		}
	}
	return false, false
}

// runOrder is a scenario's sessions on a target in the order they ran
// (run directories are named by start time).
func runOrder(sessions []Session, scenario, target string) []Session {
	var out []Session
	for _, s := range sessions {
		if s.Scenario == scenario && s.Target == target {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return filepath.Base(out[i].Dir) < filepath.Base(out[j].Dir) })
	return out
}

// allConditions counts the run indexes where the check held in every
// condition, over the indexes measured in all of them.
func allConditions(held [][]*bool) (k, n int) {
	if len(held) == 0 {
		return 0, 0
	}
	m := len(held[0])
	for _, h := range held[1:] {
		m = min(m, len(h))
	}
	for i := 0; i < m; i++ {
		all, measured := true, true
		for _, h := range held {
			if h[i] == nil {
				measured = false
				break
			}
			all = all && *h[i]
		}
		if measured {
			n++
			if all {
				k++
			}
		}
	}
	return k, n
}

func rateCell(k, n int) htmlScoreCell {
	if n == 0 {
		return htmlScoreCell{}
	}
	return htmlScoreCell{Text: fmt.Sprintf("%d/%d", k, n), Class: rateClass(k, n)}
}
