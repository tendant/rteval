// Command rteval is the CLI for the realtime AI evaluation framework.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/tendant/rteval/core/result"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

type command struct {
	name  string
	short string
	run   func(ctx context.Context, args []string) int
}

var commands []command

func init() {
	commands = []command{
		{"init", "write targets.yaml and .env.example to start from", cmdInit},
		{"list", "list the built-in benchmarks, scenarios and load profiles", cmdList},
		{"mock", "serve the free mock agents the mock-* targets use", cmdMock},
		{"run", "run scenarios against one target (--repeat N for percentiles)", cmdRun},
		{"matrix", "run scenarios against several targets and tabulate", cmdMatrix},
		{"bench", "run a benchmark: repeatable, comparable latency across targets", cmdBench},
		{"load", "run a load profile (many virtual users) against one target", cmdLoad},
		{"compare", "compare metrics of a baseline and a candidate run set", cmdCompare},
		{"report", "write an HTML report of a benchmark, matrix, summary or run", cmdReport},
		{"replay", "re-evaluate oracles from a saved run artifact", cmdReplay},
		{"speak", "write text as the speech a scenario's say: sends", cmdSpeak},
		{"targets", "list configured targets and their capabilities", cmdTargets},
		{"conform", "check an external bridge against the protocol", cmdConform},
		{"version", "print version", cmdVersion},
	}
}

func main() {
	os.Exit(run(os.Args[1:]))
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
	fmt.Fprintln(os.Stderr, "usage: rteval <command> [flags]")
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, "commands:")
	for _, c := range commands {
		fmt.Fprintf(os.Stderr, "  %-10s %s\n", c.name, c.short)
	}
}

func cmdVersion(_ context.Context, _ []string) int {
	fmt.Println("rteval", version)
	return result.ExitOK
}
