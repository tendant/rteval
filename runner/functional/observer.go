package functional

import (
	"context"
	"sync"
	"time"

	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
)

// observer consumes a session's receive channel and records the
// client-observed events the runner owns (design §14.2): agent.audio.started
// and agent.audio.stopped. It also captures agent audio for the artifact.
//
// agent.audio.stopped is recorded when an explicit end-of-audio control
// arrives or when no audio has arrived for silenceGap; in both cases it is
// stamped with the time of the last received audio item.
//
// With vadThreshold > 0, frames whose RMS is below the threshold do not
// count as audio for started/stopped purposes (they are still captured).
// This is for full-duplex targets that stream silence continuously and
// provide no output VAD of their own.
//
// With playback (see PlaybackRealtime) all of this runs on a playback
// clock instead of arrival times, and a flush control from the target
// discards audio not yet played.
type observer struct {
	rec          *timeline.Recorder
	sessionID    string
	silenceGap   time.Duration
	vadThreshold float64
	capture      *media.Writer
	play         *playout // nil: time audio by arrival

	mu          sync.Mutex
	active      bool
	lastAudioAt time.Time
	lastOffset  int           // capture length after the last speech frame
	lastQueued  time.Duration // with playback: arrival to playback of the last speech frame
	firstFormat *media.Format
	fatal       *stream.Error
	fatalSeen   chan struct{} // closed when the first fatal error arrives
	done        chan struct{}

	// onToolCall, when set, is run in its own goroutine for each tool call
	// the target makes; the runner answers as the world (design §19).
	onToolCall func(*stream.ToolCall)
	tools      sync.WaitGroup
}

func newObserver(rec *timeline.Recorder, sessionID string, silenceGap time.Duration, vadThreshold float64, capture *media.Writer) *observer {
	return &observer{rec: rec, sessionID: sessionID, silenceGap: silenceGap, vadThreshold: vadThreshold, capture: capture,
		lastAudioAt: time.Now(), fatalSeen: make(chan struct{}), done: make(chan struct{})}
}

// lastAudio returns when the last agent speech frame arrived (the
// observer's start time if none has).
func (o *observer) lastAudio() time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.lastAudioAt
}

// run blocks until the session's channel closes or ctx is done.
func (o *observer) run(ctx context.Context, sess session.Session) {
	defer close(o.done)
	items := sess.Receive()
	gap := time.NewTimer(time.Hour)
	gap.Stop()
	defer gap.Stop()
	var tick <-chan time.Time
	if o.play != nil {
		t := time.NewTicker(PlayoutTick)
		defer t.Stop()
		tick = t.C
	}
	// finish ends agent audio at session end: what has played so far.
	finish := func() {
		if o.play != nil {
			o.advance(time.Now())
		}
		o.stop()
	}
	for {
		select {
		case <-ctx.Done():
			finish()
			return
		case <-gap.C:
			o.stop()
		case now := <-tick:
			o.advance(now)
		case it, ok := <-items:
			if !ok {
				finish()
				return
			}
			switch v := it.(type) {
			case *stream.Audio:
				if o.play != nil {
					o.enqueue(v, time.Now())
					o.advance(time.Now())
				} else if o.onAudio(v) {
					gap.Reset(o.silenceGap)
				}
			case *stream.Control:
				switch {
				case v.Op == stream.ControlEndOfAudio && o.play != nil:
					o.endOfAudio()
				case v.Op == stream.ControlEndOfAudio:
					gap.Stop()
					o.stop()
				case v.Op == stream.ControlFlush && o.play != nil:
					o.flush(time.Now())
				}
			case *stream.Error:
				if v.Fatal {
					o.mu.Lock()
					first := o.fatal == nil
					o.fatal = v
					o.mu.Unlock()
					if first {
						close(o.fatalSeen)
					}
				}
			case *stream.ToolCall:
				if o.onToolCall != nil {
					o.tools.Add(1)
					go func(call *stream.ToolCall) {
						defer o.tools.Done()
						o.onToolCall(call)
					}(v)
				}
			}
		}
	}
}

// onAudio captures the frame and reports whether it counts as agent
// speech.
func (o *observer) onAudio(a *stream.Audio) bool {
	now := time.Now()
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.firstFormat == nil {
		f := media.Format{SampleRate: a.SampleRate, Channels: a.Channels}
		o.firstFormat = &f
	}
	o.capture.Write(a.Payload)
	if o.vadThreshold > 0 && media.RMS(a.Payload) < o.vadThreshold {
		return false
	}
	if !o.active {
		o.active = true
		o.rec.EventAt(now, timeline.AgentAudioStarted, timeline.WithSession(o.sessionID),
			timeline.WithAttr("offset_bytes", o.capture.Len()-len(a.Payload)))
	}
	o.lastAudioAt = now
	o.lastOffset = o.capture.Len()
	return true
}

// stop records agent.audio.stopped if audio was active. Its time and
// offset are those of the end of the last speech frame, not of the moment
// the silence gap ran out.
func (o *observer) stop() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.active {
		return
	}
	o.active = false
	opts := []timeline.Option{timeline.WithSession(o.sessionID), timeline.WithAttr("offset_bytes", o.lastOffset)}
	if o.play != nil {
		opts = append(opts, timeline.WithAttr(AttrQueued, float64(o.lastQueued.Microseconds())/1000))
	}
	o.rec.EventAt(o.lastAudioAt, timeline.AgentAudioStopped, opts...)
}

// audioActive reports whether agent audio is currently flowing.
func (o *observer) audioActive() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.active
}

// fatalError returns the first fatal error seen, if any.
func (o *observer) fatalError() *stream.Error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.fatal
}

// outputFormat returns the format of captured audio, or the default if
// nothing was received.
func (o *observer) outputFormat() media.Format {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.firstFormat != nil {
		return *o.firstFormat
	}
	return media.Default
}
