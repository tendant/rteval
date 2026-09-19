package asrhttp

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/testtarget"
)

func open(t *testing.T, endpoint string, cfg map[string]string) (*Session, *timeline.Recorder) {
	t.Helper()
	rec := timeline.NewRecorder(time.Now())
	s, err := Adapter{}.Open(context.Background(), target.Config{Adapter: Name, Endpoint: endpoint, Config: cfg}, rec)
	if err != nil {
		t.Fatal(err)
	}
	return s.(*Session), rec
}

func sendTone(t *testing.T, s *Session) {
	t.Helper()
	for _, fr := range media.Frames(media.Default, media.Tone(media.Default, 300, 0.5, 100*time.Millisecond), 20*time.Millisecond) {
		if err := s.Send(context.Background(), &stream.Audio{Codec: stream.CodecPCM16, SampleRate: 16000, Channels: 1, Payload: fr}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTranscribe(t *testing.T) {
	srv := httptest.NewServer(testtarget.ASRServer{})
	defer srv.Close()
	s, rec := open(t, srv.URL+"/asr?mutate=1,520:1,250", map[string]string{"api_key": "k", "model": "m1", "form.language": "en"})
	sendTone(t, s)
	if err := s.Send(context.Background(), &stream.Control{Op: stream.ControlCommit}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	var got *stream.Transcript
	for it := range s.Receive() {
		if tr, ok := it.(*stream.Transcript); ok {
			got = tr
		}
	}
	if got == nil || got.Text != "Transfer $1,250.35 to account 493817." || !got.Final {
		t.Fatalf("transcript %+v", got)
	}
	recs := rec.Records()
	if ev := timeline.Events(recs, timeline.ASRFinal); len(ev) != 1 || ev[0].Attributes["text"] != got.Text {
		t.Errorf("asr.final %+v", ev)
	}
	spans := 0
	for _, r := range recs {
		if r.Kind == timeline.KindSpan && r.Name == "asr" && r.Duration() > 0 {
			spans++
		}
	}
	if spans != 1 {
		t.Errorf("asr spans %d", spans)
	}
}

func TestErrors(t *testing.T) {
	srv := httptest.NewServer(testtarget.ASRServer{})
	defer srv.Close()

	s, rec := open(t, srv.URL+"/asr?status=503", nil)
	sendTone(t, s)
	if err := s.Send(context.Background(), &stream.Control{Op: stream.ControlCommit}); err != nil {
		t.Fatalf("target errors are not send errors: %v", err)
	}
	s.Close()
	var errItem *stream.Error
	for it := range s.Receive() {
		if e, ok := it.(*stream.Error); ok {
			errItem = e
		}
	}
	if errItem == nil || len(timeline.Events(rec.Records(), timeline.Error)) != 1 {
		t.Errorf("expected one error item and event, got %+v", errItem)
	}

	s2, _ := open(t, srv.URL+"/asr", nil)
	if err := s2.Send(context.Background(), &stream.Control{Op: stream.ControlCommit}); err == nil {
		t.Error("commit without audio should fail")
	}
	if _, err := (Adapter{}).Open(context.Background(), target.Config{}, timeline.NewRecorder(time.Now())); err == nil {
		t.Error("missing endpoint should fail")
	}
	if _, err := extractText([]byte(`{"result":{"text":"x"}}`), "result.text"); err != nil {
		t.Error(err)
	}
	if _, err := extractText([]byte(`{"text":1}`), "text"); err == nil {
		t.Error("non-string should fail")
	}
}
