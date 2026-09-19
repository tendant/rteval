package websocket

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/tendant/rteval/fault"
)

// faults is the fault-injection state of a Conn (design §26). Injected
// latency must not stall the caller: outbound frames are queued and written
// by a goroutine at their release time, inbound frames are read eagerly and
// released after their arrival time plus latency, so pacing on the runner
// side is unaffected, exactly as with a real slow network.
type faults struct {
	spec *fault.Spec

	sendDelay *fault.Delayer
	recvDelay *fault.Delayer
	outbound  chan delayed
	inbound   chan delayed
	writerErr error
	writerMu  sync.Mutex
	done      chan struct{}
}

type delayed struct {
	f   Frame
	at  time.Time
	err error
}

// applyFaults wraps c's I/O according to spec. Called once at dial time.
func (c *Conn) applyFaults(spec *fault.Spec) {
	if spec.IsZero() {
		return
	}
	f := &faults{spec: spec, done: make(chan struct{})}
	c.faults = f
	if n := spec.Network; n != nil && (n.Latency > 0 || n.Jitter > 0) {
		f.sendDelay = fault.NewDelayer(*n)
		f.recvDelay = fault.NewDelayer(fault.Network{Latency: n.Latency, Jitter: n.Jitter, Seed: n.Seed + 1})
		f.outbound = make(chan delayed, 4096)
		f.inbound = make(chan delayed, 4096)
		go f.writer(c)
		go f.reader(c)
	}
	if cl := spec.Client; cl != nil && cl.DisconnectAfter > 0 {
		// An abrupt TCP close, not a WebSocket close handshake: the peer
		// and our own read loop see a transport failure, as they would
		// when a client vanishes.
		time.AfterFunc(cl.DisconnectAfter, func() { c.c.CloseNow() })
	}
}

func (f *faults) writer(c *Conn) {
	for {
		select {
		case <-f.done:
			return
		case d := <-f.outbound:
			if err := fault.Wait(context.Background(), d.at); err != nil {
				return
			}
			if err := c.rawSend(context.Background(), d.f); err != nil {
				f.writerMu.Lock()
				f.writerErr = err
				f.writerMu.Unlock()
				return
			}
		}
	}
}

func (f *faults) reader(c *Conn) {
	for {
		fr, err := c.rawReceive(context.Background())
		at := f.recvDelay.Next()
		select {
		case f.inbound <- delayed{f: fr, at: at, err: err}:
		case <-f.done:
			return
		}
		if err != nil {
			return
		}
	}
}

// send queues or writes a frame according to the active faults.
func (f *faults) send(c *Conn, ctx context.Context, fr Frame) error {
	if f.outbound == nil {
		return c.rawSend(ctx, fr)
	}
	f.writerMu.Lock()
	err := f.writerErr
	f.writerMu.Unlock()
	if err != nil {
		return err
	}
	select {
	case f.outbound <- delayed{f: fr, at: f.sendDelay.Next()}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// receive delivers the next frame according to the active faults.
func (f *faults) receive(c *Conn, ctx context.Context) (Frame, error) {
	if cl := f.spec.Client; cl != nil && cl.SlowReader > 0 {
		if err := fault.Wait(ctx, time.Now().Add(cl.SlowReader)); err != nil {
			return Frame{}, err
		}
	}
	if f.inbound == nil {
		return c.rawReceive(ctx)
	}
	select {
	case d := <-f.inbound:
		if d.err != nil {
			return Frame{}, d.err
		}
		if err := fault.Wait(ctx, d.at); err != nil {
			return Frame{}, err
		}
		return d.f, nil
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	case <-f.done:
		return Frame{}, errors.New("websocket: connection closed")
	}
}

func (f *faults) close() {
	select {
	case <-f.done:
	default:
		close(f.done)
	}
}
