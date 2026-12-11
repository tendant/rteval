package pipecat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tendant/rteval/adapter/pipecat/wire"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/testtarget"
	"github.com/tendant/rteval/transport/websocket"
)

func fastConfig() testtarget.Config {
	c := testtarget.DefaultConfig()
	c.VADSilence = 100 * time.Millisecond
	c.ResponseDelay = 50 * time.Millisecond
	c.ResponseDuration = 500 * time.Millisecond
	return c
}

func startMock(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(&testtarget.PipecatServer{Config: fastConfig()})
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

// events collects the names of recorded events.
type events struct {
	mu    sync.Mutex
	names []string
	texts []string
}

func record(rec *timeline.Recorder) *events {
	e := &events{}
	rec.AddSink(func(r timeline.Record) {
		if r.Kind != timeline.KindEvent {
			return
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		e.names = append(e.names, r.Name)
		if r.Name == timeline.AgentText {
			e.texts = append(e.texts, r.Attributes["text"].(string))
		}
	})
	return e
}

func (e *events) has(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, n := range e.names {
		if n == name {
			return true
		}
	}
	return false
}

// talk sends 300 ms of speech then silence, and waits for agent audio.
func talk(t *testing.T, s *Session) {
	t.Helper()
	ctx := context.Background()
	tone := media.Tone(media.Default, 300, 0.5, 300*time.Millisecond)
	quiet := media.Silence(media.Default, 300*time.Millisecond)
	for _, f := range media.Frames(media.Default, append(tone, quiet...), 20*time.Millisecond) {
		if err := s.Send(ctx, &stream.Audio{Codec: stream.CodecPCM16, SampleRate: 16000, Channels: 1, Payload: f}); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case it, ok := <-s.Receive():
			if !ok {
				t.Fatal("session ended before agent audio")
			}
			if a, isAudio := it.(*stream.Audio); isAudio && media.RMS(a.Payload) > 0.01 {
				return
			}
		case <-deadline:
			t.Fatal("no agent audio")
		}
	}
}

func TestRTVI(t *testing.T) {
	base := startMock(t)
	rec := timeline.NewRecorder(time.Now())
	ev := record(rec)
	cfg := target.Config{Name: "p", Adapter: Name, Endpoint: base, Config: map[string]string{"rtvi": "true"}}
	sess, err := Adapter{}.Open(context.Background(), cfg, rec)
	if err != nil {
		t.Fatal(err)
	}
	s := sess.(*Session)
	talk(t, s)
	time.Sleep(200 * time.Millisecond)
	s.Close()
	for _, want := range []string{timeline.VADSpeechStarted, timeline.VADEOT, timeline.ASRFinal, timeline.AgentText, timeline.LLMStarted} {
		if !ev.has(want) {
			t.Errorf("no %s recorded; got %v", want, ev.names)
		}
	}
	if ev.has(timeline.Error) {
		t.Errorf("errors recorded: %v", ev.names)
	}
	caps := Adapter{}.CapabilitiesFor(cfg)
	if !caps.Has(capability.ObserveVAD) || !caps.Has(capability.ObserveAgentText) || caps.Has(capability.ObserveResponse) {
		t.Errorf("rtvi capabilities %v", caps.Sorted())
	}
}

func TestWithoutRTVI(t *testing.T) {
	base := startMock(t)
	rec := timeline.NewRecorder(time.Now())
	ev := record(rec)
	cfg := target.Config{Name: "p", Adapter: Name, Endpoint: base + "?rtvi=false"}
	sess, err := Adapter{}.Open(context.Background(), cfg, rec)
	if err != nil {
		t.Fatal(err)
	}
	talk(t, sess.(*Session))
	sess.Close()
	if ev.has(timeline.VADSpeechStarted) || ev.has(timeline.AgentText) {
		t.Errorf("events from a bot without RTVI: %v", ev.names)
	}
	if caps := (Adapter{}).CapabilitiesFor(cfg); caps.Has(capability.ObserveVAD) || caps.Has(capability.ObserveAgentText) {
		t.Errorf("capabilities without rtvi: %v", caps.Sorted())
	}
}

// TestNoBotReady: rtvi on, but the bot has no RTVIProcessor. Open says so
// instead of sending audio the bot may be holding.
func TestNoBotReady(t *testing.T) {
	base := startMock(t)
	cfg := target.Config{Name: "p", Adapter: Name, Endpoint: base + "?rtvi=false",
		Config: map[string]string{"rtvi": "true", "ready_timeout": "300ms"}}
	_, err := Adapter{}.Open(context.Background(), cfg, timeline.NewRecorder(time.Now()))
	if err == nil || !strings.Contains(err.Error(), "no bot-ready") || !strings.Contains(err.Error(), `rtvi: "false"`) {
		t.Fatalf("err = %v", err)
	}
}

// TestAgentTextOnce: a bot sending the same words as bot-output and the
// deprecated bot-transcription is recorded saying them once.
func TestAgentTextOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r)
		if err != nil {
			return
		}
		defer conn.Close()
		ctx := r.Context()
		send := func(typ string) {
			f := wire.MessageFrame(wire.Message{Type: typ, Data: map[string]any{"text": "Hello."}})
			conn.Send(ctx, websocket.Frame{Type: websocket.Binary, Data: wire.Encode(f)})
		}
		send(wire.RTVIBotOutput)
		send(wire.RTVIBotTranscription)
		send(wire.RTVIBotOutput)
		conn.Receive(ctx) // until the client closes
	}))
	defer srv.Close()
	rec := timeline.NewRecorder(time.Now())
	ev := record(rec)
	sess, err := Adapter{}.Open(context.Background(), target.Config{Name: "p", Adapter: Name,
		Endpoint: "ws" + strings.TrimPrefix(srv.URL, "http")}, rec)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	sess.Close()
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if len(ev.texts) != 2 {
		t.Errorf("agent text %q, want bot-output's two", ev.texts)
	}
}

func TestRejectsWrongRate(t *testing.T) {
	base := startMock(t)
	sess, err := Adapter{}.Open(context.Background(), target.Config{Name: "p", Adapter: Name, Endpoint: base + "?rtvi=false"},
		timeline.NewRecorder(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	err = sess.Send(context.Background(), &stream.Audio{Codec: stream.CodecPCM16, SampleRate: 24000, Channels: 1, Payload: make([]byte, 960)})
	if err == nil || !strings.Contains(err.Error(), "audio_rate") {
		t.Errorf("err = %v", err)
	}
}

// TestSilenceEndsTheTurn: after speech and no more audio from the runner,
// the bot answers only because the adapter streams silence, as a live
// microphone would; without it the turn never ends.
func TestSilenceEndsTheTurn(t *testing.T) {
	base := startMock(t)
	for _, c := range []struct {
		send   string
		answer bool
	}{{"true", true}, {"false", false}} {
		t.Run("send_silence="+c.send, func(t *testing.T) {
			sess, err := Adapter{}.Open(context.Background(), target.Config{Name: "p", Adapter: Name, Endpoint: base + "?rtvi=false",
				Config: map[string]string{"send_silence": c.send}}, timeline.NewRecorder(time.Now()))
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			tone := media.Tone(media.Default, 300, 0.5, 300*time.Millisecond)
			for _, f := range media.Frames(media.Default, tone, 20*time.Millisecond) {
				sess.Send(context.Background(), &stream.Audio{Codec: stream.CodecPCM16, SampleRate: 16000, Channels: 1, Payload: f})
			}
			answered := false
			deadline := time.After(1500 * time.Millisecond)
		wait:
			for {
				select {
				case it := <-sess.Receive():
					if a, ok := it.(*stream.Audio); ok && media.RMS(a.Payload) > 0.01 {
						answered = true
						break wait
					}
				case <-deadline:
					break wait
				}
			}
			if answered != c.answer {
				t.Errorf("answered = %v, want %v", answered, c.answer)
			}
		})
	}
}
