package openailive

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
	srv := httptest.NewServer(&testtarget.LiveServer{Config: cfg})
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func speech(d time.Duration) [][]byte {
	return media.Frames(media.Default, media.Tone(media.Default, 300, 0.5, d), 20*time.Millisecond)
}

// audioGap waits until no audio item has arrived for gap, returning the
// arrival time of the last one. It stands in for the runner's observer.
type drain struct {
	audio   chan time.Time
	other   chan stream.Item
	done    chan struct{}
	errs    []*stream.Error
	texts   []string
	partial []string
}

func newDrain(items <-chan stream.Item) *drain {
	d := &drain{audio: make(chan time.Time, 1024), other: make(chan stream.Item, 64), done: make(chan struct{})}
	go func() {
		defer close(d.done)
		for it := range items {
			switch v := it.(type) {
			case *stream.Audio:
				d.audio <- time.Now()
			case *stream.Error:
				d.errs = append(d.errs, v)
			case *stream.Text:
				d.texts = append(d.texts, v.Text)
			case *stream.Transcript:
				d.partial = append(d.partial, v.Text)
			}
		}
	}()
	return d
}

func (d *drain) waitAudio(t *testing.T, timeout time.Duration) time.Time {
	t.Helper()
	select {
	case at := <-d.audio:
		return at
	case <-time.After(timeout):
		t.Fatal("no agent audio")
		return time.Time{}
	}
}

func (d *drain) lastAudioBefore(gap time.Duration) time.Time {
	var last time.Time
	for {
		select {
		case at := <-d.audio:
			last = at
		case <-time.After(gap):
			return last
		}
	}
}

func TestCapabilities(t *testing.T) {
	caps := Adapter{}.Capabilities()
	if !capability.Check(capability.Requirement{All: []capability.Capability{
		capability.AudioInput, capability.AudioOutput, capability.AgentRealtime, capability.AgentInterruption}}, caps).Run {
		t.Error("barge-in requirement should run")
	}
	for _, c := range []capability.Capability{capability.TextInput, capability.ObserveVAD, capability.ObserveResponse} {
		if caps.Has(c) {
			t.Errorf("%s must not be declared", c)
		}
	}
}

func TestBargeInWithoutLifecycleEvents(t *testing.T) {
	cfg := fastConfig()
	// A long response delay separates the cancelled response from the
	// answer to the interrupting utterance, so the audio gap is unambiguous.
	cfg.ResponseDelay = 600 * time.Millisecond
	url := startMock(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rec := timeline.NewRecorder(time.Now())
	sess, err := Adapter{}.Open(ctx, target.Config{Adapter: Name, Endpoint: url + "?require_auth=true",
		Config: map[string]string{"api_key": "sk-test", "audio_rate": "16000"}}, rec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sess.ID(), "live_mock_") {
		t.Errorf("session id %q", sess.ID())
	}
	d := newDrain(sess.Receive())

	for _, fr := range speech(300 * time.Millisecond) {
		if err := sess.Send(ctx, &stream.Audio{Codec: stream.CodecPCM16, SampleRate: 16000, Channels: 1, Payload: fr}); err != nil {
			t.Fatal(err)
		}
	}
	d.waitAudio(t, 2*time.Second)

	// Interrupt: audio must stop within roughly stop_latency, with no
	// lifecycle event to tell us so.
	interruptAt := time.Now()
	for _, fr := range speech(200 * time.Millisecond) {
		if err := sess.Send(ctx, &stream.Audio{Codec: stream.CodecPCM16, SampleRate: 16000, Channels: 1, Payload: fr}); err != nil {
			t.Fatal(err)
		}
	}
	last := d.lastAudioBefore(400 * time.Millisecond)
	if stop := last.Sub(interruptAt); stop < 0 || stop > 250*time.Millisecond {
		t.Errorf("audio stopped %v after interruption", stop)
	}

	if err := sess.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	<-d.done

	// The timeline holds only what the protocol exposes.
	recs := rec.Records()
	for _, name := range []string{timeline.VADSpeechStarted, timeline.VADEOT, timeline.AgentResponseStarted, timeline.AgentResponseCancelled} {
		if len(timeline.Events(recs, name)) != 0 {
			t.Errorf("%s must not be recorded by this adapter", name)
		}
	}
	if len(timeline.Events(recs, timeline.ASRPartial)) == 0 {
		t.Error("expected asr.partial from input transcript deltas")
	}
	if len(timeline.Samples(recs, "usage_audio_seconds")) == 0 {
		t.Error("expected usage sample from session.closed")
	}
	if len(timeline.Events(recs, timeline.Error)) != 0 || len(d.errs) != 0 {
		t.Errorf("unexpected errors: %v", d.errs)
	}
	if len(d.texts) == 0 {
		t.Error("expected output transcript text")
	}
}

func TestUnsupportedItems(t *testing.T) {
	url := startMock(t, fastConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec := timeline.NewRecorder(time.Now())
	sess, err := Adapter{}.Open(ctx, target.Config{Adapter: Name, Endpoint: url}, rec)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Send(ctx, &stream.Text{Text: "hi"}); err == nil {
		t.Error("text should be unsupported")
	}
	if err := sess.Send(ctx, &stream.Control{Op: stream.ControlCancel}); err == nil {
		t.Error("cancel should be unsupported")
	}
	if err := sess.Send(ctx, &stream.Audio{Codec: stream.CodecPCM16, SampleRate: 24000, Channels: 1, Payload: make([]byte, 480)}); err == nil {
		t.Error("rate mismatch should be rejected")
	}
	if err := sess.Send(ctx, &stream.Control{Op: stream.ControlCommit}); err != nil {
		t.Errorf("commit should be a no-op: %v", err)
	}
}

func TestOpenErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rec := timeline.NewRecorder(time.Now())
	url := startMock(t, fastConfig())
	if _, err := (Adapter{}).Open(ctx, target.Config{Endpoint: url + "?require_auth=true"}, rec); err == nil {
		t.Error("missing api key should fail the dial")
	}
	if _, err := (Adapter{}).Open(ctx, target.Config{Endpoint: url, Config: map[string]string{"audio_rate": "8000"}}, rec); err == nil {
		t.Error("bad audio_rate should fail")
	}
	if _, err := (Adapter{}).Open(ctx, target.Config{Endpoint: "ws://127.0.0.1:1"}, rec); err == nil {
		t.Error("unreachable endpoint should fail")
	}
}

func TestInjectedErrorIsFatal(t *testing.T) {
	cfg := fastConfig()
	cfg.ErrorAfter = 200 * time.Millisecond
	url := startMock(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec := timeline.NewRecorder(time.Now())
	sess, err := Adapter{}.Open(ctx, target.Config{Endpoint: url}, rec)
	if err != nil {
		t.Fatal(err)
	}
	d := newDrain(sess.Receive())
	<-d.done // the mock closes after the injected error
	sess.Close()
	var fatal bool
	for _, e := range d.errs {
		fatal = fatal || e.Fatal
	}
	if !fatal {
		t.Errorf("expected a fatal error item, got %v", d.errs)
	}
}
