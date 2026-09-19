// Package session defines the canonical session and adapter interfaces
// (design §11, §12). Adapters are registered by the CLI, never imported by
// core.
package session

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
)

// Session is an open canonical session with a target.
type Session interface {
	// ID is the canonical session id used in timeline records.
	ID() string
	// Send delivers an item to the target.
	Send(ctx context.Context, item stream.Item) error
	// Receive yields items from the target. The channel is closed when the
	// session ends; a fatal *stream.Error is delivered before closing.
	Receive() <-chan stream.Item
	// Close ends the session and releases resources.
	Close() error
}

// Adapter translates between canonical semantics and a target protocol.
type Adapter interface {
	// Name is the adapter identifier used in target configuration.
	Name() string
	// Capabilities is declared statically so RUN/SKIP can be decided
	// without connecting.
	Capabilities() capability.Set
	// Open connects to the target. The adapter records target-reported
	// events on rec (design §14.2 ownership).
	Open(ctx context.Context, cfg target.Config, rec *timeline.Recorder) (Session, error)
}

// Registry maps adapter names to implementations.
type Registry struct {
	mu       sync.RWMutex
	adapters map[string]Adapter
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry { return &Registry{adapters: map[string]Adapter{}} }

// Register adds an adapter; duplicate names panic (programming error).
func (r *Registry) Register(a Adapter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.adapters[a.Name()]; dup {
		panic(fmt.Sprintf("session: adapter %q registered twice", a.Name()))
	}
	r.adapters[a.Name()] = a
}

// Get returns a registered adapter.
func (r *Registry) Get(name string) (Adapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[name]
	if !ok {
		return nil, fmt.Errorf("session: unknown adapter %q (have %v)", name, r.Names())
	}
	return a, nil
}

// Names lists registered adapters in lexical order.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.adapters))
	for n := range r.adapters {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// ToolDecl is a tool the runner offers a target for the session: the
// canonical name and, for targets that need them, example arguments.
type ToolDecl struct {
	Name      string
	Arguments map[string]any
}

type toolsKey struct{}

// WithTools attaches the tools offered for a session to the context an
// adapter opens it with; adapters that support tools announce them.
func WithTools(ctx context.Context, tools []ToolDecl) context.Context {
	if len(tools) == 0 {
		return ctx
	}
	return context.WithValue(ctx, toolsKey{}, tools)
}

// ToolsFromContext returns the tools attached by WithTools, if any.
func ToolsFromContext(ctx context.Context) []ToolDecl {
	t, _ := ctx.Value(toolsKey{}).([]ToolDecl)
	return t
}
