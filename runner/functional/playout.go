package functional

import (
	"time"

	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
)

// Playback modes (target config key "playback").
const (
	// PlaybackArrival times agent audio by when it arrives (the default):
	// right for targets that stream at real time.
	PlaybackArrival = "arrival"
	// PlaybackRealtime times agent audio by when a client would play it:
	// each 20 ms of audio starts at its arrival or at the end of the audio
	// before it, whichever is later. Targets that send audio faster than
	// real time need it, or agent.audio.stopped marks the last delivery
	// rather than the end of what the user hears.
	PlaybackRealtime = "realtime"
)

// PlayoutTick is how often the playback clock is advanced.
const PlayoutTick = 5 * time.Millisecond

// playFrame is 20 ms (or less) of agent audio scheduled for playback.
type playFrame struct {
	start, end time.Time
	speech     bool
	offEnd     int // capture length after this frame
	bytes      int
}

// playout is the observer's playback clock. All fields are guarded by the
// observer's mutex.
type playout struct {
	queue   []playFrame
	playEnd time.Time // when the last queued audio finishes playing
	ended   bool      // the target said its audio is over
	cur     *playFrame
}

// enqueue captures a and schedules it for playback, 20 ms at a time.
func (o *observer) enqueue(a *stream.Audio, now time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	f := media.Format{SampleRate: a.SampleRate, Channels: a.Channels}
	if o.firstFormat == nil {
		o.firstFormat = &f
	}
	p := o.play
	p.ended = false
	step := f.SampleRate * f.Channels * 2 / 50 // 20 ms of PCM16
	if step <= 0 {
		step = len(a.Payload)
	}
	for i := 0; i < len(a.Payload); i += step {
		chunk := a.Payload[i:min(i+step, len(a.Payload))]
		o.capture.Write(chunk)
		start := now
		if p.playEnd.After(start) {
			start = p.playEnd
		}
		end := start.Add(f.Duration(len(chunk)))
		p.playEnd = end
		p.queue = append(p.queue, playFrame{start: start, end: end, offEnd: o.capture.Len(), bytes: len(chunk),
			speech: o.vadThreshold <= 0 || media.RMS(chunk) >= o.vadThreshold})
	}
}

// advance plays every frame due by now and ends agent audio after the
// silence gap, or once the target's audio is over and has been played.
func (o *observer) advance(now time.Time) {
	o.mu.Lock()
	p := o.play
	for len(p.queue) > 0 && !p.queue[0].start.After(now) {
		fr := p.queue[0]
		p.queue = p.queue[1:]
		p.cur = &fr
		if !fr.speech {
			continue
		}
		if !o.active {
			o.active = true
			o.rec.EventAt(fr.start, timeline.AgentAudioStarted, timeline.WithSession(o.sessionID),
				timeline.WithAttr("offset_bytes", fr.offEnd-fr.bytes))
		}
		o.lastAudioAt = fr.end
		o.lastOffset = fr.offEnd
	}
	quiet := o.active && now.Sub(o.lastAudioAt) >= o.silenceGap
	over := o.active && p.ended && len(p.queue) == 0 && !now.Before(p.playEnd)
	o.mu.Unlock()
	if quiet || over {
		o.stop()
	}
}

// flush discards audio not yet played and cuts the frame playing now: the
// client stopped playback (barge-in).
func (o *observer) flush(now time.Time) {
	o.mu.Lock()
	p := o.play
	p.queue = nil
	if p.playEnd.After(now) {
		p.playEnd = now
	}
	if c := p.cur; c != nil && c.speech && o.lastAudioAt.After(now) && c.end.After(c.start) {
		cut := float64(c.end.Sub(now)) / float64(c.end.Sub(c.start))
		o.lastOffset -= int(cut*float64(c.bytes)) &^ 1
		o.lastAudioAt = now
	}
	o.mu.Unlock()
	o.stop()
}

// endOfAudio notes that the target's audio is over; it stops once played.
func (o *observer) endOfAudio() {
	o.mu.Lock()
	o.play.ended = true
	o.mu.Unlock()
}
