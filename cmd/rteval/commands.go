package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tendant/rteval/adapter/asrhttp"
	"github.com/tendant/rteval/adapter/canonical"
	"github.com/tendant/rteval/adapter/external"
	"github.com/tendant/rteval/adapter/openailive"
	"github.com/tendant/rteval/adapter/pipecat"
	"github.com/tendant/rteval/adapter/texthttp"
	"github.com/tendant/rteval/adapter/ttshttp"
	"github.com/tendant/rteval/adapter/zoomva"
	"github.com/tendant/rteval/artifact"
	"github.com/tendant/rteval/core/benchmark"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/loadprofile"
	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/evaluator"
	"github.com/tendant/rteval/evaluator/judge"
	"github.com/tendant/rteval/report"
	"github.com/tendant/rteval/runner/bench"
	"github.com/tendant/rteval/runner/functional"
	"github.com/tendant/rteval/runner/load"
)

// adapters is the set of adapters compiled into this binary (design §35).
func adapters() *session.Registry {
	r := session.NewRegistry()
	r.Register(asrhttp.Adapter{})
	r.Register(canonical.Adapter{})
	r.Register(external.Adapter{})
	r.Register(openailive.Adapter{})
	r.Register(pipecat.Adapter{})
	r.Register(zoomva.Adapter{})
	r.Register(texthttp.Adapter{})
	r.Register(ttshttp.Adapter{})
	return r
}

func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("rteval "+name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

// parseInterspersed parses flags that may appear before or after
// positional arguments (`rteval run scenario.yaml --target x`), which the
// standard flag package does not do on its own. It returns the positionals.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		if rest[0] == "--" {
			return append(positional, rest[1:]...), nil
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
}

// --- run ---

func cmdRun(ctx context.Context, args []string) int {
	fs := newFlags("run")
	targetName := fs.String("target", "", "target name from the targets file (required)")
	targetsPath := fs.String("targets", "targets.yaml", "targets file")
	runsDir := fs.String("runs-dir", "runs", "directory for run artifacts")
	outputVAD := fs.Float64("output-vad", 0, "RMS threshold below which received agent audio counts as silence (0 = any frame is audio)")
	paid := fs.Bool("paid", false, "allow targets marked paid: true in the targets file (they bill per run)")
	repeat := fs.Int("repeat", 1, "run each scenario this many times and report percentiles")
	verbose := fs.Bool("v", false, "log step progress and show each check as declared")
	judgeName := fs.String("judge", "", "target that answers judge oracles (none: they SKIP)")
	voice := voiceFlag(fs)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval run <scenario.yaml|dir>... --target NAME [flags]")
		fs.PrintDefaults()
	}
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return result.ExitUsage
	}
	if len(paths) == 0 || *targetName == "" {
		fs.Usage()
		return result.ExitUsage
	}

	tf, err := loadTargets(*targetsPath)
	if err != nil {
		return usageErr(err)
	}
	tgt, err := tf.Get(*targetName)
	if err != nil {
		return usageErr(err)
	}
	if err := checkPaid([]target.Config{tgt}, *paid); err != nil {
		return usageErr(err)
	}
	jd, err := judgeFor(tf, *judgeName, *paid)
	if err != nil {
		return usageErr(err)
	}
	in, err := loadInputs(paths)
	if err != nil {
		return usageErr(err)
	}
	if *repeat < 1 {
		return usageErr(fmt.Errorf("--repeat must be >= 1"))
	}

	sp, err := speakerFor(*targetsPath, *voice, *paid)
	if err != nil {
		return usageErr(err)
	}
	r := newRunner(*runsDir, *outputVAD, *verbose)
	r.Opts.Judge = jd
	r.Opts.Speaker = sp
	technical = *verbose
	results := runAll(ctx, r, in, []target.Config{tgt}, *repeat, *repeat == 1)
	if *repeat == 1 {
		printSummary(os.Stdout, results)
		return result.ExitCode(results)
	}
	aggs := report.Build(results)
	report.WriteRepeats(os.Stdout, aggs)
	writeSummary(*runsDir, "summary", aggs)
	return report.ExitCode(aggs)
}

// --- matrix ---

func cmdMatrix(ctx context.Context, args []string) int {
	fs := newFlags("matrix")
	targetList := fs.String("targets", "", "comma-separated target names (required)")
	targetsPath := fs.String("targets-file", "targets.yaml", "targets file")
	runsDir := fs.String("runs-dir", "runs", "directory for run artifacts")
	outputVAD := fs.Float64("output-vad", 0, "RMS threshold below which received agent audio counts as silence")
	paid := fs.Bool("paid", false, "allow targets marked paid: true (they bill per run)")
	repeat := fs.Int("repeat", 1, "run each scenario this many times per target")
	verbose := fs.Bool("v", false, "log step progress")
	judgeName := fs.String("judge", "", "target that answers judge oracles (none: they SKIP)")
	voice := voiceFlag(fs)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval matrix <scenario.yaml|dir>... --targets a,b,c [flags]")
		fmt.Fprintln(os.Stderr, "runs every scenario against every target and prints outcome and metric tables")
		fs.PrintDefaults()
	}
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return result.ExitUsage
	}
	if len(paths) == 0 || *targetList == "" {
		fs.Usage()
		return result.ExitUsage
	}
	tf, err := loadTargets(*targetsPath)
	if err != nil {
		return usageErr(err)
	}
	var tgts []target.Config
	for _, name := range strings.Split(*targetList, ",") {
		t, err := tf.Get(strings.TrimSpace(name))
		if err != nil {
			return usageErr(err)
		}
		tgts = append(tgts, t)
	}
	if err := checkPaid(tgts, *paid); err != nil {
		return usageErr(err)
	}
	jd, err := judgeFor(tf, *judgeName, *paid)
	if err != nil {
		return usageErr(err)
	}
	in, err := loadInputs(paths)
	if err != nil {
		return usageErr(err)
	}
	if *repeat < 1 {
		return usageErr(fmt.Errorf("--repeat must be >= 1"))
	}

	sp, err := speakerFor(*targetsPath, *voice, *paid)
	if err != nil {
		return usageErr(err)
	}
	r := newRunner(*runsDir, *outputVAD, *verbose)
	r.Opts.Judge = jd
	r.Opts.Speaker = sp
	results := runAll(ctx, r, in, tgts, *repeat, false)
	aggs := report.Build(results)
	report.WriteMatrix(os.Stdout, aggs)
	writeSummary(*runsDir, "matrix", aggs)
	return report.ExitCode(aggs)
}

// --- load ---

func cmdLoad(ctx context.Context, args []string) int {
	fs := newFlags("load")
	targetName := fs.String("target", "", "target name from the targets file (required)")
	targetsPath := fs.String("targets", "targets.yaml", "targets file")
	runsDir := fs.String("runs-dir", "runs", "directory for run artifacts")
	outputVAD := fs.Float64("output-vad", 0, "RMS threshold below which received agent audio counts as silence")
	paid := fs.Bool("paid", false, "allow targets marked paid: true (they bill per session)")
	users := fs.Int("users", 0, "override the profile's users")
	duration := fs.Duration("duration", 0, "override the profile's duration")
	voice := voiceFlag(fs)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval load <profile.yaml> --target NAME [flags]")
		fs.PrintDefaults()
	}
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return result.ExitUsage
	}
	if len(paths) != 1 || *targetName == "" {
		fs.Usage()
		return result.ExitUsage
	}
	tf, err := loadTargets(*targetsPath)
	if err != nil {
		return usageErr(err)
	}
	tgt, err := tf.Get(*targetName)
	if err != nil {
		return usageErr(err)
	}
	if err := checkPaid([]target.Config{tgt}, *paid); err != nil {
		return usageErr(err)
	}
	p, err := loadprofile.Load(resolve(paths[0], kindProfile))
	if err != nil {
		return usageErr(err)
	}
	if *users > 0 {
		p.Users = *users
	}
	if *duration > 0 {
		p.Duration = scenario.Duration(*duration)
	}

	sp, err := speakerFor(*targetsPath, *voice, *paid)
	if err != nil {
		return usageErr(err)
	}
	lr := &load.Runner{
		Functional: newRunner(*runsDir, *outputVAD, false),
		Opts: load.Options{
			RunsDir:  *runsDir,
			Session:  functional.Options{OutputVADThreshold: *outputVAD, Versions: map[string]string{"rteval": version}, Speaker: sp},
			Progress: func(line string) { fmt.Fprintln(os.Stderr, line) },
		},
	}
	fmt.Fprintf(os.Stderr, "load %s: %d users, ramp %s, duration %s -> %s\n", p.Name, p.Users, p.RampUp, p.Duration, tgt.Name)
	sum, err := lr.Run(ctx, p, tgt)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rteval: %v\n", err)
		return result.ExitError
	}
	printLoad(os.Stdout, sum)
	return load.ExitCode(sum)
}

func printLoad(w io.Writer, s *load.Summary) {
	fmt.Fprintf(w, "%s %s -> %s: %d sessions in %s (peak %d active, %d with both sides speaking)\n", s.Outcome, s.Profile.Name, s.Target.Name,
		s.Sessions, s.Finished.Sub(s.Started).Round(time.Second), s.Generator.PeakActive, s.Generator.PeakOverlap)
	if s.Reason != "" {
		fmt.Fprintf(w, "      %s\n", s.Reason)
	}
	fmt.Fprintf(w, "      outcomes: %d PASS, %d FAIL, %d SKIP, %d ERROR  (session failure rate %.1f%%)\n",
		s.Outcomes[result.PASS], s.Outcomes[result.FAIL], s.Outcomes[result.SKIP], s.Outcomes[result.ERROR], s.FailureRate*100)
	fmt.Fprintf(w, "      generator: scheduler lag p95 %.1fms, max %.1fms (threshold %.0fms)\n",
		s.Generator.SchedulerLagP95Ms, s.Generator.SchedulerLagMaxMs, s.Generator.ThresholdMs)
	fmt.Fprintln(w)
	report.WriteRepeats(w, s.Aggregates)
	fmt.Fprintf(w, "\nrun: %s\n", s.RunDir)
}

// --- compare ---

func cmdCompare(_ context.Context, args []string) int {
	fs := newFlags("compare")
	baseline := fs.String("baseline", "", "summary/matrix/load/bench JSON, a run or bench directory, or a directory of runs (required)")
	candidate := fs.String("candidate", "", "same, for the candidate (required)")
	tolerance := fs.Float64("tolerance", 0.10, "fraction of p95 change that counts as a regression")
	out := fs.String("out", "", "also write the comparison as JSON to this path")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval compare --baseline A --candidate B [--tolerance 0.1]")
		fmt.Fprintln(os.Stderr, "compares metrics independently (design §37); exit 1 when anything regressed")
		fs.PrintDefaults()
	}
	if _, err := parseInterspersed(fs, args); err != nil {
		return result.ExitUsage
	}
	if *baseline == "" || *candidate == "" {
		fs.Usage()
		return result.ExitUsage
	}
	b, err := report.LoadAggregates(*baseline)
	if err != nil {
		return usageErr(err)
	}
	c, err := report.LoadAggregates(*candidate)
	if err != nil {
		return usageErr(err)
	}
	cmp := report.Compare(b, c, *tolerance)
	cmp.Baseline, cmp.Candidate = *baseline, *candidate
	if bb, _ := report.LoadBench(*baseline); bb != nil {
		if cb, _ := report.LoadBench(*candidate); cb != nil {
			cmp.Warnings = append(report.BenchWarnings(bb, cb), cmp.Warnings...)
		}
	}
	report.WriteComparison(os.Stdout, cmp)
	if *out != "" {
		if err := report.WriteComparisonJSON(*out, cmp); err != nil {
			fmt.Fprintf(os.Stderr, "rteval: write %s: %v\n", *out, err)
			return result.ExitError
		}
	}
	if cmp.Regressed > 0 {
		return result.ExitFail
	}
	return result.ExitOK
}

// --- bench ---

func cmdBench(ctx context.Context, args []string) int {
	fs := newFlags("bench")
	targetList := fs.String("targets", "", "comma-separated target names; the first is the reference (required)")
	targetsPath := fs.String("targets-file", "targets.yaml", "targets file")
	runsDir := fs.String("runs-dir", "runs", "directory under which the benchmark's directory is created")
	paid := fs.Bool("paid", false, "allow targets marked paid: true (they bill per session)")
	noProbe := fs.Bool("no-probe", false, "skip the TCP connect probe of each endpoint")
	judgeName := fs.String("judge", "", "target that answers judge oracles (none: they SKIP)")
	verbose := fs.Bool("v", false, "log step progress")
	voice := voiceFlag(fs)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval bench <benchmark.yaml> --targets a,b [flags]")
		fmt.Fprintln(os.Stderr, "runs a benchmark: repeated, interleaved across targets, measurement settings pinned;")
		fmt.Fprintln(os.Stderr, "reports medians with 95% intervals and which differences are distinguishable")
		fs.PrintDefaults()
	}
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return result.ExitUsage
	}
	if len(paths) != 1 || *targetList == "" {
		fs.Usage()
		return result.ExitUsage
	}
	b, dir, rc := runBenchmark(ctx, paths[0], strings.Split(*targetList, ","), benchOptions{
		targetsPath: *targetsPath, runsDir: *runsDir, paid: *paid, probe: !*noProbe, judge: *judgeName, verbose: *verbose, voice: *voice})
	if b == nil {
		return rc
	}
	fmt.Fprintln(os.Stdout)
	report.WriteBench(os.Stdout, b)
	fmt.Fprintf(os.Stdout, "\nbench: %s\n", filepath.Join(dir, report.BenchFile))
	return b.ExitCode
}

// benchOptions are the flags bench and gate share.
type benchOptions struct {
	targetsPath, runsDir, judge, voice string
	paid, probe, verbose               bool
}

// runBenchmark runs the benchmark at path (or a built-in's name) against
// the named targets. It returns the result, its directory and, when the
// result is nil, the exit code; an error with a result still returns it.
func runBenchmark(ctx context.Context, path string, names []string, o benchOptions) (*report.Bench, string, int) {
	bm, err := benchmark.Load(resolve(path, kindBenchmark))
	if err != nil {
		return nil, "", usageErr(err)
	}
	tf, err := loadTargets(o.targetsPath)
	if err != nil {
		return nil, "", usageErr(err)
	}
	var tgts []target.Config
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if seen[name] {
			return nil, "", usageErr(fmt.Errorf("target %s listed twice", name))
		}
		seen[name] = true
		t, err := tf.Get(name)
		if err != nil {
			return nil, "", usageErr(err)
		}
		tgts = append(tgts, t)
	}
	if err := checkPaid(tgts, o.paid); err != nil {
		return nil, "", usageErr(err)
	}
	jd, err := judgeFor(tf, o.judge, o.paid)
	if err != nil {
		return nil, "", usageErr(err)
	}
	dir := filepath.Join(o.runsDir, fmt.Sprintf("bench-%s-%s", bm.Name, time.Now().UTC().Format("20060102T150405Z")))
	sp, err := speakerFor(o.targetsPath, o.voice, o.paid)
	if err != nil {
		return nil, "", usageErr(err)
	}
	r := newRunner(dir, 0, o.verbose)
	r.Opts.Judge = jd
	r.Opts.Speaker = sp
	fmt.Fprintf(os.Stderr, "bench %s: %d agent(s), %d session(s) per test, %d warm-up, %s; results in %s\n", bm.Name, len(tgts), bm.Repeat, bm.Warmup, bm.Order, dir)
	b, err := bench.Run(ctx, bm, tgts, bench.Options{Runner: r, Dir: dir, Version: version, Probe: o.probe,
		Logf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }})
	if err != nil {
		fmt.Fprintf(os.Stderr, "rteval: bench: %v\n", err)
		if b == nil {
			return nil, dir, result.ExitError
		}
	}
	return b, dir, 0
}

// --- report ---

func cmdReport(_ context.Context, args []string) int {
	fs := newFlags("report")
	out := fs.String("out", "", "HTML file to write (default: report.html next to the input)")
	title := fs.String("title", "", "page title (default from the input)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval report <bench dir|bench.json|summary/matrix/load JSON|run dir> [--out FILE]")
		fmt.Fprintln(os.Stderr, "writes a self-contained HTML page (no scripts, no external resources)")
		fs.PrintDefaults()
	}
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return result.ExitUsage
	}
	if len(paths) != 1 {
		fs.Usage()
		return result.ExitUsage
	}
	src := paths[0]
	in := report.HTMLInput{Title: *title, Source: src}
	if in.Bench, err = report.LoadBench(src); err != nil {
		return usageErr(err)
	}
	if in.Bench == nil {
		if in.Aggs, err = report.LoadAggregates(src); err != nil {
			return usageErr(err)
		}
	}
	aggs := in.Aggs
	if in.Bench != nil {
		aggs = in.Bench.Aggregates
	}
	in.Sessions = report.LoadSessions(src, aggs)
	path := *out
	if path == "" {
		if st, err := os.Stat(src); err == nil && st.IsDir() {
			path = filepath.Join(src, "report.html")
		} else {
			path = strings.TrimSuffix(src, filepath.Ext(src)) + ".html"
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return usageErr(err)
	}
	if err := report.WriteHTML(f, in); err != nil {
		f.Close()
		fmt.Fprintf(os.Stderr, "rteval: report: %v\n", err)
		return result.ExitError
	}
	if err := f.Close(); err != nil {
		return usageErr(err)
	}
	fmt.Println(path)
	return result.ExitOK
}

// --- shared ---

// checkPaid enforces "runs are free by default": every paid target needs
// the explicit flag, and the refusal names all of them at once.
func checkPaid(tgts []target.Config, allowed bool) error {
	if allowed {
		return nil
	}
	var paid []string
	for _, t := range tgts {
		if t.Paid {
			paid = append(paid, t.Name)
		}
	}
	if len(paid) == 0 {
		return nil
	}
	return fmt.Errorf("target(s) %s are marked paid; runs are free by default, pass --paid to bill them", strings.Join(paid, ", "))
}

// judgeFor builds the judge for --judge NAME (nil when name is empty). A
// paid judge needs --paid like any paid target.
func judgeFor(tf *target.File, name string, paid bool) (oracle.Judge, error) {
	if name == "" {
		return nil, nil
	}
	t, err := tf.Get(name)
	if err != nil {
		return nil, err
	}
	if err := checkPaid([]target.Config{t}, paid); err != nil {
		return nil, fmt.Errorf("judge: %w", err)
	}
	ad, err := adapters().Get(t.Adapter)
	if err != nil {
		return nil, err
	}
	c, err := judge.NewClient(ad, t)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func newRunner(runsDir string, outputVAD float64, verbose bool) *functional.Runner {
	r := &functional.Runner{
		Adapters: adapters(),
		Oracles:  evaluator.DefaultRegistry(),
		Opts: functional.Options{
			RunsDir:            runsDir,
			OutputVADThreshold: outputVAD,
			Versions:           map[string]string{"rteval": version},
		},
	}
	if verbose {
		r.Opts.Logf = func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }
	}
	return r
}

// runAll executes scenarios × targets × repeat, target-major so a paid
// target's sessions are contiguous. Per-run reports print only when asked
// (single runs); aggregates are rendered by the caller.
func runAll(ctx context.Context, r *functional.Runner, in *inputs, tgts []target.Config, repeat int, printEach bool) []result.ScenarioResult {
	var results []result.ScenarioResult
	for _, tgt := range tgts {
		var caps capability.Set
		if ad, err := r.Adapters.Get(tgt.Adapter); err == nil {
			caps = session.CapabilitiesOf(ad, tgt)
		}
		scenarios := in.scenariosFor(caps, func(msg string) { fmt.Fprintf(os.Stderr, "SKIP  %s\n", msg) })
		for _, sc := range scenarios {
			for i := 0; i < repeat; i++ {
				res, err := r.Run(ctx, sc, tgt)
				if err != nil {
					fmt.Fprintf(os.Stderr, "rteval: %s on %s: %v\n", sc.Name, tgt.Name, err)
				}
				if printEach {
					printResult(os.Stdout, res, report.Hint(report.Framework(tgt.Adapter, tgt.Command), sc.Name))
				} else {
					fmt.Fprintf(os.Stderr, "%-5s %s on %s (%s)\n", res.Outcome, sc.Name, tgt.Name, res.Duration.Round(time.Millisecond))
				}
				results = append(results, res)
				if ctx.Err() != nil {
					return results
				}
			}
		}
	}
	return results
}

func writeSummary(runsDir, kind string, aggs []report.Aggregate) {
	path := filepath.Join(runsDir, fmt.Sprintf("%s-%s.json", kind, time.Now().UTC().Format("20060102T150405Z")))
	if err := report.WriteJSON(path, aggs); err != nil {
		fmt.Fprintf(os.Stderr, "rteval: write %s: %v\n", path, err)
		return
	}
	fmt.Fprintf(os.Stdout, "\nsummary: %s\n", path)
}

// inputs are what run/matrix accept: scenario files and dropped fixtures
// (.wav with an optional .txt reference beside it, or .txt alone), given
// directly or found in directories (non-recursive). A fixture becomes an
// implicit scenario for each target's capabilities.
type inputs struct {
	scenarios []*scenario.Scenario
	fixtures  []string
}

func loadInputs(paths []string) (*inputs, error) {
	in := &inputs{}
	for _, p := range paths {
		p = resolve(p, kindScenario)
		st, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		files := []string{p}
		if st.IsDir() {
			files = nil
			entries, err := os.ReadDir(p)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				if !e.IsDir() {
					files = append(files, filepath.Join(p, e.Name()))
				}
			}
			sort.Strings(files)
		}
		for _, f := range files {
			switch ext := strings.ToLower(filepath.Ext(f)); {
			case ext == ".yaml" || ext == ".yml":
				sc, err := scenario.Load(f)
				if err != nil {
					return nil, err
				}
				in.scenarios = append(in.scenarios, sc)
			case ext == ".txt" && st.IsDir() && sidecarOf(f):
				// The reference for a .wav next to it, not a fixture of its own.
			case scenario.IsFixture(f):
				in.fixtures = append(in.fixtures, f)
			}
		}
	}
	if len(in.scenarios)+len(in.fixtures) == 0 {
		return nil, fmt.Errorf("no scenarios or fixtures (.yaml, .wav, .txt) found in %v", paths)
	}
	return in, nil
}

// sidecarOf reports whether a .txt sits next to a .wav of the same name.
func sidecarOf(txt string) bool {
	_, err := os.Stat(strings.TrimSuffix(txt, filepath.Ext(txt)) + ".wav")
	return err == nil
}

// scenariosFor returns the explicit scenarios plus one implicit scenario
// per fixture for a target's capabilities. Fixtures a target cannot take
// are noted as skipped rather than treated as errors.
func (in *inputs) scenariosFor(caps capability.Set, note func(string)) []*scenario.Scenario {
	out := append([]*scenario.Scenario(nil), in.scenarios...)
	for _, s := range in.fixtures {
		sc, err := scenario.FromFixture(s, caps)
		if err != nil {
			note(strings.Replace(err.Error(), s, filepath.Base(s), 1))
			continue
		}
		out = append(out, sc)
	}
	return out
}

// --- replay ---

func cmdReplay(_ context.Context, args []string) int {
	fs := newFlags("replay")
	judgeName := fs.String("judge", "", "re-ask judge oracles with this target (default: reuse the stored verdicts)")
	targetsPath := fs.String("targets", "targets.yaml", "targets file (for --judge)")
	paid := fs.Bool("paid", false, "allow a judge target marked paid: true")
	scenarioPath := fs.String("scenario", "", "judge with this scenario's oracles instead of the ones saved in the run (same scenario name)")
	fs.BoolVar(&technical, "v", false, "show each check as declared, and every reason")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval replay <run-dir>... [--scenario FILE] [--judge NAME]")
		fmt.Fprintln(os.Stderr, "re-evaluates the run's oracles from its saved timeline; no network unless --judge")
		fs.PrintDefaults()
	}
	dirs, err := parseInterspersed(fs, args)
	if err != nil || len(dirs) == 0 {
		fs.Usage()
		return result.ExitUsage
	}
	var jd oracle.Judge
	if *judgeName != "" {
		tf, err := loadTargets(*targetsPath)
		if err != nil {
			return usageErr(err)
		}
		if jd, err = judgeFor(tf, *judgeName, *paid); err != nil {
			return usageErr(err)
		}
	}
	var override *scenario.Scenario
	if *scenarioPath != "" {
		if override, err = scenario.Load(resolve(*scenarioPath, kindScenario)); err != nil {
			return usageErr(err)
		}
	}
	reg := evaluator.DefaultRegistry()
	var results []result.ScenarioResult
	for _, dir := range dirs {
		// runs/ also holds summary/matrix JSON files and load-* directories;
		// a glob like runs/* picks those up, and they are not scenario runs.
		if st, err := os.Stat(dir); err == nil && !st.IsDir() {
			fmt.Fprintf(os.Stderr, "rteval: skipping %s: not a run directory\n", dir)
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, artifact.RunFile)); err != nil {
			fmt.Fprintf(os.Stderr, "rteval: skipping %s: no %s (not a scenario run)\n", dir, artifact.RunFile)
			continue
		}
		res, err := replay(reg, dir, jd, override)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rteval: %s: %v\n", dir, err)
			results = append(results, result.ScenarioResult{Scenario: dir, Outcome: result.ERROR, Reason: err.Error()})
			continue
		}
		printResult(os.Stdout, res, "")
		results = append(results, res)
	}
	printSummary(os.Stdout, results)
	return result.ExitCode(results)
}

// replay re-judges a run from its artifact. With override, the oracles
// come from that scenario instead of the one saved in run.json: the way to
// tune thresholds or add a judge against old runs. The override must be
// the same scenario (by name); different steps mean the timeline came from
// a different interaction, which is allowed but warned about.
func replay(reg *oracle.Registry, dir string, jd oracle.Judge, override *scenario.Scenario) (result.ScenarioResult, error) {
	d, recs, err := artifact.Open(dir)
	if err != nil {
		return result.ScenarioResult{}, err
	}
	sc := d.Run.Scenario
	if override != nil {
		if override.Name != sc.Name {
			return result.ScenarioResult{}, fmt.Errorf("--scenario is %q but the run is %q", override.Name, sc.Name)
		}
		saved, _ := json.Marshal(sc.Steps)
		now, _ := json.Marshal(override.Steps)
		if string(saved) != string(now) {
			fmt.Fprintf(os.Stderr, "rteval: %s: warning: --scenario has different steps than the run; judging its timeline anyway\n", dir)
		}
		sc = override
		backfillUserText(recs, filepath.Dir(override.Path))
	}
	oracles, err := reg.Build(sc)
	if err != nil {
		return result.ScenarioResult{}, err
	}
	ors := oracle.EvaluateAll(oracles, oracle.Input{Records: recs, MediaDir: filepath.Join(dir, artifact.MediaDir), RunDir: dir, Judge: jd})
	oracle.Label(sc, ors)
	res := result.ScenarioResult{
		Scenario: sc.Name, Target: d.Run.Target.Name, Behavior: sc.Behavior,
		Outcome: result.Summarize(ors), Oracles: ors, RunDir: dir,
	}
	if !d.Run.Finished.IsZero() {
		res.Duration = d.Run.Finished.Sub(d.Run.T0)
	}
	return res, nil
}

// backfillUserText gives user.audio.started events recorded before
// fixtures' reference text was kept the text of the .txt beside the
// fixture, resolved from the scenario directory, so judges see what the
// user said in old runs too.
func backfillUserText(recs []timeline.Record, base string) {
	for i := range recs {
		r := &recs[i]
		if r.Kind != timeline.KindEvent || r.Name != timeline.UserAudioStarted || r.Attributes["text"] != nil {
			continue
		}
		file, _ := r.Attributes["file"].(string)
		if file == "" {
			continue
		}
		if !filepath.IsAbs(file) {
			file = filepath.Join(base, file)
		}
		if ref, err := os.ReadFile(strings.TrimSuffix(file, filepath.Ext(file)) + ".txt"); err == nil {
			r.Attributes["text"] = strings.TrimSpace(string(ref))
		}
	}
}

// --- conform ---

func cmdConform(ctx context.Context, args []string) int {
	fs := newFlags("conform")
	targetName := fs.String("target", "", "an external target from the targets file (required)")
	targetsPath := fs.String("targets", "targets.yaml", "targets file")
	paid := fs.Bool("paid", false, "allow a target marked paid: true (the checks open one session)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval conform --target NAME")
		fmt.Fprintln(os.Stderr, "checks a bridge (adapter: external) against the protocol in docs/external-adapter.md")
		fs.PrintDefaults()
	}
	if _, err := parseInterspersed(fs, args); err != nil || *targetName == "" {
		fs.Usage()
		return result.ExitUsage
	}
	tf, err := loadTargets(*targetsPath)
	if err != nil {
		return usageErr(err)
	}
	tgt, err := tf.Get(*targetName)
	if err != nil {
		return usageErr(err)
	}
	if tgt.Adapter != external.Name {
		return usageErr(fmt.Errorf("conform checks bridges; %s uses adapter %s, not %s", tgt.Name, tgt.Adapter, external.Name))
	}
	if err := checkPaid([]target.Config{tgt}, *paid); err != nil {
		return usageErr(err)
	}
	fmt.Printf("conform %s: %v\n", tgt.Name, tgt.Command)
	code := result.ExitOK
	for _, c := range external.Conform(ctx, tgt) {
		fmt.Printf("  %-4s %-17s %s\n", c.Status, c.Name, c.Detail)
		if c.Status == "FAIL" {
			code = result.ExitFail
		}
	}
	return code
}

// --- targets ---

func cmdTargets(_ context.Context, args []string) int {
	fs := newFlags("targets")
	targetsPath := fs.String("targets", "targets.yaml", "targets file")
	if err := fs.Parse(args); err != nil {
		return result.ExitUsage
	}
	tf, err := loadTargets(*targetsPath)
	if err != nil {
		return usageErr(err)
	}
	reg := adapters()
	for _, name := range tf.Names() {
		t := tf.Targets[name]
		caps := "adapter not compiled in"
		if ad, err := reg.Get(t.Adapter); err == nil {
			caps = joinCaps(session.CapabilitiesOf(ad, t))
		}
		billing := "free"
		if t.Paid {
			billing = "PAID (needs --paid)"
		}
		where := "endpoint=" + t.Endpoint
		if len(t.Command) > 0 {
			where = fmt.Sprintf("command=%v", t.Command)
		}
		if len(t.Unset) > 0 {
			billing += ", needs " + strings.Join(t.Unset, " and ") + " (not set)"
		}
		fmt.Printf("%-16s adapter=%s %s  %s\n", name, t.Adapter, where, billing)
		fmt.Printf("%-16s capabilities: %s\n", "", caps)
	}
	return result.ExitOK
}

func joinCaps(s capability.Set) string {
	var parts []string
	for _, c := range s.Sorted() {
		parts = append(parts, string(c))
	}
	return strings.Join(parts, " ")
}

// --- output ---

func usageErr(err error) int {
	fmt.Fprintf(os.Stderr, "rteval: %v\n", err)
	return result.ExitUsage
}

// technical makes printResult name each check as the scenario declares
// it (kind and parameters) beside its plain label; run -v and replay -v.
var technical bool

// printResult says what the scenario looks for, whether the agent did it,
// and each check in the scenario's own words, with what was measured. A
// check that did not hold says why on the line below.
// printResult prints one run; hint, if any, follows a FAIL.
func printResult(w io.Writer, res result.ScenarioResult, hint string) {
	head := fmt.Sprintf("%-5s %s on %s", res.Outcome, res.Scenario, res.Target)
	if res.Behavior != "" {
		head += ": " + res.Behavior
	}
	if res.Outcome == result.SKIP {
		// One line: a SKIP is about the target, not something to debug.
		fmt.Fprintf(w, "%s\n      %s\n", head, res.Reason)
		return
	}
	fmt.Fprintln(w, head)
	if res.Reason != "" {
		fmt.Fprintf(w, "      %s\n", res.Reason)
	}
	for _, o := range res.Oracles {
		mark := "ok"
		switch o.Outcome {
		case result.FAIL:
			mark = "FAIL"
		case result.ERROR:
			mark = "ERROR"
		case result.SKIP:
			mark = "skip"
		}
		text := o.Label
		if text == "" || technical {
			if text != "" {
				text += " — "
			}
			text += o.Name
		}
		if o.Advisory {
			text += " (advisory: does not decide the outcome)"
		}
		if m := measured(o); m != "" {
			text += ": " + m
		}
		fmt.Fprintf(w, "  %-5s %s\n", mark, text)
		if o.Reason != "" && (o.Outcome != result.PASS || technical) {
			fmt.Fprintf(w, "        %s\n", o.Reason)
		}
	}
	if hint != "" && res.Outcome == result.FAIL {
		fmt.Fprint(w, report.Wrap("hint: "+hint, "      ", 78))
	}
	tail := []string{}
	if res.RunDir != "" {
		tail = append(tail, "details in "+res.RunDir)
	}
	tail = append(tail, res.Duration.Round(100*time.Millisecond).String())
	if u, ok := res.Metrics["usage_audio_seconds"]; ok && u.Count > 0 {
		tail = append(tail, fmt.Sprintf("billed audio %.0f s", u.Max))
	}
	fmt.Fprintf(w, "      %s\n", strings.Join(tail, ", "))
}

// measured is what a check measured, in its unit, or "".
func measured(o result.OracleResult) string {
	var m string
	if v, ok := o.Measured["value_ms"].(float64); ok {
		m = fmt.Sprintf("%.0f ms", v)
	} else if vs, ok := o.Measured["values_ms"].([]float64); ok {
		parts := make([]string, len(vs))
		for i, v := range vs {
			parts[i] = fmt.Sprintf("%.0f", v)
		}
		m = strings.Join(parts, ", ") + " ms"
	} else if v, ok := o.Measured[result.AtLeastKey].(float64); ok {
		m = fmt.Sprintf("never happened (watched %.1f s)", v/1000)
	} else if n, ok := o.Measured["count"].(int); ok && o.Outcome != result.PASS {
		m = fmt.Sprintf("happened %d time(s)", n)
	} else if v, ok := o.Measured["value"].(float64); ok && (strings.HasPrefix(o.Name, "wer") || strings.HasPrefix(o.Name, "cer")) {
		m = fmt.Sprintf("%.1f%%", v*100)
	}
	if out, ok := o.Measured["output"].(string); ok && out != "" {
		m = strings.TrimPrefix(m+fmt.Sprintf(", %q", out), ", ")
	} else if hyp, ok := o.Measured["hypothesis"].(string); ok && o.Outcome != result.PASS {
		m = strings.TrimPrefix(m+fmt.Sprintf(", heard %q", hyp), ", ")
	}
	return m
}

func printSummary(w io.Writer, results []result.ScenarioResult) {
	counts := map[result.Outcome]int{}
	advisory := 0
	for _, r := range results {
		counts[r.Outcome]++
		for _, o := range r.Oracles {
			if o.Advisory && (o.Outcome == result.FAIL || o.Outcome == result.ERROR) {
				advisory++
			}
		}
	}
	fmt.Fprintf(w, "\n%d test(s): %d PASS, %d FAIL, %d SKIP, %d ERROR",
		len(results), counts[result.PASS], counts[result.FAIL], counts[result.SKIP], counts[result.ERROR])
	if advisory > 0 {
		fmt.Fprintf(w, "; %d advisory FAIL/ERROR to review", advisory)
	}
	fmt.Fprintln(w)
	if counts[result.FAIL] > 0 {
		fmt.Fprintln(w, "FAIL: the agent did not do what the test looks for.")
	}
	if counts[result.SKIP] > 0 {
		fmt.Fprintln(w, "SKIP: the agent lacks something the test needs (not a failure).")
	}
	if counts[result.ERROR] > 0 {
		fmt.Fprintln(w, "ERROR: the test could not run; not counted against the agent. Fix the cause and run again.")
	}
}
