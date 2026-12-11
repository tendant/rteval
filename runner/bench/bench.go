// Package bench runs a benchmark (core/benchmark): every scenario against
// every target, repeated, interleaved across targets, after discarded
// warmup sessions, with the measurement settings pinned. It adds a
// breakdown of each first turn derived from the timeline and reports
// medians with bootstrap intervals (report.Bench).
package bench

import (
	"context"
	"fmt"
	"math/rand"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/tendant/rteval/artifact"
	"github.com/tendant/rteval/core/benchmark"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/metrics"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/report"
	"github.com/tendant/rteval/runner/functional"
)

// ProbeCount is how many TCP connects sample each endpoint.
var ProbeCount = 5

// MaxSchedulerLagMs is the generator pacing lag (p95 of a session)
// beyond which a session's timing is not trusted (as for load, design §25).
const MaxSchedulerLagMs = 50

// Options configures a benchmark run.
type Options struct {
	// Runner executes sessions; its RunsDir is replaced by Dir.
	Runner *functional.Runner
	// Dir receives bench.json and every measured session's artifact.
	Dir string
	// Version is the rteval version recorded in the result.
	Version string
	// Probe samples TCP connect time to each endpoint first (default on
	// in the CLI; tests may turn it off).
	Probe bool
	// Logf receives progress lines; nil discards.
	Logf func(format string, args ...any)
}

type job struct {
	sc  *scenario.Scenario
	tgt target.Config
}

// Run executes the benchmark and writes Dir/bench.json.
func Run(ctx context.Context, bm *benchmark.Benchmark, targets []target.Config, opts Options) (*report.Bench, error) {
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	scs, err := bm.Resolve()
	if err != nil {
		return nil, err
	}
	// Spoken text is synthesised before the identity is taken: the audio
	// is part of what the benchmark measures.
	for _, sc := range scs {
		if err := opts.Runner.Opts.Speaker.Prepare(ctx, sc); err != nil {
			return nil, err
		}
	}
	id, err := benchmark.IdentityOf(bm, scs)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return nil, err
	}
	r := *opts.Runner
	r.Opts.RunsDir = opts.Dir

	host, _ := os.Hostname()
	out := &report.Bench{
		Benchmark: id,
		Settings: report.BenchSettings{Repeat: bm.Repeat, Warmup: bm.Warmup, Order: bm.Order, Seed: bm.Seed, Measure: bm.Measure,
			MinEffectMs: float64(bm.MinEffect.D().Microseconds()) / 1000},
		Client:  report.BenchClient{Rteval: opts.Version, Host: host, Platform: runtime.GOOS + "/" + runtime.GOARCH},
		Started: time.Now(),
	}

	// Pin the measurement settings and decide what each target can run.
	overrides := bm.Measure.Overrides()
	pinned := make([]target.Config, len(targets))
	runnable := map[string][]*scenario.Scenario{}
	for i, t := range targets {
		t.Config = copyMap(t.Config)
		for k, v := range overrides {
			t.Config[k] = v
		}
		pinned[i] = t
		bt := report.BenchTarget{Name: t.Name, Adapter: t.Adapter, Endpoint: t.Endpoint, Command: t.Command,
			Config: artifact.Redact(t).Config, Measure: map[string]string{}}
		for _, k := range benchmark.MeasureKeys {
			bt.Measure[k] = "default"
			if v := t.Config[k]; v != "" {
				bt.Measure[k] = v
			}
		}
		ad, err := r.Adapters.Get(t.Adapter)
		if err != nil {
			return nil, fmt.Errorf("target %s: %w", t.Name, err)
		}
		caps := session.CapabilitiesOf(ad, t)
		for _, sc := range scs {
			if d := capability.Check(sc.Requires, caps); d.Run {
				runnable[t.Name] = append(runnable[t.Name], sc)
			} else {
				out.Skipped = append(out.Skipped, fmt.Sprintf("%s on %s: the target does not offer %v", sc.Name, t.Name, d.Missing))
			}
		}
		if opts.Probe {
			bt.ConnectProbe, bt.ProbeNote = probe(ctx, t)
		}
		out.Targets = append(out.Targets, bt)
	}

	rng := rand.New(rand.NewSource(bm.Seed))
	// Warmup: discarded sessions of each target's first runnable scenario.
	for i := 0; i < bm.Warmup; i++ {
		for _, t := range order(pinned, bm.Order, rng) {
			if len(runnable[t.Name]) == 0 {
				continue
			}
			res, _ := r.Run(ctx, runnable[t.Name][0], t)
			logf("warm-up %-5s %s on %s", res.Outcome, res.Scenario, t.Name)
			if res.RunDir != "" {
				os.RemoveAll(res.RunDir)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
	}

	var jobs []job
	if bm.Order == benchmark.Sequential {
		for _, t := range pinned {
			for _, sc := range runnable[t.Name] {
				for i := 0; i < bm.Repeat; i++ {
					jobs = append(jobs, job{sc, t})
				}
			}
		}
	} else {
		for i := 0; i < bm.Repeat; i++ {
			for _, sc := range scs {
				for _, t := range order(pinned, bm.Order, rng) {
					if has(runnable[t.Name], sc) {
						jobs = append(jobs, job{sc, t})
					}
				}
			}
		}
	}

	var results []result.ScenarioResult
	var extra []map[string][]float64
	lagged := 0
	// A session whose end event never came still measured something:
	// the latency was at least as long as it watched. Dropping it would
	// flatter the target, so its lower bound joins the values and is
	// remembered as censored. A metric with not even a bound (its start
	// event never happened) leaves a hole the figures cannot account for.
	censored := map[string]map[string][]float64{}
	censoredRuns, unmeasured := 0, 0
	for n, j := range jobs {
		res, err := r.Run(ctx, j.sc, j.tgt)
		if err != nil {
			logf("%s on %s: %v", j.sc.Name, j.tgt.Name, err)
		}
		logf("[%d/%d] %-5s %s on %s (%s)", n+1, len(jobs), res.Outcome, j.sc.Name, j.tgt.Name, res.Duration.Round(time.Millisecond))
		out.Settings.RunOrder = append(out.Settings.RunOrder, j.tgt.Name+"/"+j.sc.Name)
		x := map[string][]float64{}
		if res.Outcome != result.ERROR && res.RunDir != "" {
			if _, recs, err := artifact.Open(res.RunDir); err == nil {
				x = Breakdown(recs)
			}
		}
		if lag, ok := res.Metrics["scheduler_lag_ms"]; ok && lag.P95 > MaxSchedulerLagMs {
			lagged++
		}
		if res.Outcome == result.ERROR {
			// No trustworthy timing from a session that broke; its
			// oracle metrics (if any) are dropped too.
			res.Oracles = nil
		}
		cens := false
		for name, vs := range res.CensoredValues() {
			if !report.BenchMetric(name) {
				continue
			}
			key := res.Scenario + "\x00" + res.Target
			if censored[key] == nil {
				censored[key] = map[string][]float64{}
			}
			censored[key][name] = append(censored[key][name], vs...)
			x[name] = append(x[name], vs...)
			cens = true
		}
		if cens {
			censoredRuns++
		}
		for _, name := range res.UnmeasuredMetrics() {
			if report.BenchMetric(name) {
				unmeasured++
				break
			}
		}
		results = append(results, res)
		extra = append(extra, x)
		if ctx.Err() != nil {
			break
		}
	}
	out.Finished = time.Now()
	out.Aggregates = report.BuildValues(results, extra)
	for i := range out.Aggregates {
		a := &out.Aggregates[i]
		a.Censored = censored[a.Scenario+"\x00"+a.Target]
	}
	out.Analyze()
	errors := 0
	for _, res := range results {
		if res.Outcome == result.ERROR {
			errors++
		}
	}
	out.ExitCode = result.ExitOK
	if errors > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d session(s) ended in ERROR and are excluded from the figures", errors))
		out.ExitCode = result.ExitError
	}
	if censoredRuns > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d session(s) never produced a measurement's end event; each counts as at least the time it watched, so figures marked >= are lower bounds", censoredRuns))
	}
	if unmeasured > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d session(s) produced no value for a measured metric (not even a lower bound) and are missing from its figures", unmeasured))
		out.ExitCode = result.ExitError
	}
	if lagged > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d session(s) had generator pacing lag p95 > %dms: the client was overloaded and their timing is suspect", lagged, MaxSchedulerLagMs))
		out.ExitCode = result.ExitError
	}
	if ctx.Err() != nil {
		out.Warnings = append(out.Warnings, "interrupted: fewer sessions than the benchmark asks for")
		out.ExitCode = result.ExitError
	}
	if err := report.WriteBenchJSON(filepath.Join(opts.Dir, report.BenchFile), out); err != nil {
		return out, err
	}
	return out, nil
}

// order returns the targets for one round: shuffled when interleaved.
func order(ts []target.Config, mode string, rng *rand.Rand) []target.Config {
	out := append([]target.Config(nil), ts...)
	if mode == benchmark.Interleaved {
		rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	}
	return out
}

func has(scs []*scenario.Scenario, sc *scenario.Scenario) bool {
	for _, s := range scs {
		if s == sc {
			return true
		}
	}
	return false
}

func copyMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Breakdown derives the parts of the first user turn from a timeline:
//
//	connect_ms        session.created -> session.connected
//	eot_detection_ms  user turn end -> the target's end of turn (vad.eot)
//	generation_ms     that end of turn -> first agent audio
//	first_text_ms     user turn end -> first agent text
//
// The user turn ends at the first user.audio.ended (or user.text.sent).
// The end of turn is the last vad.eot before the first agent audio, the
// one the reply answered; it can precede the end of the user's audio
// when the fixture ends in silence, which makes eot_detection_ms
// negative. Targets that report no vad.eot get no split.
func Breakdown(recs []timeline.Record) map[string][]float64 {
	out := map[string][]float64{}
	ms := func(a, b timeline.Record) float64 { return float64(b.TNs-a.TNs) / 1e6 }
	if c, ok := first(recs, timeline.SessionCreated, -1); ok {
		if s, ok := first(recs, timeline.SessionConnected, c.TNs); ok {
			out[report.MetricConnect] = []float64{ms(c, s)}
		}
	}
	end, ok := first(recs, timeline.UserAudioEnded, -1)
	if !ok {
		if end, ok = first(recs, timeline.UserTextSent, -1); !ok {
			return out
		}
	}
	if txt, ok := first(recs, timeline.AgentText, end.TNs); ok {
		out[report.MetricFirstText] = []float64{ms(end, txt)}
	}
	start := int64(-1)
	if s, ok := first(recs, timeline.UserAudioStarted, -1); ok {
		start = s.TNs
	}
	audio, ok := first(recs, timeline.AgentAudioStarted, end.TNs)
	if !ok {
		return out
	}
	var eot *timeline.Record
	for i := range recs {
		r := recs[i]
		if r.Kind == timeline.KindEvent && r.Name == timeline.VADEOT && r.TNs > start && r.TNs <= audio.TNs {
			eot = &recs[i]
		}
	}
	if eot != nil {
		out[report.MetricEOTDetection] = []float64{ms(end, *eot)}
		out[report.MetricGeneration] = []float64{ms(*eot, audio)}
	}
	return out
}

func first(recs []timeline.Record, name string, after int64) (timeline.Record, bool) {
	for _, r := range recs {
		if r.Kind == timeline.KindEvent && r.Name == name && r.TNs > after {
			return r, true
		}
	}
	return timeline.Record{}, false
}

// probe samples TCP connect time to a target's endpoint. Targets without
// a network endpoint (external bridges) get a note instead.
func probe(ctx context.Context, t target.Config) (*metrics.Summary, string) {
	if t.Endpoint == "" {
		return nil, "no endpoint"
	}
	u, err := url.Parse(t.Endpoint)
	if err != nil || u.Hostname() == "" {
		return nil, "unparsable endpoint"
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https", "wss":
			port = "443"
		default:
			port = "80"
		}
	}
	addr := net.JoinHostPort(u.Hostname(), port)
	var vs []float64
	d := net.Dialer{Timeout: 5 * time.Second}
	for i := 0; i < ProbeCount; i++ {
		start := time.Now()
		c, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, "connect failed: " + err.Error()
		}
		vs = append(vs, float64(time.Since(start).Microseconds())/1000)
		c.Close()
	}
	s := metrics.Summarize(vs)
	return &s, ""
}
