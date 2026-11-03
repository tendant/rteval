package zoomva

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
)

// TestRealEndpoint talks to the live service. It is skipped without
// ZOOM_API_KEY and is billed by Zoom:
//
//	ZOOM_API_KEY=... go test -run TestRealEndpoint -v ./adapter/zoomva/
//
// It sends fixtures/weather-sf.wav, waits for the reply, writes the agent
// audio to $RTEVAL_REAL_OUT (default: a temp dir) and logs every event,
// including any the adapter does not know (code=unknown_event), which is
// how protocol drift shows up.
func TestRealEndpoint(t *testing.T) {
	key := os.Getenv("ZOOM_API_KEY")
	if key == "" {
		t.Skip("ZOOM_API_KEY not set")
	}
	format, pcm, err := media.ReadWAVFile("../../fixtures/weather-sf.wav")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rec := timeline.NewRecorder(time.Now())
	sess, err := Adapter{}.Open(ctx, target.Config{Adapter: Name, Config: map[string]string{
		"api_key": key, "audio_rate": "16000",
		"instructions": "You are a test agent. Answer every utterance with two or three short sentences.",
	}}, rec)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("session %s", sess.ID())

	capture := media.NewWriter(media.Format{SampleRate: 16000, Channels: 1})
	var texts []string
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for it := range sess.Receive() {
			switch v := it.(type) {
			case *stream.Audio:
				capture.Write(v.Payload)
			case *stream.Text:
				texts = append(texts, v.Text)
			case *stream.Error:
				t.Errorf("error: %v", v)
			}
		}
	}()

	// Pace the fixture at realtime, then keep sending silence while the
	// agent answers: the docs ask for continuous audio.
	start := time.Now()
	for i, fr := range media.Frames(format, pcm, 20*time.Millisecond) {
		time.Sleep(time.Until(start.Add(time.Duration(i) * 20 * time.Millisecond)))
		if err := sess.Send(ctx, &stream.Audio{Codec: stream.CodecPCM16, SampleRate: format.SampleRate, Channels: 1, Payload: fr}); err != nil {
			t.Fatal(err)
		}
	}
	silence := media.Silence(format, 20*time.Millisecond)
	for i := 0; i < 400; i++ { // 8s
		time.Sleep(20 * time.Millisecond)
		if err := sess.Send(ctx, &stream.Audio{Codec: stream.CodecPCM16, SampleRate: format.SampleRate, Channels: 1, Payload: silence}); err != nil {
			break
		}
	}
	sess.Close()
	<-drained

	out := os.Getenv("RTEVAL_REAL_OUT")
	if out == "" {
		out = t.TempDir()
	}
	path := filepath.Join(out, "zoom-weather-sf-reply.wav")
	if err := capture.Save(path); err != nil {
		t.Fatal(err)
	}
	t.Logf("agent audio: %s (%v)", path, media.Format{SampleRate: 16000, Channels: 1}.Duration(capture.Len()))
	t.Logf("agent transcript: %q", texts)
	for _, r := range rec.Records() {
		if r.Kind == timeline.KindEvent {
			t.Logf("%8.1fms %s %v %v", float64(r.TNs)/1e6, r.Name, r.Attributes, r.Adapter)
		}
	}
	recs := rec.Records()
	for _, name := range []string{timeline.VADEOT, timeline.AgentResponseStarted, timeline.AgentResponseCompleted} {
		if len(timeline.Events(recs, name)) == 0 {
			t.Errorf("no %s: the protocol may differ from the docs", name)
		}
	}
	for _, r := range timeline.Events(recs, timeline.Error) {
		if r.Attributes["code"] == "unknown_event" {
			t.Errorf("unknown event %v: map it, or add it to wire.Acks", r.Adapter["raw_event_type"])
		}
	}
	if capture.Len() == 0 {
		t.Error("no agent audio received")
	}
}
