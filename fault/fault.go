// Package fault injects faults into a run without the adapter or the
// target knowing (design §26). The runner attaches a Spec to the context
// it opens the session with; transports look for it and wrap their
// connections. Only client-side and network faults live here; service
// faults belong to the target (the mocks expose them as query knobs).
package fault

import (
	"context"
	"math/rand"
	"sync"
	"time"
)

// Spec is the set of faults active for one session.
type Spec struct {
	Network *Network
	Client  *Client
}

// Network delays traffic in both directions. Latency is one-way; Jitter
// is added uniformly in [0, Jitter). Order is preserved.
type Network struct {
	Latency time.Duration
	Jitter  time.Duration
	Seed    int64
}

// Client misbehaves on purpose: it may drop the connection after a delay,
// or read slowly (a fixed pause per received message, so backlog builds).
type Client struct {
	DisconnectAfter time.Duration
	SlowReader      time.Duration
}

// IsZero reports whether the spec injects nothing.
func (s *Spec) IsZero() bool {
	return s == nil || (s.Network == nil && s.Client == nil)
}

// String describes the spec for timeline attributes.
func (s *Spec) String() string {
	if s.IsZero() {
		return ""
	}
	out := ""
	if n := s.Network; n != nil {
		out += "network(latency=" + n.Latency.String()
		if n.Jitter > 0 {
			out += " jitter=" + n.Jitter.String()
		}
		out += ") "
	}
	if c := s.Client; c != nil {
		out += "client("
		if c.DisconnectAfter > 0 {
			out += "disconnect_after=" + c.DisconnectAfter.String() + " "
		}
		if c.SlowReader > 0 {
			out += "slow_reader=" + c.SlowReader.String() + " "
		}
		out = out[:len(out)-1] + ") "
	}
	return out[:len(out)-1]
}

type ctxKey struct{}

// With attaches a spec to ctx.
func With(ctx context.Context, s *Spec) context.Context {
	if s.IsZero() {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, s)
}

// FromContext returns the spec attached to ctx, or nil.
func FromContext(ctx context.Context) *Spec {
	s, _ := ctx.Value(ctxKey{}).(*Spec)
	return s
}

// Delayer schedules deliveries after a latency with jitter, preserving
// order: a message is never delivered before the one scheduled ahead of it.
type Delayer struct {
	net  Network
	mu   sync.Mutex
	rng  *rand.Rand
	last time.Time
}

// NewDelayer creates a delayer for a network fault.
func NewDelayer(n Network) *Delayer {
	seed := n.Seed
	if seed == 0 {
		seed = 1
	}
	return &Delayer{net: n, rng: rand.New(rand.NewSource(seed))}
}

// Next returns when the next message should be delivered.
func (d *Delayer) Next() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	delay := d.net.Latency
	if d.net.Jitter > 0 {
		delay += time.Duration(d.rng.Int63n(int64(d.net.Jitter)))
	}
	at := time.Now().Add(delay)
	if at.Before(d.last) {
		at = d.last
	}
	d.last = at
	return at
}

// Wait blocks until at, or ctx is done.
func Wait(ctx context.Context, at time.Time) error {
	d := time.Until(at)
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
