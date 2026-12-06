package report

import (
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
)

// Session is one run read back from its directory: what each check found
// and what happened, for the report's per-session view.
type Session struct {
	Scenario, Target, Dir string
	Outcome               result.Outcome
	Oracles               []result.OracleResult
	Records               []timeline.Record
	// Description and Labels come from the scenario as run (run.json):
	// what it tests, and each oracle's expectation in plain words, by
	// oracle position ("" when the scenario gives none).
	Description string
	Behavior    string
	Labels      []string
	// VariantOf is the scenario this one is a condition of (variant_of).
	VariantOf string
	// Reason is the run's own reason (an ERROR's cause).
	Reason string
	// Billed audio the target reported (usage_audio_seconds), and the
	// session's wall time.
	BilledS float64
	Billed  bool
	Length  time.Duration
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
	s := Session{Scenario: r.Scenario, Target: r.Target, Dir: dir, Outcome: r.Outcome, Oracles: r.Oracles, Reason: r.Reason, Length: r.Duration}
	if u, ok := r.Metrics["usage_audio_seconds"]; ok && u.Count > 0 {
		s.Billed, s.BilledS = true, u.Max
	}
	f, err := os.Open(filepath.Join(dir, "timeline.jsonl"))
	if err == nil {
		s.Records, _ = timeline.ReadAll(f)
		f.Close()
	}
	var run struct {
		Scenario struct {
			Description string `json:"description"`
			Behavior    string `json:"behavior"`
			VariantOf   string `json:"variant_of"`
			Path        string `json:"path"`
			Oracles     []struct {
				Params map[string]any `json:"params"`
			} `json:"oracles"`
		} `json:"scenario"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "run.json")); err == nil && json.Unmarshal(b, &run) == nil {
		s.Description = run.Scenario.Description
		s.Behavior = run.Scenario.Behavior
		s.VariantOf = run.Scenario.VariantOf
		for _, o := range run.Scenario.Oracles {
			l, _ := o.Params["label"].(string)
			s.Labels = append(s.Labels, l)
		}
		if s.Description == "" && s.Behavior == "" && run.Scenario.Path != "" {
			s.fromScenarioFile(run.Scenario.Path)
		}
	}
	return s, nil
}

// fromScenarioFile fills in the plain-words text from the scenario file a
// run recorded, for runs made before scenarios carried it. Labels are
// taken only when the file still has as many oracles as the run judged.
func (s *Session) fromScenarioFile(path string) {
	sc, err := scenario.Load(path)
	if err != nil {
		return
	}
	s.Description, s.Behavior = sc.Description, sc.Behavior
	if len(sc.Oracles) != len(s.Oracles) {
		return
	}
	s.Labels = nil
	for _, o := range sc.Oracles {
		l, _ := o.Params["label"].(string)
		s.Labels = append(s.Labels, l)
	}
}

// label is oracle i's plain-words expectation, or "".
func (s Session) label(i int) string {
	if i < len(s.Labels) {
		return s.Labels[i]
	}
	return ""
}

// --- checks: each oracle's PASS count per target ---

type htmlChecks struct {
	Targets []string
	Rows    []htmlCheckRow
}

type htmlCheckRow struct {
	Label    string // the expectation in plain words, when given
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
	labels := map[string]string{}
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
		for i, o := range s.Oracles {
			if l := s.label(i); l != "" && labels[o.Name] == "" {
				labels[o.Name] = l
			}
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
		row := htmlCheckRow{Label: labels[n], Name: n, Advisory: advisory[n], Reasons: reasons[n]}
		for _, t := range ts {
			c := count[n+"\x00"+t]
			if c == nil || c.n == 0 {
				row.Cells = append(row.Cells, htmlCell{Text: "–", Class: "outcome-skip"})
				continue
			}
			row.Cells = append(row.Cells, htmlCell{Text: fmt.Sprintf("%d/%d", c.pass, c.n), Class: rateClass(c.pass, c.n)})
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

type htmlFailure struct{ Expected, Got string }

type htmlSession struct {
	Target, Dir, Outcome, Class string
	Failed                      []htmlFailure
	Problems                    []string // why it was not measured
	Chart                       template.HTML
}

type htmlSessionGroup struct {
	Target   string
	Open     bool
	Sessions []htmlSession
}

func sessionGroups(sessions []Session, scenario string, targets []string) []htmlSessionGroup {
	// One time axis per scenario, so sessions and targets line up.
	var hiNs int64
	for _, s := range sessions {
		if s.Scenario == scenario {
			hiNs = max(hiNs, lastEvent(s.Records)-userStart(s.Records))
		}
	}
	hiS := math.Max(1, math.Ceil(float64(hiNs)/1e9))
	var out []htmlSessionGroup
	for _, t := range targets {
		g := htmlSessionGroup{Target: t}
		for _, s := range sessions {
			if s.Scenario != scenario || s.Target != t {
				continue
			}
			v, problems := sessionVerdict(s)
			hs := htmlSession{Target: t, Dir: s.Dir, Outcome: verdictText(v), Class: verdictClass(v),
				Chart: sessionChart(s, hiS), Problems: problems}
			for i, o := range s.Oracles {
				if (o.Outcome == result.FAIL || o.Outcome == result.ERROR) && !healthCheck(o) {
					what := s.label(i)
					if what == "" {
						what = o.Name
					}
					hs.Failed = append(hs.Failed, htmlFailure{Expected: what, Got: o.Reason})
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

// userStart is the session's zero on the chart: the user's first audio
// or text. Connect time differs between sessions and targets; aligning on
// the user lines up what the agent did in response.
func userStart(recs []timeline.Record) int64 {
	for _, r := range recs {
		if r.Kind == timeline.KindEvent && (r.Name == timeline.UserAudioStarted || r.Name == timeline.UserTextSent) {
			return r.TNs
		}
	}
	return 0
}

func lastEvent(recs []timeline.Record) int64 {
	var end int64
	for _, r := range recs {
		if r.Kind == timeline.KindEvent {
			end = max(end, r.TNs)
		}
	}
	return end
}

type span struct{ a, b int64 }

// pairs returns the intervals between start and end events, in order; an
// interval still open at the end runs to end.
func pairs(recs []timeline.Record, start, stop string, end int64) []span {
	var out []span
	var open int64 = -1
	for _, r := range recs {
		if r.Kind != timeline.KindEvent {
			continue
		}
		switch r.Name {
		case start:
			if open < 0 {
				open = r.TNs
			}
		case stop:
			if open >= 0 {
				out = append(out, span{open, r.TNs})
				open = -1
			}
		}
	}
	if open >= 0 {
		out = append(out, span{open, end})
	}
	return out
}

// userSpeech finds where the user was actually speaking, from the audio
// the runner sent (media/input-N.wav, one per user.audio.started): 20 ms
// frames above the speech threshold, gaps under 150 ms bridged. A pause
// inside one utterance shows as a gap, which user.audio.* cannot show.
func userSpeech(dir string, recs []timeline.Record) []span {
	const frameMs, gapMs, threshold = 20, 150, 0.01
	var out []span
	for i, st := range timeline.Events(recs, timeline.UserAudioStarted) {
		f, pcm, err := media.ReadWAVFile(filepath.Join(dir, "media", fmt.Sprintf("input-%d.wav", i+1)))
		if err != nil {
			return nil
		}
		var cur *span
		for j, fr := range media.Frames(f, pcm, frameMs*time.Millisecond) {
			if media.RMS(fr) < threshold {
				continue
			}
			a := st.TNs + int64(j)*frameMs*1e6
			b := a + frameMs*1e6
			if cur != nil && a-cur.b <= gapMs*1e6 {
				cur.b = b
				continue
			}
			out = append(out, span{a, b})
			cur = &out[len(out)-1]
		}
	}
	return out
}

// phrase is agent text grouped by timing: tokens less than 700 ms apart.
type phrase struct {
	at   int64
	text string
}

// agentPhrases joins the agent's transcript into phrases, placed when the
// text arrived (not when its audio played). Streaming deltas are used when
// the target sends them, final transcripts otherwise.
func agentPhrases(recs []timeline.Record) []phrase {
	texts := timeline.Events(recs, timeline.AgentText)
	deltas := false
	for _, r := range texts {
		if f, _ := r.Attributes["final"].(bool); !f {
			deltas = true
			break
		}
	}
	var out []phrase
	var last int64 = -1 << 62
	for _, r := range texts {
		final, _ := r.Attributes["final"].(bool)
		if final == deltas {
			continue
		}
		t, _ := r.Attributes["text"].(string)
		if strings.TrimSpace(t) == "" {
			continue
		}
		if len(out) > 0 && r.TNs-last < 700*1e6 {
			out[len(out)-1].text += t
		} else {
			out = append(out, phrase{at: r.TNs, text: strings.TrimSpace(t)})
		}
		last = r.TNs
	}
	return out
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

type chartLane struct {
	label, class string
	spans        []span
}

// sessionChart draws a session over a time axis of hiS seconds: when the
// user was speaking, what the target reported hearing, the agent audio as
// a listener hears it, what the agent said, and the target's own events,
// so what the checks judged can be seen.
func sessionChart(s Session, hiS float64) template.HTML {
	recs := s.Records
	end := lastEvent(recs)
	if end <= 0 {
		return ""
	}
	var lanes []chartLane
	if us := userSpeech(s.Dir, recs); len(us) > 0 {
		lanes = append(lanes, chartLane{"user speaking", "s0", us})
	} else if sp := pairs(recs, timeline.UserAudioStarted, timeline.UserAudioEnded, end); len(sp) > 0 {
		lanes = append(lanes, chartLane{"user audio sent", "s0", sp})
	}
	if sp := pairs(recs, timeline.VADSpeechStarted, timeline.VADSpeechEnded, end); len(sp) > 0 {
		lanes = append(lanes, chartLane{"target hears speech", "s5", sp})
	}
	if sp := pairs(recs, timeline.AgentAudioStarted, timeline.AgentAudioStopped, end); len(sp) > 0 {
		lanes = append(lanes, chartLane{"agent audio heard", "s1", sp})
	}
	words := agentPhrases(recs)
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
		charW  = 6.2 // approximate width of an 11px character
	)
	rows := len(lanes)
	wordsRow, marksRow := -1, -1
	if len(words) > 0 {
		wordsRow = rows
		rows++
	}
	if len(marks) > 0 {
		marksRow = rows
		rows++
	}
	width := labelW + plotW + 16
	height := top + rowH*rows + axisH
	t0 := userStart(recs)
	x := func(ns int64) float64 { return labelW + math.Max(0, math.Min(float64(ns-t0)/1e9/hiS, 1))*plotW }
	secs := func(ns int64) string { return fmt.Sprintf("%.2f", float64(ns-t0)/1e9) }
	rowY := func(row int) float64 { return float64(top + rowH*row + rowH/2) }
	label := func(b *strings.Builder, row int, text string) {
		fmt.Fprintf(b, `<text class="label" x="%d" y="%.1f" text-anchor="end" dominant-baseline="middle">%s</text>`, labelW-10, rowY(row), text)
	}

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
	for row, l := range lanes {
		label(&b, row, l.label)
		for _, sp := range l.spans {
			fmt.Fprintf(&b, `<rect class="bar %s" x="%.1f" y="%.1f" width="%.1f" height="12" rx="2"><title>%s: %s – %s s</title></rect>`,
				l.class, x(sp.a), rowY(row)-6, math.Max(x(sp.b)-x(sp.a), 1.5), l.label, secs(sp.a), secs(sp.b))
		}
	}
	if wordsRow >= 0 {
		label(&b, wordsRow, "agent said")
		for i, p := range words {
			room := float64(labelW+plotW) - x(p.at)
			if i+1 < len(words) {
				room = x(words[i+1].at) - x(p.at) - 4
			}
			text := []rune(p.text)
			if n := int(room / charW); len(text) > n {
				if n < 2 {
					text = []rune("…")
				} else {
					text = append(text[:n-1], '…')
				}
			}
			fmt.Fprintf(&b, `<text class="words" x="%.1f" y="%.1f" dominant-baseline="middle">%s<title>%s s: %s</title></text>`,
				x(p.at), rowY(wordsRow), html.EscapeString(string(text)), secs(p.at), html.EscapeString(p.text))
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
	if marksRow >= 0 {
		label(&b, marksRow, "target events")
		for _, r := range marks {
			for _, m := range sessionMarkers {
				if m.event == r.Name {
					dy := 3.0 // below the end-of-turn triangle at the same moment
					if m.shape == "tri" {
						dy = -5
					}
					drawMarker(&b, m, x(r.TNs), rowY(marksRow)+dy, fmt.Sprintf("%s at %s s", m.label, secs(r.TNs)))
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

// description is the scenario's own account of what it tests, from the
// first session that recorded one.
func description(sessions []Session, scenario string) string {
	for _, s := range sessions {
		if s.Scenario == scenario && s.Description != "" {
			return s.Description
		}
	}
	return ""
}

// verdictText is the session badge: the behaviour, not PASS/FAIL.
func verdictText(v string) string {
	switch v {
	case verdictShowed:
		return "showed the behaviour"
	case verdictDidNot:
		return "did not"
	}
	return "not measured"
}
