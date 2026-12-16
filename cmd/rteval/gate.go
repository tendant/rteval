package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tendant/rteval"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/report"
)

// gateWorkflow is the bundled GitHub Actions workflow, and where
// `rteval gate --workflow` writes it.
const (
	gateWorkflow       = "ci/rteval-gate.yml"
	gatePairedWorkflow = "ci/rteval-gate-paired.yml"
	gateWorkflowPath   = ".github/workflows/rteval-gate.yml"
)

// gateFile is the gate's verdict, written next to the benchmark result.
const gateFile = "gate.json"

func cmdGate(ctx context.Context, args []string) int {
	fs := newFlags("gate")
	targetName := fs.String("target", "", "the agent to check, from targets.yaml (required)")
	baseline := fs.String("baseline", "", "an earlier gate's output directory or bench.json; missing means no baseline yet")
	against := fs.String("against", "", "paired: a target running the reference version (main), measured in the same run, taking turns")
	tolerance := fs.Float64("tolerance", 0.10, "a latency regresses when its median rises by more than this fraction")
	strict := fs.Bool("strict", false, "also block on any FAIL, not only on more FAILs than the baseline")
	out := fs.String("out", "rteval-gate", "directory for bench.json, gate.json and summary.md: keep it as the next baseline")
	summary := fs.String("summary", os.Getenv("GITHUB_STEP_SUMMARY"), "also append the Markdown summary to this file (default $GITHUB_STEP_SUMMARY)")
	commit := fs.String("commit", os.Getenv("GITHUB_SHA"), "the commit measured, recorded for later comparisons (default $GITHUB_SHA)")
	wait := fs.Duration("wait", 0, "wait up to this long for the agent's port to accept connections first")
	workflow := fs.Bool("workflow", false, "write "+gateWorkflowPath+" for GitHub Actions and exit")
	paired := fs.Bool("paired", false, "with --workflow, a workflow that runs main's agent next to the pull request's (--against)")
	force := fs.Bool("force", false, "with --workflow, overwrite the file")
	start := fs.String("start", "", "with --workflow, the shell command that starts your agent in the background")
	targetsPath := fs.String("targets-file", "targets.yaml", "targets file")
	runsDir := fs.String("runs-dir", "runs", "directory under which the benchmark's directory is created")
	paid := fs.Bool("paid", false, "allow a target marked paid: true (it bills per session)")
	noProbe := fs.Bool("no-probe", false, "skip the TCP connect probe of the endpoint")
	judgeName := fs.String("judge", "", "target that answers judge oracles (none: they SKIP)")
	verbose := fs.Bool("v", false, "log step progress")
	voice := voiceFlag(fs)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval gate <benchmark> --target NAME [--baseline DIR | --against NAME] [flags]")
		fmt.Fprintln(os.Stderr, "       rteval gate --workflow [--paired] [--target NAME]")
		fmt.Fprintln(os.Stderr, "runs a benchmark against one agent and compares it with a baseline run; exits 1")
		fmt.Fprintln(os.Stderr, "when a latency got slower or a test passes less often, beyond noise, and 2 when")
		fmt.Fprintln(os.Stderr, "sessions ended in ERROR. Made for CI: see --workflow")
		fs.PrintDefaults()
	}
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return result.ExitUsage
	}
	if *workflow {
		if len(paths) > 0 {
			fs.Usage()
			return result.ExitUsage
		}
		if *start != "" && *paired {
			return usageErr(fmt.Errorf("--start: the paired workflow starts two agents; edit its step"))
		}
		return writeGateWorkflow(*targetName, *start, *paired, *force)
	}
	if len(paths) != 1 || *targetName == "" {
		fs.Usage()
		return result.ExitUsage
	}
	if *against != "" && *baseline != "" {
		return usageErr(fmt.Errorf("--against and --baseline: give one, a target to run alongside or an earlier run"))
	}
	if *against == *targetName && *against != "" {
		return usageErr(fmt.Errorf("--against %s is the target itself", *against))
	}
	names := []string{*targetName}
	if *against != "" {
		// The reference first: the benchmark compares the others with it.
		names = []string{*against, *targetName}
	}

	var base *report.Bench
	baseCommit := ""
	if *baseline != "" {
		base, baseCommit, err = loadBaseline(*baseline)
		if err != nil {
			return usageErr(err)
		}
		if base == nil {
			fmt.Fprintf(os.Stderr, "gate: no baseline at %s yet; this run can become one\n", *baseline)
		}
	}
	if *wait > 0 {
		tf, err := loadTargets(*targetsPath)
		if err != nil {
			return usageErr(err)
		}
		for _, name := range names {
			t, err := tf.Get(name)
			if err != nil {
				return usageErr(err)
			}
			if err := waitForAgent(ctx, t, *wait); err != nil {
				fmt.Fprintf(os.Stderr, "rteval: gate: %v\n", err)
				return result.ExitError
			}
		}
	}

	b, dir, rc := runBenchmark(ctx, paths[0], names, benchOptions{
		targetsPath: *targetsPath, runsDir: *runsDir, paid: *paid, probe: !*noProbe, judge: *judgeName, verbose: *verbose, voice: *voice})
	if b == nil {
		return rc
	}
	g := report.NewGate(base, b, *targetName, *tolerance, *strict)
	if *against != "" {
		g = report.NewPairedGate(b, *against, *targetName, *tolerance, *strict)
	}
	g.Commit, g.BaselineCommit = *commit, baseCommit

	fmt.Fprintln(os.Stdout)
	report.WriteBench(os.Stdout, b)
	fmt.Fprintf(os.Stdout, "\nbench: %s\n\n", filepath.Join(dir, report.BenchFile))
	report.WriteGate(os.Stdout, g, false)

	if err := writeGateOutput(*out, b, g); err != nil {
		fmt.Fprintf(os.Stderr, "rteval: gate: %v\n", err)
		return result.ExitError
	}
	fmt.Fprintf(os.Stdout, "\ngate: %s\n", *out)
	if *summary != "" {
		f, err := os.OpenFile(*summary, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rteval: gate: summary: %v\n", err)
			return result.ExitError
		}
		report.WriteGate(f, g, true)
		if err := f.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "rteval: gate: summary: %v\n", err)
			return result.ExitError
		}
	}
	switch {
	case b.ExitCode == result.ExitError:
		return result.ExitError
	case g.Blocked:
		return result.ExitFail
	}
	return result.ExitOK
}

// loadBaseline reads an earlier gate's output directory or a bench.json.
// A path that does not exist is no baseline yet, not an error: the first
// run of a gate has none.
func loadBaseline(path string) (*report.Bench, string, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	b, err := report.LoadBench(path)
	if err != nil {
		return nil, "", fmt.Errorf("baseline: %w", err)
	}
	if b == nil {
		return nil, "", fmt.Errorf("baseline: %s holds no benchmark result (bench.json)", path)
	}
	dir := path
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		dir = filepath.Dir(path)
	}
	var g report.Gate
	if raw, err := os.ReadFile(filepath.Join(dir, gateFile)); err == nil && json.Unmarshal(raw, &g) == nil {
		return b, g.Commit, nil
	}
	return b, "", nil
}

// writeGateOutput writes the run's bench.json, the verdict and its
// Markdown summary to dir, a fixed place a CI job can keep.
func writeGateOutput(dir string, b *report.Bench, g *report.Gate) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := report.WriteBenchJSON(filepath.Join(dir, report.BenchFile), b); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, gateFile), raw, 0o644); err != nil {
		return err
	}
	var md strings.Builder
	report.WriteGate(&md, g, true)
	return os.WriteFile(filepath.Join(dir, "summary.md"), []byte(md.String()), 0o644)
}

// agentAddr is the host:port a target's agent listens on: its endpoint,
// or for a bridge the url in its config (LiveKit's server). Empty when
// neither says.
func agentAddr(t target.Config) string {
	raw := t.Endpoint
	if raw == "" {
		raw = t.Config["url"]
	}
	u, err := url.Parse(raw)
	if raw == "" || err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" || u.Scheme == "wss" {
			port = "443"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// waitForAgent waits until the agent's port accepts a connection: in CI
// the agent starts in the background just before the gate.
func waitForAgent(ctx context.Context, t target.Config, d time.Duration) error {
	addr := agentAddr(t)
	if addr == "" {
		fmt.Fprintf(os.Stderr, "gate: %s has no endpoint to wait for\n", t.Name)
		return nil
	}
	deadline := time.Now().Add(d)
	for {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			c.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s (%s) did not accept a connection within %s: %v", t.Name, addr, d, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// writeGateWorkflow writes the GitHub Actions workflow for the gate, for
// the named target (default my-agent): against main's last run, or with
// paired, against main's agent running next to the pull request's.
func writeGateWorkflow(name, start string, paired, force bool) int {
	src := gateWorkflow
	if paired {
		src = gatePairedWorkflow
	}
	raw, err := rteval.Bundle.ReadFile(src)
	if err != nil {
		return usageErr(err)
	}
	text := pinRteval(string(raw), version)
	if name != "" && name != myAgent {
		text = strings.ReplaceAll(text, myAgent, name)
	}
	if start != "" {
		var err error
		if text, err = withStartStep(text, start); err != nil {
			return usageErr(err)
		}
	}
	if !force {
		if _, err := os.Stat(gateWorkflowPath); err == nil {
			return usageErr(fmt.Errorf("%s exists (--force overwrites)", gateWorkflowPath))
		}
	}
	if err := os.MkdirAll(filepath.Dir(gateWorkflowPath), 0o755); err != nil {
		return usageErr(err)
	}
	if err := os.WriteFile(gateWorkflowPath, []byte(text), 0o644); err != nil {
		return usageErr(err)
	}
	n := orDefault(name, myAgent)
	if paired {
		fmt.Printf(`wrote %s
next:
  add %s-main to targets.yaml: a copy of %s on a second port, for main's agent
  edit the workflow's "Start both agents" step to start both versions
  try it here first: start your agent twice, on both ports, then
    rteval gate voice-agent-latency --target %s --against %s-main
  commit the workflow; every pull request then runs the gate
`, gateWorkflowPath, n, n, n, n)
		return result.ExitOK
	}
	edit := `  edit its "Start the agent" step to start your agent in the background
`
	if start != "" {
		edit = ""
	}
	fmt.Printf(`wrote %s
next:
%s  try it here first: start your agent, then
    rteval gate voice-agent-latency --target %s
  commit the workflow; run it once on main (Actions > rteval gate > Run
  workflow) to record the first baseline
`, gateWorkflowPath, edit, n)
	return result.ExitOK
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// installable matches a version `go install pkg@v` accepts that names one
// fixed build: a release (v1.2.3) or a Go pseudo-version. A build from a
// clone reports `git describe` output or "dev", and matches neither.
var installable = regexp.MustCompile(`^v\d+\.\d+\.\d+(-(.+\.)?\d{14}-[0-9a-f]{12})?$`)

// pinRteval makes the workflow install the rteval that wrote it, so the
// gate's measurement changes only when its user upgrades. A build with
// no installable version leaves @main.
func pinRteval(text, v string) string {
	if !installable.MatchString(v) {
		return text
	}
	text = strings.Replace(text,
		"# A release (@v1.2.3) in place of @main keeps the measurement fixed.",
		"# The rteval that wrote this workflow; change the version to upgrade.", 1)
	return strings.Replace(text, "/cmd/rteval@main", "/cmd/rteval@"+v, 1)
}

// withStartStep replaces the workflow's placeholder start step, and the
// comment asking to edit it, with one that runs start.
func withStartStep(text, start string) (string, error) {
	from := strings.Index(text, "      # EDIT: start your agent")
	end := strings.Index(text, "          exit 1\n")
	if from < 0 || end < from || strings.ContainsAny(start, "\n") {
		return "", fmt.Errorf("--start: cannot place %q in the workflow", start)
	}
	step := "      - name: Start the agent\n        run: " + strconv.Quote(start) + "\n"
	text = text[:from] + step + text[end+len("          exit 1\n"):]
	return strings.Replace(text, "; edit\n# the step marked EDIT.\n", ".\n", 1), nil
}
