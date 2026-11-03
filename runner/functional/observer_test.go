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
