package canonical

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/testtarget"
)

func fastConfig() testtarget.Config {
	c := testtarget.DefaultConfig()
	c.VADSilence = 100 * time.Millisecond
	c.ResponseDelay = 50 * time.Millisecond
	c.ResponseDuration = 3 * time.Second
	c.StopLatency = 50 * time.Millisecond
	return c
}

func startMock(t *testing.T, cfg testtarget.Config) string {
	t.Helper()
	srv := httptest.NewServer(testtarget.New(cfg))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

// waitEvent blocks until the recorder holds an event named name at or after
// cursor, or fails the test on timeout.
func waitEvent(t *testing.T, rec *timeline.Recorder, cursor int, name string, timeout time.Duration) timeline.Record {
	t.Helper()
	deadline := time.After(timeout)
	for {
		for _, r := range rec.Since(cursor) {
			if r.Kind == timeline.KindEvent && r.Name == name {
				return r
			}
		}
		select {
		case <-rec.Changed():
		case <-deadline:
			t.Fatalf("timeout waiting for %s; timeline: %v", name, names(rec.Records()))
		}
	}
}

func names(recs []timeline.Record) []string {
	var out []string
	for _, r := range recs {
		out = append(out, r.Name)
	}
	return out
}

func sendSpeech(t *testing.T, ctx context.Context, s *Session, d time.Duration) {
	t.Helper()
	for _, fr := range media.Frames(media.Default, media.Tone(media.Default, 300, 0.5, d), 20*time.Millisecond) {
		if err := s.Send(ctx, &stream.Audio{Codec: stream.CodecPCM16, SampleRate: 16000, Channels: 1, Payload: fr}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCapabilities(t *testing.T) {
	d := capability.Check(capability.Requirement{All: []capability.Capability{
		capability.AudioInput, capability.AudioOutput, capability.AgentRealtime, capability.AgentInterruption,
	}}, Adapter{}.Capabilities())
	if !d.Run {
		t.Errorf("barge-in requirement should run: %+v", d)
	}
	if capability.Check(capability.Requirement{All: []capability.Capability{capability.AgentTools}}, Adapter{}.Capabilities()).Run {
		t.Error("tools should be unsupported")
	}
}

func TestBargeIn(t *testing.T) {
	url := startMock(t, fastConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rec := timeline.NewRecorder(time.Now())

	sess, err := Adapter{}.Open(ctx, target.Config{Name: "mock", Adapter: Name, Endpoint: url}, rec)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	s := sess.(*Session)
	if !strings.HasPrefix(s.ID(), "mock-") {
		t.Errorf("session id %q", s.ID())
	}

	// Drain received items into counters.
	var audio, endOfAudio, errs int
	firstAudio := make(chan struct{}, 1)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for it := range sess.Receive() {
			switch it.(type) {
			case *stream.Audio:
				audio++
				select {
				case firstAudio <- struct{}{}:
				default:
				}
			case *stream.Control:
				endOfAudio++
			case *stream.Error:
				errs++
			}
		}
	}()

	// Utterance 1: 300 ms of tone, then silence -> EOT -> response.
	sendSpeech(t, ctx, s, 300*time.Millisecond)
	waitEvent(t, rec, 0, timeline.VADSpeechStarted, time.Second)
	waitEvent(t, rec, 0, timeline.VADEOT, time.Second)
	waitEvent(t, rec, 0, timeline.AgentResponseStarted, time.Second)
	select {
	case <-firstAudio:
	case <-time.After(time.Second):
		t.Fatal("no agent audio received")
	}

	// Utterance 2 while the agent is speaking -> barge-in cancel.
	cursor := rec.Len()
	sendSpeech(t, ctx, s, 200*time.Millisecond)
	cancelled := waitEvent(t, rec, cursor, timeline.AgentResponseCancelled, time.Second)
	if cancelled.Attributes["reason"] != "barge_in" {
		t.Errorf("cancel reason %v", cancelled.Attributes)
	}
	if cancelled.Adapter["raw_event_id"] == nil {
		t.Error("adapter diagnostics missing")
	}
	// The mock then answers utterance 2.
	waitEvent(t, rec, cursor, timeline.AgentResponseStarted, 2*time.Second)

	if err := sess.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	<-drained
	if audio == 0 || endOfAudio == 0 || errs != 0 {
		t.Errorf("audio=%d endOfAudio=%d errs=%d", audio, endOfAudio, errs)
	}
	for _, r := range rec.Records() {
		if r.Kind == timeline.KindEvent && r.Name == timeline.Error {
			t.Errorf("unexpected error event: %+v", r)
		}
	}
	// Close twice is safe.
	sess.Close()
}

func TestTextInputAndInjectedError(t *testing.T) {
	cfg := fastConfig()
	cfg.ErrorOnCommit = true
	url := startMock(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec := timeline.NewRecorder(time.Now())
	sess, err := Adapter{}.Open(ctx, target.Config{Adapter: Name, Endpoint: url}, rec)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if err := sess.Send(ctx, &stream.Text{Role: stream.RoleUser, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	var transcript *stream.Transcript
	var fatal *stream.Error
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for it := range sess.Receive() {
			switch v := it.(type) {
			case *stream.Transcript:
				transcript = v
			case *stream.Error:
				fatal = v
			}
		}
	}()
	waitEvent(t, rec, 0, timeline.ASRFinal, time.Second)
	waitEvent(t, rec, 0, timeline.AgentResponseStarted, time.Second)

	if err := sess.Send(ctx, &stream.Control{Op: stream.ControlCommit}); err != nil {
		t.Fatal(err)
	}
	errRec := waitEvent(t, rec, 0, timeline.Error, time.Second)
	if errRec.Attributes["code"] != "injected" {
		t.Errorf("error attrs %v", errRec.Attributes)
	}
	sess.Close()
	<-drained
	if transcript == nil || transcript.Text != "hello" {
		t.Errorf("transcript %+v", transcript)
	}
	if fatal == nil || !fatal.Fatal {
		t.Errorf("fatal %+v", fatal)
	}
}

func TestOpenErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	rec := timeline.NewRecorder(time.Now())
	if _, err := (Adapter{}).Open(ctx, target.Config{}, rec); err == nil {
		t.Error("missing endpoint should fail")
	}
	if _, err := (Adapter{}).Open(ctx, target.Config{Endpoint: "ws://127.0.0.1:1"}, rec); err == nil {
		t.Error("unreachable endpoint should fail")
	}
}
