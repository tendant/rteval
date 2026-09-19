package ttshttp

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/testtarget"
)

func run(t *testing.T, endpoint string, cfg map[string]string, text string) (*stream.Audio, *stream.Error, *timeline.Recorder) {
	t.Helper()
	rec := timeline.NewRecorder(time.Now())
	s, err := Adapter{}.Open(context.Background(), target.Config{Adapter: Name, Endpoint: endpoint, Config: cfg}, rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), &stream.Text{Text: text}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	var audio *stream.Audio
	var e *stream.Error
	for it := range s.Receive() {
		switch v := it.(type) {
		case *stream.Audio:
			audio = v
		case *stream.Error:
			e = v
		}
	}
	return audio, e, rec
}

func TestSynthesize(t *testing.T) {
	srv := httptest.NewServer(testtarget.TTSServer{})
	defer srv.Close()

	audio, e, rec := run(t, srv.URL+"/tts", map[string]string{"model": "m", "voice": "v"}, "hello world")
	if e != nil || audio == nil {
		t.Fatalf("audio=%v err=%v", audio, e)
	}
	if audio.SampleRate != 16000 || audio.Duration != 770*time.Millisecond { // 11 chars * 70ms
		t.Errorf("%d Hz, %v", audio.SampleRate, audio.Duration)
	}
	recs := rec.Records()
	for _, name := range []string{timeline.TTSStarted, timeline.TTSFirstAudio, timeline.TTSCompleted} {
		if len(timeline.Events(recs, name)) != 1 {
			t.Errorf("missing %s", name)
		}
	}

	// Raw PCM response at 24 kHz.
	audio, e, _ = run(t, srv.URL+"/tts?format=pcm&rate=24000", map[string]string{"response": "pcm", "sample_rate": "24000"}, "hi")
	if e != nil || audio == nil || audio.SampleRate != 24000 || audio.Duration != 300*time.Millisecond {
		t.Errorf("pcm: %+v %v", audio, e)
	}

	_, e, rec = run(t, srv.URL+"/tts?status=500", nil, "hi")
	if e == nil || !e.Fatal || len(timeline.Events(rec.Records(), timeline.Error)) != 1 {
		t.Errorf("expected fatal error, got %v", e)
	}
}

func TestOpenErrors(t *testing.T) {
	rec := timeline.NewRecorder(time.Now())
	for _, cfg := range []target.Config{
		{},
		{Endpoint: "http://x", Config: map[string]string{"response": "mp3"}},
		{Endpoint: "http://x", Config: map[string]string{"response": "pcm"}},
	} {
		if _, err := (Adapter{}).Open(context.Background(), cfg, rec); err == nil {
			t.Errorf("expected error for %+v", cfg)
		}
	}
}
