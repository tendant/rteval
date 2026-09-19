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
		{"run", "run a scenario against a target", cmdRun},
		{"replay", "re-evaluate oracles from a saved run artifact", cmdReplay},
		{"targets", "list configured targets and their capabilities", cmdTargets},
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

func notImplemented(name string) func(context.Context, []string) int {
	return func(_ context.Context, _ []string) int {
		fmt.Fprintf(os.Stderr, "rteval %s: not implemented yet\n", name)
		return result.ExitUsage
	}
}

var (
	cmdRun     = notImplemented("run")
	cmdReplay  = notImplemented("replay")
	cmdTargets = notImplemented("targets")
)
