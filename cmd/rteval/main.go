// Command rteval is the CLI for the realtime AI evaluation framework.
package main

import (
	"context"
	"fmt"
	"os"
	"runtime/debug"

	"github.com/tendant/rteval/core/result"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

type command struct {
	group string
	name  string
	short string
	run   func(ctx context.Context, args []string) int
}

var commands []command

// groups orders the help by what a user is doing.
var groups = []string{"Start", "Test an agent", "Look at results", "More"}

func init() {
	commands = []command{
		{"Start", "mock", "serve free mock agents to try rteval without keys", cmdMock},
		{"Start", "init", "ask what your agent is built on; write targets.yaml with it, and .env.example", cmdInit},
		{"Start", "list", "list the built-in benchmarks and tests", cmdList},
		{"Start", "targets", "list the agents in targets.yaml and what each can do", cmdTargets},
		{"Test an agent", "bench", "run a benchmark against one or more agents and compare them", cmdBench},
		{"Test an agent", "run", "run tests against one agent (--repeat N to run each several times)", cmdRun},
		{"Test an agent", "gate", "check one agent against a baseline run and exit 1 on a regression (for CI)", cmdGate},
		{"Test an agent", "conform", "check a bridge to your own agent before testing it", cmdConform},
		{"Look at results", "report", "write an HTML page of a benchmark or run", cmdReport},
		{"Look at results", "compare", "compare two results and exit 1 on a regression", cmdCompare},
		{"Look at results", "replay", "re-check a saved run without calling the agent again", cmdReplay},
		{"More", "matrix", "run tests against several agents and tabulate pass/fail", cmdMatrix},
		{"More", "load", "run many simultaneous calls against one agent", cmdLoad},
		{"More", "speak", "write the speech a test's say: line sends, to listen to", cmdSpeak},
		{"More", "version", "print version", cmdVersion},
	}
}

func main() {
	version = moduleVersion(version, debug.ReadBuildInfo)
	os.Exit(run(os.Args[1:]))
}

// moduleVersion is the version set at build time, or for a binary from
// `go install ...@v1.2.3` the module version Go recorded in it.
func moduleVersion(set string, read func() (*debug.BuildInfo, bool)) string {
	if set != "dev" {
		return set
	}
	if bi, ok := read(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return set
}

func run(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		usage()
		return result.ExitUsage
	}
	if err := loadDotEnv(".env"); err != nil {
		fmt.Fprintf(os.Stderr, "rteval: .env: %v\n", err)
		return result.ExitUsage
	}
	for _, c := range commands {
		if c.name == args[0] {
			return c.run(context.Background(), args[1:])
		}
	}
	fmt.Fprintf(os.Stderr, "rteval: unknown command %q\n\n", args[0])
	usage()
	return result.ExitUsage
}

func usage() {
	w := os.Stderr
	fmt.Fprintln(w, "rteval tests a voice agent the way a caller experiences it.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "usage: rteval <command> [flags]   (rteval <command> -h for its flags)")
	for _, g := range groups {
		fmt.Fprintf(w, "\n%s:\n", g)
		for _, c := range commands {
			if c.group == g {
				fmt.Fprintf(w, "  %-10s %s\n", c.name, c.short)
			}
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "First time? rteval mock &  then  rteval bench voice-agent-smoke --targets mock,mock-live")
}

func cmdVersion(_ context.Context, _ []string) int {
	fmt.Println("rteval", version)
	return result.ExitOK
}
