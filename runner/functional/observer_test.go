package functional

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
)

func frame(amp int16, samples int) *stream.Audio {
	b := make([]byte, 2*samples)
	for i := 0; i < samples; i++ {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(amp))
	}
	return &stream.Audio{Payload: b, SampleRate: 16000, Channels: 1}
}

// A full-duplex target keeps streaming silence after it stops speaking;
// agent.audio.stopped must point at the end of the speech, not at where
// the capture was when the silence gap ran out.
func TestStoppedPointsAtLastSpeech(t *testing.T) {
	rec := timeline.NewRecorder(time.Now())
	o := newObserver(rec, "s", 200*time.Millisecond, 0.01, media.NewWriter(media.Default))
	o.onAudio(frame(0, 320))    // silence before: offset 640
	o.onAudio(frame(8000, 320)) // speech: started at 640
	o.onAudio(frame(8000, 320)) // speech ends at 1920
	for i := 0; i < 10; i++ {
		o.onAudio(frame(0, 320)) // streamed silence
	}
	o.stop()

	var started, stopped int = -1, -1
	for _, r := range rec.Records() {
		switch r.Name {
		case timeline.AgentAudioStarted:
			started = r.Attributes["offset_bytes"].(int)
		case timeline.AgentAudioStopped:
			stopped = r.Attributes["offset_bytes"].(int)
		}
	}
	if started != 640 || stopped != 1920 {
		t.Errorf("started at %d, stopped at %d; want 640, 1920", started, stopped)
	}
}

func events(rec *timeline.Recorder, name string) []timeline.Record {
	return timeline.Events(rec.Records(), name)
}

// With playback, a second of speech delivered at once plays for a second:
// agent.audio.stopped marks the end of what the user hears, not the
// delivery.
func TestPlaybackTimesByPlayout(t *testing.T) {
	t0 := time.Now()
	rec := timeline.NewRecorder(t0)
	o := newObserver(rec, "s", 200*time.Millisecond, 0.01, media.NewWriter(media.Default))
	o.play = &playout{}
	o.enqueue(frame(8000, 16000), t0) // 1 s of speech in one delivery
	o.endOfAudio()
	for _, ms := range []int{0, 500, 999} {
		o.advance(t0.Add(time.Duration(ms) * time.Millisecond))
	}
	if n := len(events(rec, timeline.AgentAudioStopped)); n != 0 {
		t.Fatalf("stopped while still playing (%d)", n)
	}
	o.advance(t0.Add(1001 * time.Millisecond))
	st := events(rec, timeline.AgentAudioStopped)
	if len(st) != 1 {
		t.Fatalf("%d stopped", len(st))
	}
	if at := time.Duration(st[0].TNs); at < 990*time.Millisecond || at > 1010*time.Millisecond {
		t.Errorf("stopped at %v, want ~1s", at)
	}
	if off := st[0].Attributes["offset_bytes"].(int); off != 32000 {
		t.Errorf("offset %d", off)
	}
	if started := events(rec, timeline.AgentAudioStarted); len(started) != 1 || started[0].TNs > int64(time.Millisecond) {
		t.Errorf("started %v", started)
	}
}

// A flush (the client stopped playback on barge-in) ends agent audio at
// once and discards what was not played.
func TestPlaybackFlush(t *testing.T) {
	t0 := time.Now()
	rec := timeline.NewRecorder(t0)
	o := newObserver(rec, "s", 200*time.Millisecond, 0.01, media.NewWriter(media.Default))
	o.play = &playout{}
	o.enqueue(frame(8000, 16000), t0)
	o.advance(t0.Add(310 * time.Millisecond))
	o.flush(t0.Add(310 * time.Millisecond))
	st := events(rec, timeline.AgentAudioStopped)
	if len(st) != 1 {
		t.Fatalf("%d stopped", len(st))
	}
	if at := time.Duration(st[0].TNs); at < 305*time.Millisecond || at > 315*time.Millisecond {
		t.Errorf("stopped at %v, want ~310ms", at)
	}
	// 310 ms of 16 kHz PCM16 played: 9920 bytes.
	if off := st[0].Attributes["offset_bytes"].(int); off < 9600 || off > 10240 {
		t.Errorf("offset %d, want ~9920", off)
	}
	o.advance(t0.Add(2 * time.Second))
	if n := len(events(rec, timeline.AgentAudioStarted)); n != 1 {
		t.Errorf("flushed audio played anyway: %d starts", n)
	}
}

// Pauses inside the played audio still end agent audio after the gap;
// gaps between deliveries do not.
func TestPlaybackGapIsInTheAudio(t *testing.T) {
	t0 := time.Now()
	rec := timeline.NewRecorder(t0)
	o := newObserver(rec, "s", 200*time.Millisecond, 0.01, media.NewWriter(media.Default))
	o.play = &playout{}
	// 300 ms speech, 300 ms silence, 300 ms speech: all delivered at once,
	// then nothing for a second (a delivery gap).
	o.enqueue(frame(8000, 4800), t0)
	o.enqueue(frame(0, 4800), t0)
	o.enqueue(frame(8000, 4800), t0)
	for ms := 0; ms <= 1500; ms += 5 {
		o.advance(t0.Add(time.Duration(ms) * time.Millisecond))
	}
	st, sa := events(rec, timeline.AgentAudioStopped), events(rec, timeline.AgentAudioStarted)
	if len(sa) != 2 || len(st) != 2 {
		t.Fatalf("starts %d stops %d, want 2 and 2", len(sa), len(st))
	}
	if at := time.Duration(st[0].TNs); at < 290*time.Millisecond || at > 310*time.Millisecond {
		t.Errorf("first stop at %v, want ~300ms", at)
	}
	if at := time.Duration(sa[1].TNs); at < 590*time.Millisecond || at > 610*time.Millisecond {
		t.Errorf("second start at %v, want ~600ms", at)
	}
}

// With playback, agent.audio.stopped says how long its last frame waited
// between arrival and playback, and each delivery samples how much audio
// is queued: a burst queues its whole length, real-time streaming
// almost nothing.
func TestPlaybackQueued(t *testing.T) {
	queued := func(st timeline.Record) float64 { return st.Attributes[AttrQueued].(float64) }

	t0 := time.Now()
	rec := timeline.NewRecorder(t0)
	o := newObserver(rec, "s", 200*time.Millisecond, 0.01, media.NewWriter(media.Default))
	o.play = &playout{}
	o.enqueue(frame(8000, 16000), t0) // 1 s in one delivery
	o.endOfAudio()
	o.advance(t0.Add(1001 * time.Millisecond))
	st := events(rec, timeline.AgentAudioStopped)
	if len(st) != 1 || queued(st[0]) != 980 {
		t.Fatalf("burst: stopped %v", st)
	}
	if ss := timeline.Samples(rec.Records(), SamplePlaybackQueue); len(ss) != 1 || *ss[0].Value != 1000 {
		t.Errorf("burst samples %v", ss)
	}

	rec = timeline.NewRecorder(t0)
	o = newObserver(rec, "s", 200*time.Millisecond, 0.01, media.NewWriter(media.Default))
	o.play = &playout{}
	for i := 0; i < 50; i++ { // 20 ms frames arriving every 20 ms
		at := t0.Add(time.Duration(i) * 20 * time.Millisecond)
		o.enqueue(frame(8000, 320), at)
		o.advance(at)
	}
	o.advance(t0.Add(2 * time.Second))
	st = events(rec, timeline.AgentAudioStopped)
	if len(st) != 1 || queued(st[0]) != 0 {
		t.Fatalf("streamed: stopped %v", st)
	}
	for _, s := range timeline.Samples(rec.Records(), SamplePlaybackQueue) {
		if *s.Value > 20 {
			t.Errorf("streamed: queue sample %v ms", *s.Value)
		}
	}
}

// Arrival timing, the default, leaves the stop without a queue figure.
func TestArrivalHasNoQueued(t *testing.T) {
	rec := timeline.NewRecorder(time.Now())
	o := newObserver(rec, "s", 200*time.Millisecond, 0.01, media.NewWriter(media.Default))
	o.onAudio(frame(8000, 320))
	o.stop()
	if st := events(rec, timeline.AgentAudioStopped); len(st) != 1 || st[0].Attributes[AttrQueued] != nil {
		t.Errorf("stopped %v", st)
	}
}
