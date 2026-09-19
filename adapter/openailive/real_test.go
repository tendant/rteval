package openailive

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
// OPENAI_API_KEY and costs a few cents per run:
//
//	OPENAI_API_KEY=... go test -run TestRealEndpoint -v ./adapter/openailive/
//
// It sends fixtures/weather-sf.wav, waits for the reply, and writes the
// agent audio to $RTEVAL_REAL_OUT (default: a temp dir) for listening.
func TestRealEndpoint(t *testing.T) {
	key := os.Getenv("OPENAI_API_KEY")
	if key == "" {
		t.Skip("OPENAI_API_KEY not set")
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
	s := sess.(*Session)
	t.Logf("session %s, resolved format %+v", s.ID(), s.format)

	capture := media.NewWriter(s.format)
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
			case *stream.Transcript:
				t.Logf("input transcript: %q", v.Text)
			case *stream.Error:
				t.Errorf("error: %v", v)
			}
		}
	}()

	// Pace the fixture at realtime, then keep the mic "open" with silence
	// while the agent answers, as a real client would.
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
	path := filepath.Join(out, "weather-sf-reply.wav")
	if err := capture.Save(path); err != nil {
		t.Fatal(err)
	}
	t.Logf("agent audio: %s (%v at %d Hz)", path, s.format.Duration(capture.Len()), s.format.SampleRate)
	t.Logf("agent transcript: %q", texts)
	for _, r := range rec.Records() {
		if r.Kind == timeline.KindEvent {
			t.Logf("%8.1fms %s %v", float64(r.TNs)/1e6, r.Name, r.Attributes)
		}
	}
	if capture.Len() == 0 {
		t.Error("no agent audio received")
	}
}
