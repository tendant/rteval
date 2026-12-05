package report

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/timeline"
)

// Session is one run read back from its directory: what each check found
// and what happened, for the report's per-session view.
type Session struct {
	Scenario, Target, Dir string
	Outcome               result.Outcome
	Oracles               []result.OracleResult
	Records               []timeline.Record
}

// LoadSessions reads the run directories behind aggs. A run directory is
// looked up as recorded, then next to src (an archived benchmark keeps
// its runs beside bench.json while run_dirs still name runs/). Runs that
// cannot be found are left out: the report still has the aggregates.
func LoadSessions(src string, aggs []Aggregate) []Session {
	base := src
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		base = filepath.Dir(src)
	}
	var out []Session
	for _, a := range aggs {
		for _, d := range a.RunDirs {
			dir := d
			if _, err := os.Stat(filepath.Join(dir, "result.json")); err != nil {
				dir = filepath.Join(base, filepath.Base(d))
			}
			s, err := loadSession(dir)
			if err != nil {
				continue
			}
			out = append(out, s)
		}
	}
	return out
}

func loadSession(dir string) (Session, error) {
	r, err := readResult(filepath.Join(dir, "result.json"))
	if err != nil {
		return Session{}, err
	}
	s := Session{Scenario: r.Scenario, Target: r.Target, Dir: dir, Outcome: r.Outcome, Oracles: r.Oracles}
	f, err := os.Open(filepath.Join(dir, "timeline.jsonl"))
	if err == nil {
		s.Records, _ = timeline.ReadAll(f)
		f.Close()
	}
	return s, nil
}

// --- checks: each oracle's PASS count per target ---

type htmlChecks struct {
	Targets []string
	Rows    []htmlCheckRow
}

type htmlCheckRow struct {
	Name     string
	Advisory bool
	Cells    []htmlCell
	Reasons  []string // distinct failure reasons, for the row's note
}

func checkTable(sessions []Session, scenario string, targets []string) *htmlChecks {
	type tally struct{ pass, n int }
	var names []string
	seen := map[string]bool{}
	advisory := map[string]bool{}
	count := map[string]*tally{} // name \x00 target
	reasons := map[string][]string{}
	var ts []string
	tseen := map[string]bool{}
	for _, s := range sessions {
		if s.Scenario != scenario {
			continue
		}
		if !tseen[s.Target] {
			tseen[s.Target] = true
		}
		for _, o := range s.Oracles {
			if !seen[o.Name] {
				seen[o.Name] = true
				names = append(names, o.Name)
			}
			advisory[o.Name] = advisory[o.Name] || o.Advisory
			k := o.Name + "\x00" + s.Target
			if count[k] == nil {
				count[k] = &tally{}
			}
			if o.Outcome == result.SKIP {
				continue
			}
			count[k].n++
			if o.Outcome == result.PASS {
				count[k].pass++
			} else if o.Reason != "" && !contains(reasons[o.Name], s.Target+": "+o.Reason) && len(reasons[o.Name]) < 5 {
				reasons[o.Name] = append(reasons[o.Name], s.Target+": "+o.Reason)
			}
		}
	}
	for _, t := range targets {
		if tseen[t] {
			ts = append(ts, t)
		}
	}
	if len(names) == 0 {
		return nil
	}
	out := &htmlChecks{Targets: ts}
	for _, n := range names {
		row := htmlCheckRow{Name: n, Advisory: advisory[n], Reasons: reasons[n]}
		for _, t := range ts {
			c := count[n+"\x00"+t]
			if c == nil || c.n == 0 {
				row.Cells = append(row.Cells, htmlCell{Text: "–", Class: "outcome-skip"})
				continue
			}
			cls := "outcome-pass"
			if c.pass < c.n {
				cls = "outcome-fail"
			}
			row.Cells = append(row.Cells, htmlCell{Text: fmt.Sprintf("%d/%d pass", c.pass, c.n), Class: cls})
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// --- per-session timeline ---

type htmlSession struct {
	Target, Dir, Outcome, Class string
	Failed                      []string
	Chart                       template.HTML
}

type htmlSessionGroup struct {
	Target   string
	Open     bool
	Sessions []htmlSession
}

func sessionGroups(sessions []Session, scenario string, targets []string) []htmlSessionGroup {
	var out []htmlSessionGroup
	for _, t := range targets {
		g := htmlSessionGroup{Target: t}
		for _, s := range sessions {
			if s.Scenario != scenario || s.Target != t {
				continue
			}
			hs := htmlSession{Target: t, Dir: s.Dir, Outcome: string(s.Outcome), Class: "outcome-" + strings.ToLower(string(s.Outcome)),
				Chart: sessionChart(s.Records)}
			for _, o := range s.Oracles {
				if o.Outcome == result.FAIL || o.Outcome == result.ERROR {
					hs.Failed = append(hs.Failed, o.Name+": "+o.Reason)
				}
			}
			g.Sessions = append(g.Sessions, hs)
		}
		if len(g.Sessions) > 0 {
			g.Open = len(g.Sessions) <= 5
			out = append(out, g)
		}
	}
	return out
}

// lane is one row of a session chart: intervals between a start and an
// end event, paired in order.
type lane struct {
	label, start, end, class string
}

var sessionLanes = []lane{
	{"user audio sent", timeline.UserAudioStarted, timeline.UserAudioEnded, "s0"},
	{"target hears speech", timeline.VADSpeechStarted, timeline.VADSpeechEnded, "s5"},
	{"agent audio heard", timeline.AgentAudioStarted, timeline.AgentAudioStopped, "s1"},
}

// marker is a point event drawn on the events row.
type marker struct {
	event, label, shape, class string
}

var sessionMarkers = []marker{
	{timeline.VADEOT, "end of turn (target, dashed line)", "tri", "s3"},
	{timeline.AgentResponseStarted, "reply started", "dot", "s2"},
	{timeline.AgentResponseCancelled, "reply cancelled", "x", "s4"},
	{timeline.ToolRequested, "tool requested", "sq", "s0"},
	{timeline.Error, "error", "x", "s1"},
}

// sessionChart draws a session as lanes of intervals over time, with the
// target's own events as markers, so what the checks judged can be seen:
// who spoke when, when the target decided the turn was over, and whether
// a reply was started and then cancelled.
func sessionChart(recs []timeline.Record) template.HTML {
	if len(recs) == 0 {
		return ""
	}
	var end int64
	for _, r := range recs {
		if r.Kind == timeline.KindEvent {
			end = max(end, r.TNs)
		}
	}
	if end <= 0 {
		return ""
	}
	hiS := math.Ceil(float64(end) / 1e9)
	type span struct{ a, b int64 }
	spans := make([][]span, len(sessionLanes))
	for i, l := range sessionLanes {
		var open int64 = -1
		for _, r := range recs {
			if r.Kind != timeline.KindEvent {
				continue
			}
			switch r.Name {
			case l.start:
				if open < 0 {
					open = r.TNs
				}
			case l.end:
				if open >= 0 {
					spans[i] = append(spans[i], span{open, r.TNs})
					open = -1
				}
			}
		}
		if open >= 0 {
			spans[i] = append(spans[i], span{open, end})
		}
	}
	var lanes []int
	for i := range sessionLanes {
		if len(spans[i]) > 0 {
			lanes = append(lanes, i)
		}
	}
	var marks []timeline.Record
	used := map[string]bool{}
	for _, r := range recs {
		for _, m := range sessionMarkers {
			if r.Kind == timeline.KindEvent && r.Name == m.event {
				marks = append(marks, r)
				used[m.event] = true
			}
		}
	}

	const (
		labelW = 150
		plotW  = 700
		rowH   = 26
		top    = 6
		axisH  = 26
	)
	rows := len(lanes)
	if len(marks) > 0 {
		rows++
	}
	width := labelW + plotW + 16
	height := top + rowH*rows + axisH
	x := func(ns int64) float64 { return labelW + float64(ns)/1e9/hiS*plotW }

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %d %d" role="img" aria-label="session timeline">`, width, height)
	step := 1.0
	for hiS/step > 12 {
		step *= 2
	}
	for t := 0.0; t <= hiS; t += step {
		xx := labelW + t/hiS*plotW
		fmt.Fprintf(&b, `<line class="grid" x1="%.1f" y1="%d" x2="%.1f" y2="%d"/>`, xx, top, xx, top+rowH*rows)
		fmt.Fprintf(&b, `<text class="tick" x="%.1f" y="%d" text-anchor="middle">%g</text>`, xx, top+rowH*rows+16, t)
	}
	fmt.Fprintf(&b, `<text class="tick" x="%d" y="%d" text-anchor="end">s</text>`, labelW+plotW, height-2)
	for row, i := range lanes {
		l := sessionLanes[i]
		cy := float64(top + rowH*row + rowH/2)
		fmt.Fprintf(&b, `<text class="label" x="%d" y="%.1f" text-anchor="end" dominant-baseline="middle">%s</text>`, labelW-10, cy, l.label)
		for _, s := range spans[i] {
			fmt.Fprintf(&b, `<rect class="bar %s" x="%.1f" y="%.1f" width="%.1f" height="12" rx="2"><title>%s: %s – %s s</title></rect>`,
				l.class, x(s.a), cy-6, math.Max(x(s.b)-x(s.a), 1.5), l.label, secs(s.a), secs(s.b))
		}
	}
	// The target's end-of-turn decisions as lines across every row: where
	// it decided the user was done, against what the user was doing.
	for _, r := range marks {
		if r.Name == timeline.VADEOT {
			fmt.Fprintf(&b, `<line class="eot" x1="%.1f" y1="%d" x2="%.1f" y2="%d"><title>end of turn (target) at %s s</title></line>`,
				x(r.TNs), top, x(r.TNs), top+rowH*rows, secs(r.TNs))
		}
	}
	if len(marks) > 0 {
		cy := float64(top + rowH*len(lanes) + rowH/2)
		fmt.Fprintf(&b, `<text class="label" x="%d" y="%.1f" text-anchor="end" dominant-baseline="middle">target events</text>`, labelW-10, cy)
		for _, r := range marks {
			for _, m := range sessionMarkers {
				if m.event == r.Name {
					dy := 3.0 // below the end-of-turn triangle at the same moment
					if m.shape == "tri" {
						dy = -5
					}
					drawMarker(&b, m, x(r.TNs), cy+dy, fmt.Sprintf("%s at %s s", m.label, secs(r.TNs)))
				}
			}
		}
	}
	b.WriteString(`</svg>`)
	// Legend for the markers present.
	if len(used) > 0 {
		b.WriteString(`<p class="legend">`)
		for _, m := range sessionMarkers {
			if !used[m.event] {
				continue
			}
			fmt.Fprintf(&b, `<svg width="14" height="14" viewBox="0 0 14 14" class="chart-inline">`)
			drawMarker(&b, m, 7, 7, m.label)
			fmt.Fprintf(&b, `</svg> %s &nbsp; `, html.EscapeString(m.label))
		}
		b.WriteString(`</p>`)
	}
	return template.HTML(b.String())
}

func drawMarker(b *strings.Builder, m marker, cx, cy float64, title string) {
	t := html.EscapeString(title)
	switch m.shape {
	case "tri":
		fmt.Fprintf(b, `<path class="mark %s" d="M%.1f %.1f l-5 -8 h10 z"><title>%s</title></path>`, m.class, cx, cy+4, t)
	case "x":
		fmt.Fprintf(b, `<path class="markx %s" d="M%.1f %.1f l8 8 M%.1f %.1f l-8 8"><title>%s</title></path>`, m.class, cx-4, cy-4, cx+4, cy-4, t)
	case "sq":
		fmt.Fprintf(b, `<rect class="mark %s" x="%.1f" y="%.1f" width="8" height="8"><title>%s</title></rect>`, m.class, cx-4, cy-4, t)
	default:
		fmt.Fprintf(b, `<circle class="mark %s" cx="%.1f" cy="%.1f" r="4"><title>%s</title></circle>`, m.class, cx, cy, t)
	}
}

func secs(ns int64) string { return fmt.Sprintf("%.2f", float64(ns)/1e9) }
