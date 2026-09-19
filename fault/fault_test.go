package fault

import (
	"context"
	"testing"
	"time"
)

func TestSpecContextAndString(t *testing.T) {
	if FromContext(context.Background()) != nil {
		t.Error("empty ctx")
	}
	var empty *Spec
	if !empty.IsZero() || With(context.Background(), empty) != context.Background() {
		t.Error("zero spec should not attach")
	}
	s := &Spec{Network: &Network{Latency: 100 * time.Millisecond, Jitter: 20 * time.Millisecond},
		Client: &Client{DisconnectAfter: 3 * time.Second, SlowReader: 50 * time.Millisecond}}
	if got := FromContext(With(context.Background(), s)); got != s {
		t.Error("round trip")
	}
	want := "network(latency=100ms jitter=20ms) client(disconnect_after=3s slow_reader=50ms)"
	if s.String() != want {
		t.Errorf("%q", s.String())
	}
}

func TestDelayerOrderAndRange(t *testing.T) {
	d := NewDelayer(Network{Latency: 10 * time.Millisecond, Jitter: 5 * time.Millisecond, Seed: 7})
	prev := time.Time{}
	for i := 0; i < 50; i++ {
		now := time.Now()
		at := d.Next()
		if at.Before(prev) {
			t.Fatal("order not preserved")
		}
		if delay := at.Sub(now); delay < 10*time.Millisecond-time.Millisecond || delay > 15*time.Millisecond+time.Millisecond {
			if at.Equal(prev) {
				continue // held back to preserve order
			}
			t.Fatalf("delay %v out of range", delay)
		}
		prev = at
	}
	start := time.Now()
	if err := Wait(context.Background(), start.Add(20*time.Millisecond)); err != nil || time.Since(start) < 20*time.Millisecond {
		t.Error("wait too short")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Wait(ctx, time.Now().Add(time.Second)); err == nil {
		t.Error("cancelled wait should error")
	}
}
