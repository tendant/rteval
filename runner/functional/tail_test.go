package functional

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/media"
)

type countingSession struct {
	mu sync.Mutex
	n  int
}

func (s *countingSession) ID() string                  { return "s" }
func (s *countingSession) Receive() <-chan stream.Item { return nil }
func (s *countingSession) Close() error                { return nil }
func (s *countingSession) Send(context.Context, stream.Item) error {
	s.mu.Lock()
	s.n++
	s.mu.Unlock()
	return nil
}
func (s *countingSession) count() int { s.mu.Lock(); defer s.mu.Unlock(); return s.n }

// A noise tail keeps sending in the background, in real time, until
// stopped; stopping waits for the sender to finish.
func TestNoiseTailSends(t *testing.T) {
	sess := &countingSession{}
	e := &executor{sess: sess}
	frame := 20 * time.Millisecond
	tail := media.Frames(media.Default, media.Silence(media.Default, time.Second), frame)
	e.sendTail(context.Background(), media.Default, tail, frame)
	time.Sleep(200 * time.Millisecond)
	e.stopTail()
	n := sess.count()
	if n < 5 || n >= len(tail) {
		t.Errorf("sent %d of %d frames in 200ms", n, len(tail))
	}
	time.Sleep(60 * time.Millisecond)
	if sess.count() != n || e.tailStop != nil {
		t.Error("still sending after stopTail")
	}
	e.stopTail() // no tail: a no-op
}
