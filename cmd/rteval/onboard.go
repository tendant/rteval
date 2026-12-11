package main

import (
	"context"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/tendant/rteval"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/testtarget"
)

// --- init ---

func cmdInit(_ context.Context, args []string) int {
	fs := newFlags("init")
	force := fs.Bool("force", false, "overwrite files that already exist")
	all := fs.Bool("scenarios", false, "also copy the built-in scenarios, benchmarks, profiles and fixtures, to edit or add to")
	agent := fs.String("agent", "", "what your agent is built on, without asking: "+strings.Join(agentKeys(), ", "))
	endpoint := fs.String("endpoint", "", "your agent's WebSocket URL (the server's, for LiveKit), with --agent pipecat, livekit or canonical")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval init [dir] [--agent KIND [--endpoint URL]] [--scenarios] [--force]")
		fmt.Fprintln(os.Stderr, "writes targets.yaml and .env.example (default: the current directory);")
		fmt.Fprintln(os.Stderr, "asks what your agent is built on and adds it to targets.yaml as my-agent")
		fs.PrintDefaults()
	}
	paths, err := parseInterspersed(fs, args)
	if err != nil || len(paths) > 1 {
		fs.Usage()
		return result.ExitUsage
	}
	kind, _ := findAgentKind("none")
	if *agent != "" {
		k, ok := findAgentKind(*agent)
		if !ok {
			return usageErr(fmt.Errorf("--agent %s: not one of %s", *agent, strings.Join(agentKeys(), ", ")))
		}
		kind = k
		if *endpoint != "" && k.endpoint == "" {
			return usageErr(fmt.Errorf("--endpoint: --agent %s has no endpoint to set", k.key))
		}
		if k.endpoint != "" {
			if *endpoint == "" {
				*endpoint = k.endpoint
			}
			if err := checkEndpoint(*endpoint); err != nil {
				return usageErr(fmt.Errorf("--endpoint: %w", err))
			}
		}
	} else if *endpoint != "" {
		return usageErr(fmt.Errorf("--endpoint needs --agent"))
	}
	dir := "."
	if len(paths) == 1 {
		dir = paths[0]
	}
	targets, err := rteval.Bundle.ReadFile(defaultTargets)
	if err != nil {
		return usageErr(err)
	}
	bridge, err := rteval.Bundle.ReadFile(exampleBridge)
	if err != nil {
		return usageErr(err)
	}
	lkBridge, err := rteval.Bundle.ReadFile(livekitBridge)
	if err != nil {
		return usageErr(err)
	}
	// The example bridge is the starting point for connecting an agent
	// rteval has no adapter for; targets.yaml's toy-agent runs it.
	files := map[string][]byte{
		defaultTargets: targets,
		".env.example": envExample(string(targets)),
		exampleBridge:  bridge,
		livekitBridge:  lkBridge,
	}
	if *all {
		files, err = withBundle(files)
		if err != nil {
			return usageErr(err)
		}
	}
	exists := func() error {
		if *force {
			return nil
		}
		for n := range files {
			if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(n))); err == nil {
				return fmt.Errorf("%s exists (--force overwrites)", filepath.Join(dir, filepath.FromSlash(n)))
			}
		}
		return nil
	}
	// Refuse before asking, so no answer is wasted.
	if err := exists(); err != nil {
		return usageErr(err)
	}
	if *agent == "" && isTerminal(os.Stdin) {
		kind, *endpoint, err = askAgent(os.Stdin, os.Stdout)
		if err != nil {
			return usageErr(err)
		}
		fmt.Println()
	}
	if kind.entry != nil {
		files[defaultTargets] = append(files[defaultTargets], kind.entry(*endpoint)...)
	}
	if kind.key == "bridge" {
		files[myBridge] = bridge
		if err := exists(); err != nil {
			return usageErr(err)
		}
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		dst := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return usageErr(err)
		}
		if err := os.WriteFile(dst, files[n], 0o644); err != nil {
			return usageErr(err)
		}
	}
	wrote := []string{filepath.Join(dir, defaultTargets), filepath.Join(dir, ".env.example"), filepath.Join(dir, exampleBridge), filepath.Join(dir, livekitBridge)}
	if kind.key == "bridge" {
		wrote = append(wrote, filepath.Join(dir, myBridge))
	}
	if *all {
		wrote = append(wrote, fmt.Sprintf("%d built-in files under %s", len(files)-len(wrote), dir))
	}
	fmt.Printf("wrote %s and %s\n", strings.Join(wrote[:len(wrote)-1], ", "), wrote[len(wrote)-1])
	if kind.entry != nil {
		fmt.Printf("added your agent to targets.yaml as %s\n", myAgent)
	}
	fmt.Print(`
try it, free:
  rteval mock &                                              # mock agents on :9000, no keys
  rteval bench voice-agent-smoke --targets mock,mock-live    # a first benchmark
  rteval report runs/bench-*/                                # an HTML page of it

test your own agent:
` + kind.next)
	switch {
	case kind.entry != nil:
		fmt.Print(`
compare it with a provider:
  cp .env.example .env                                       # fill in the keys you have
  rteval bench voice-agent-smoke --targets my-agent,openai-live --paid

gate its releases in CI:
  rteval gate --workflow                                     # a GitHub Actions workflow for your repo
`)
	case kind.key == "none":
		fmt.Print(`
compare providers:
  cp .env.example .env                                       # fill in the keys you have
  rteval bench voice-agent-smoke --targets openai-live --paid
`)
	}
	return result.ExitOK
}

// exampleBridge is the bundled example bridge, at the path targets.yaml's
// toy-agent runs it from; livekitBridge is the LiveKit bridge, at the path
// my-livekit-agent runs it from.
const (
	exampleBridge = "bridges/toy_agent_bridge.py"
	livekitBridge = "bridges/livekit_bridge.py"
)

// withBundle adds every built-in file except the targets file.
func withBundle(files map[string][]byte) (map[string][]byte, error) {
	err := fs.WalkDir(rteval.Bundle, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == defaultTargets {
			return err
		}
		b, err := rteval.Bundle.ReadFile(p)
		files[p] = b
		return err
	})
	return files, err
}

var envRef = regexp.MustCompile(`\$\{([A-Z_][A-Z0-9_]*)(:-([^}]*))?\}`)

// envExample lists the variables the targets file reads: those without a
// default first (API keys), then the optional ones with their defaults.
func envExample(targets string) []byte {
	need := map[string]bool{}
	opt := map[string]string{}
	for _, m := range envRef.FindAllStringSubmatch(targets, -1) {
		if m[2] == "" {
			need[m[1]] = true
		} else {
			opt[m[1]] = m[3]
		}
	}
	var b strings.Builder
	b.WriteString("# Copy to .env and fill in what you use; rteval reads .env from the\n")
	b.WriteString("# working directory. Keep .env out of version control.\n\n")
	b.WriteString("# Needed by the targets that use them (real services bill: --paid).\n")
	for _, k := range sortedKeys(need) {
		fmt.Fprintf(&b, "%s=\n", k)
	}
	b.WriteString("\n# Optional; the defaults are shown.\n")
	for _, k := range sortedKeys(opt) {
		if need[k] {
			continue
		}
		fmt.Fprintf(&b, "# %s=%s\n", k, opt[k])
	}
	return []byte(b.String())
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// --- list ---

// benchOrder lists the voice agent benchmarks from first check to full run;
// others follow in name order.
var benchOrder = []string{"voice-agent-smoke", "voice-agent-latency", "voice-agent-hearing", "voice-agent-tasks", "voice-agent-full"}

var scenarioDirOrder = []string{"turn-taking", "hearing", "real", "golden", "golden/dialog"}

var scenarioDirCaption = map[string]string{
	"turn-taking":   "when the agent speaks and stops",
	"hearing":       "spoken details in clean, phone and noisy audio",
	"real":          "tasks and corrections, spoken",
	"golden":        "the free suite CI runs on the mocks; also speech-to-text, TTS, translation",
	"golden/dialog": "a text dialog for the mocks",
}

// ordered puts names (by stem or as given) in the order of first, then the
// rest in their existing order.
func ordered(items, first []string) []string {
	key := func(s string) string { return strings.TrimSuffix(path.Base(s), ".yaml") }
	if len(items) > 0 && !strings.HasSuffix(items[0], ".yaml") {
		key = func(s string) string { return s }
	}
	var out []string
	used := map[string]bool{}
	for _, f := range first {
		for _, it := range items {
			if !used[it] && key(it) == f {
				out = append(out, it)
				used[it] = true
			}
		}
	}
	for _, it := range items {
		if !used[it] {
			out = append(out, it)
		}
	}
	return out
}

func cmdList(_ context.Context, args []string) int {
	fs := newFlags("list")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval list")
		fmt.Fprintln(os.Stderr, "lists the built-in benchmarks, scenarios and load profiles; name them in bench, run and load")
	}
	if _, err := parseInterspersed(fs, args); err != nil {
		return result.ExitUsage
	}
	fmt.Println("benchmarks (rteval bench NAME --targets ...):")
	for _, f := range ordered(bundleGlob("benchmarks/*.yaml"), benchOrder) {
		b, _ := rteval.Bundle.ReadFile(f)
		fmt.Printf("  %-26s %s\n", stemOf(f), firstComment(string(b)))
	}
	fmt.Println("\nscenarios (rteval run NAME or DIR --target ...):")
	var dirs []string
	byDir := map[string][]string{}
	for _, f := range append(bundleGlob("scenarios/*/*.yaml"), bundleGlob("scenarios/*/*/*.yaml")...) {
		d := strings.TrimPrefix(path.Dir(f), "scenarios/")
		if _, ok := byDir[d]; !ok {
			dirs = append(dirs, d)
		}
		byDir[d] = append(byDir[d], f)
	}
	sort.Strings(dirs)
	dirs = ordered(dirs, scenarioDirOrder)
	for _, d := range dirs {
		fmt.Printf("  %-28s %s\n", d+"/", scenarioDirCaption[d])
		for _, f := range byDir[d] {
			b, _ := rteval.Bundle.ReadFile(f)
			var s struct {
				Name     string `yaml:"name"`
				Behavior string `yaml:"behavior"`
			}
			yaml.Unmarshal(b, &s)
			name := s.Name
			if name == "" {
				name = stemOf(f)
			}
			fmt.Printf("    %-26s %s\n", name, s.Behavior)
		}
	}
	fmt.Println("\nload profiles (rteval load NAME --target ...):")
	for _, f := range bundleGlob("profiles/*.yaml") {
		fmt.Printf("  %s\n", stemOf(f))
	}
	return result.ExitOK
}

func bundleGlob(pattern string) []string {
	m, _ := fs.Glob(rteval.Bundle, pattern)
	sort.Strings(m)
	return m
}

func stemOf(f string) string { return strings.TrimSuffix(path.Base(f), path.Ext(f)) }

// firstComment is the first sentence of a file's leading comment, without
// parenthesised references such as "(benchmark B5, docs/...)".
func firstComment(doc string) string {
	var parts []string
	for _, line := range strings.Split(doc, "\n") {
		if !strings.HasPrefix(line, "#") {
			break
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "#"))
		if line == "" {
			break
		}
		parts = append(parts, line)
	}
	text := parenRef.ReplaceAllString(strings.Join(parts, " "), "")
	if i := strings.IndexAny(text, ".:"); i > 0 {
		text = text[:i]
	}
	return strings.TrimSpace(text)
}

var parenRef = regexp.MustCompile(` ?\([^)]*\)`)

// --- mock ---

func cmdMock(ctx context.Context, args []string) int {
	fs := newFlags("mock")
	addr := fs.String("addr", "127.0.0.1:9000", "listen address (the mock targets in targets.yaml expect :9000)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval mock [--addr HOST:PORT]")
		fmt.Fprintln(os.Stderr, "serves the mock agents, judge and backend the mock-* targets use; free, no keys")
		fs.PrintDefaults()
	}
	if _, err := parseInterspersed(fs, args); err != nil {
		return result.ExitUsage
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	bound, err := testtarget.ListenAndServe(ctx, *addr, testtarget.Handler(testtarget.DefaultConfig(), log.Printf))
	if err != nil {
		fmt.Fprintf(os.Stderr, "rteval: mock: %v\n", err)
		return result.ExitError
	}
	fmt.Printf("rteval mock listening on %s: targets mock, mock-live, mock-zoom and the other mock-* in targets.yaml\n", bound)
	fmt.Println("override behaviour per connection with query params, e.g. ?stop_latency=500ms; Ctrl-C stops")
	<-ctx.Done()
	return result.ExitOK
}
