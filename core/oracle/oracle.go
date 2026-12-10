// Package oracle defines how a scenario's oracles are constructed and
// applied to a timeline (design §16). Concrete oracles live in evaluator
// packages and are registered by the CLI.
package oracle

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"sync"

	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

// Input is everything an oracle may inspect: the timeline and, for signal
// oracles (design §16), the run's media directory. Media is stored apart
// from the timeline (§14.4); MediaPath resolves a captured file.
type Input struct {
	Records  []timeline.Record
	MediaDir string
	// RunDir is the artifact directory; state oracles read state.json there.
	RunDir string
	// Judge, when set, is the model judge chosen for this run (--judge);
	// judge oracles SKIP without one unless the artifact already holds
	// their verdict (replay).
	Judge Judge
}

// Judge asks a model one question and returns its answer (design §16).
// It is backed by a target, so endpoints, models and keys stay in the
// targets file.
type Judge interface {
	// Identity names the judge for execution identity: at least "target",
	// and "model" when known.
	Identity() map[string]string
	Ask(ctx context.Context, prompt string) (string, error)
}

// MediaPath returns the path of a media file such as "output.wav", or ""
// when the run has no media directory.
func (in Input) MediaPath(name string) string {
	if in.MediaDir == "" {
		return ""
	}
	return filepath.Join(in.MediaDir, name)
}

// Oracle judges a completed run.
type Oracle interface {
	// Name is a human-readable label, e.g. "latency(user.audio.started->agent.audio.stopped)".
	Name() string
	Evaluate(in Input) result.OracleResult
}

// Factory builds an oracle from its scenario declaration.
type Factory func(decl scenario.Oracle) (Oracle, error)

// Registry maps oracle kinds to factories.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry { return &Registry{factories: map[string]Factory{}} }

// Register adds a factory; duplicates panic (programming error).
func (r *Registry) Register(kind string, f Factory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.factories[kind]; dup {
		panic(fmt.Sprintf("oracle: kind %q registered twice", kind))
	}
	r.factories[kind] = f
}

// Kinds lists registered kinds in lexical order.
func (r *Registry) Kinds() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.factories))
	for k := range r.factories {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Build constructs every oracle declared by the scenario. It fails fast on
// the first unknown kind or bad parameters so misconfiguration is an ERROR
// before execution, not a FAIL after.
func (r *Registry) Build(s *scenario.Scenario) ([]Oracle, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Oracle, 0, len(s.Oracles))
	for i, decl := range s.Oracles {
		f, ok := r.factories[decl.Kind]
		if !ok {
			return nil, fmt.Errorf("oracles[%d]: unknown oracle kind %q (have %v)", i, decl.Kind, r.Kinds())
		}
		o, err := f(decl)
		if err != nil {
			return nil, fmt.Errorf("oracles[%d] (%s): %w", i, decl.Kind, err)
		}
		out = append(out, o)
	}
	return out, nil
}

// Label gives each result the `label:` of the scenario oracle it came
// from; results are in the order of s.Oracles, as Build and EvaluateAll
// keep it.
func Label(s *scenario.Scenario, results []result.OracleResult) {
	for i := range results {
		if i >= len(s.Oracles) {
			return
		}
		if l, ok := s.Oracles[i].Params["label"].(string); ok {
			results[i].Label = l
		}
	}
}

// EvaluateAll runs every oracle and returns the results in order.
func EvaluateAll(oracles []Oracle, in Input) []result.OracleResult {
	out := make([]result.OracleResult, 0, len(oracles))
	for _, o := range oracles {
		res := o.Evaluate(in)
		if res.Name == "" {
			res.Name = o.Name()
		}
		out = append(out, res)
	}
	return out
}
