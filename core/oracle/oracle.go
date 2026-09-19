// Package oracle defines how a scenario's oracles are constructed and
// applied to a timeline (design §16). Concrete oracles live in evaluator
// packages and are registered by the CLI.
package oracle

import (
	"fmt"
	"sort"
	"sync"

	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

// Oracle judges a completed timeline.
type Oracle interface {
	// Name is a human-readable label, e.g. "latency(user.audio.started->agent.audio.stopped)".
	Name() string
	Evaluate(recs []timeline.Record) result.OracleResult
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

// EvaluateAll runs every oracle and returns the results in order.
func EvaluateAll(oracles []Oracle, recs []timeline.Record) []result.OracleResult {
	out := make([]result.OracleResult, 0, len(oracles))
	for _, o := range oracles {
		res := o.Evaluate(recs)
		if res.Name == "" {
			res.Name = o.Name()
		}
		out = append(out, res)
	}
	return out
}
