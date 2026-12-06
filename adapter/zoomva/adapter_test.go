package zoomva

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/adapter/zoomva/wire"
	"github.com/tendant/rteval/core/session"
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
	c.StopLatency = 400 * time.Millisecond
	return c
}

func startMock(t *testing.T, cfg testtarget.Config) string {
	t.Helper()
	srv := httptest.NewServer(&testtarget.ZoomServer{Config: cfg})
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func speak(t *testing.T, ctx context.Context, sess session.Session, d time.Duration) {
	t.Helper()
	for _, fr := range media.Frames(media.Default, media.Tone(media.Default, 300, 0.5, d), 20*time.Millisecond) {
		if err := sess.Send(ctx, &stream.Audio{Codec: stream.CodecPCM16, SampleRate: 16000, Channels: 1, Payload: fr}); err != nil {
			t.Fatal(err)
		}
	}
}

// collect drains a session, timing the last agent audio and keeping the
// other items.
type collect struct {
	audio chan time.Time
	items chan stream.Item
	done  chan struct{}
}

func newCollect(in <-chan stream.Item) *collect {
	c := &collect{audio: make(chan time.Time, 4096), items: make(chan stream.Item, 256), done: make(chan struct{})}
	go func() {
		defer close(c.done)
		for it := range in {
			if _, ok := it.(*stream.Audio); ok {
				c.audio <- time.Now()
				continue
			}
			c.items <- it
		}
	}()
	return c
}

func (c *collect) firstAudio(t *testing.T) {
	t.Helper()
	select {
	case <-c.audio:
	case <-time.After(2 * time.Second):
		t.Fatal("no agent audio")
	}
}

func (c *collect) lastAudio(quiet time.Duration) time.Time {
	var last time.Time
	for {
		select {
		case at := <-c.audio:
			last = at
		case <-time.After(quiet):
			return last
		}
	}
}

func TestDecodeEnvelope(t *testing.T) {
	env, err := wire.Decode([]byte(`{"type":"response.done","payload":{"type":"response.done","response":{"id":"r1","status":"cancelled"}}}`))
	if err != nil || env.Type != wire.ResponseDone || env.Response.Status != "cancelled" {
		t.Errorf("envelope: %+v %v", env, err)
	}
	bare, err := wire.Decode([]byte(`{"type":"input_audio_buffer.speech_started"}`))
	if err != nil || bare.Type != wire.SpeechStarted {
		t.Errorf("bare: %+v %v", bare, err)
	}
	untyped, _ := wire.Decode([]byte(`{"type":"error","payload":{"error":{"type":"server_error","message":"x"}}}`))
	if untyped.Type != wire.Error || untyped.Error.Type != "server_error" {
		t.Errorf("payload without type: %+v", untyped)
	}
}

// Zoom's guide has the client cancel and truncate on barge-in. With
// client_cancel on, audio stops at once and the cancel shows on the
// timeline; with it off, the service's own (here: slow) barge-in decides.
func TestBargeInClientCancel(t *testing.T) {
	for _, tc := range []struct {
		clientCancel string
		maxStop      time.Duration
		minStop      time.Duration
	}{
		// The service cancels on barge-in by itself, so both stop at once;
		// client_cancel adds the guide's cancel + truncate (and, with
		// playback, the flush), which the service may find redundant.
		{"true", 100 * time.Millisecond, 0},
		{"false", 100 * time.Millisecond, 0},
	} {
		t.Run("client_cancel="+tc.clientCancel, func(t *testing.T) {
			cfg := fastConfig()
			// A long response delay keeps the answer to the interruption
			// clear of the cancelled response's end.
			cfg.ResponseDelay = 600 * time.Millisecond
			// Without the client's cancel, the mock stops at its own end of
			// turn, 300 ms after the (unpaced) interruption.
			cfg.VADSilence = 300 * time.Millisecond
			url := startMock(t, cfg)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			rec := timeline.NewRecorder(time.Now())
			sess, err := Adapter{}.Open(ctx, target.Config{Adapter: Name, Endpoint: url + "?require_auth=true",
				Config: map[string]string{"api_key": "k", "client_cancel": tc.clientCancel}}, rec)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(sess.ID(), "zoom_mock_") {
				t.Errorf("session id %q", sess.ID())
			}
			c := newCollect(sess.Receive())
			speak(t, ctx, sess, 300*time.Millisecond)
			c.firstAudio(t)
			at := time.Now()
			speak(t, ctx, sess, 200*time.Millisecond)
			var stop time.Duration // 0 if no audio came after the interruption
			if last := c.lastAudio(300 * time.Millisecond); !last.IsZero() {
				stop = last.Sub(at)
			}
			if stop > tc.maxStop || stop < tc.minStop {
				t.Errorf("audio stopped %v after the interruption, want [%v, %v]", stop, tc.minStop, tc.maxStop)
			}
			sess.Close()
			<-c.done

			recs := rec.Records()
			for _, name := range []string{timeline.VADSpeechStarted, timeline.VADEOT, timeline.ASRFinal,
				timeline.AgentResponseStarted, timeline.AgentResponseCancelled, timeline.AgentText} {
				if len(timeline.Events(recs, name)) == 0 {
					t.Errorf("no %s recorded", name)
				}
			}
			cancelled := false
			for _, r := range timeline.Events(recs, timeline.VADSpeechStarted) {
				_, ok := r.Adapter["client_cancel"]
				cancelled = cancelled || ok
			}
			if cancelled != (tc.clientCancel == "true") {
				t.Errorf("client cancel recorded: %v", cancelled)
			}
			// The mock, like the service, has already cancelled: our cancel
			// is answered "No active response", which is not an error.
			if redundant := len(timeline.Samples(recs, "redundant_cancel")) > 0; redundant != cancelled {
				t.Errorf("redundant_cancel sample: %v", redundant)
			}
			if errs := timeline.Events(recs, timeline.Error); len(errs) != 0 {
				t.Errorf("errors: %v", errs)
			}
		})
	}
}

// The end of agent audio comes from the protocol, not a silence gap.
func TestEndOfAudioControl(t *testing.T) {
	cfg := fastConfig()
	cfg.ResponseDuration = 300 * time.Millisecond
	url := startMock(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec := timeline.NewRecorder(time.Now())
	sess, err := Adapter{}.Open(ctx, target.Config{Endpoint: url}, rec)
	if err != nil {
		t.Fatal(err)
	}
	c := newCollect(sess.Receive())
	speak(t, ctx, sess, 300*time.Millisecond)
	deadline := time.After(3 * time.Second)
	for {
		select {
		case it := <-c.items:
			if ctl, ok := it.(*stream.Control); ok && ctl.Op == stream.ControlEndOfAudio {
				// response.done follows output_audio.done.
				for i := 0; i < 50 && len(timeline.Events(rec.Records(), timeline.AgentResponseCompleted)) == 0; i++ {
					time.Sleep(10 * time.Millisecond)
				}
				sess.Close()
				if n := len(timeline.Events(rec.Records(), timeline.AgentResponseCompleted)); n != 1 {
					t.Errorf("%d response.completed", n)
				}
				if errs := timeline.Events(rec.Records(), timeline.Error); len(errs) != 0 {
					t.Errorf("errors (unmapped acks?): %v", errs)
				}
				return
			}
		case <-deadline:
			t.Fatal("no end-of-audio control")
		}
	}
}

// A tool call becomes tool.requested; the result goes back as a
// function_call_output item and the agent then answers.
func TestToolRoundTrip(t *testing.T) {
	cfg := fastConfig()
	cfg.ResponseDuration = 300 * time.Millisecond
	url := startMock(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx = session.WithTools(ctx, []session.ToolDecl{{Name: "calendar.create", Arguments: map[string]any{"title": "Lunch", "minutes": 30.0}}})
	rec := timeline.NewRecorder(time.Now())
	sess, err := Adapter{}.Open(ctx, target.Config{Endpoint: url}, rec)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	c := newCollect(sess.Receive())
	speak(t, ctx, sess, 300*time.Millisecond)
	var call *stream.ToolCall
	for call == nil {
		select {
		case it := <-c.items:
			call, _ = it.(*stream.ToolCall)
		case <-time.After(2 * time.Second):
			t.Fatal("no tool call")
		}
	}
	if call.Name != "calendar.create" || call.Arguments["title"] != "Lunch" || call.Arguments["minutes"] != 30.0 {
		t.Errorf("call %+v", call)
	}
	if err := sess.Send(ctx, &stream.ToolResult{ID: call.ID, Name: call.Name, Result: map[string]any{"ok": true}}); err != nil {
		t.Fatal(err)
	}
	c.firstAudio(t)
	if n := len(timeline.Events(rec.Records(), timeline.ToolRequested)); n != 1 {
		t.Errorf("%d tool.requested", n)
	}
}

func TestToolSchema(t *testing.T) {
	d := toolDef(session.ToolDecl{Name: "pay", Arguments: map[string]any{"amount": 5.0, "to": "Ann", "urgent": true}})
	props := d.Parameters["properties"].(map[string]any)
	for k, want := range map[string]string{"amount": "number", "to": "string", "urgent": "boolean"} {
		if got := props[k].(map[string]any)["type"]; got != want {
			t.Errorf("%s: %v", k, got)
		}
	}
	if req := d.Parameters["required"].([]string); strings.Join(req, ",") != "amount,to,urgent" {
		t.Errorf("required %v", req)
	}
}

func TestOpenErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rec := timeline.NewRecorder(time.Now())
	url := startMock(t, fastConfig())
	if _, err := (Adapter{}).Open(ctx, target.Config{Endpoint: url + "?require_auth=true"}, rec); err == nil {
		t.Error("missing credentials should fail the dial")
	}
	for _, cfg := range []map[string]string{{"audio_rate": "x"}, {"client_cancel": "maybe"}} {
		if _, err := (Adapter{}).Open(ctx, target.Config{Endpoint: url, Config: cfg}, rec); err == nil {
			t.Errorf("%v should fail", cfg)
		}
	}
	sess, err := Adapter{}.Open(ctx, target.Config{Endpoint: url}, rec)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Send(ctx, &stream.Text{Text: "hi"}); err == nil {
		t.Error("text should be unsupported")
	}
	if err := sess.Send(ctx, &stream.Audio{Codec: stream.CodecPCM16, SampleRate: 24000, Channels: 1, Payload: make([]byte, 480)}); err == nil {
		t.Error("rate mismatch should be rejected")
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
	c := newCollect(sess.Receive())
	<-c.done
	sess.Close()
	fatal := false
	for len(c.items) > 0 {
		if e, ok := (<-c.items).(*stream.Error); ok && e.Fatal {
			fatal = true
		}
	}
	if !fatal {
		t.Error("expected a fatal error item")
	}
}

// The service ends a turn only while input audio keeps arriving, and
// scenarios send utterances, not a microphone: without the adapter's
// silence the turn never ends and the agent never answers (seen on the
// real service, 2026-11-03; the imitation behaves the same way).
func TestSilenceEndsTurn(t *testing.T) {
	for _, send := range []string{"true", "false"} {
		t.Run("send_silence="+send, func(t *testing.T) {
			url := startMock(t, fastConfig())
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			rec := timeline.NewRecorder(time.Now())
			sess, err := Adapter{}.Open(ctx, target.Config{Endpoint: url, Config: map[string]string{"send_silence": send}}, rec)
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			c := newCollect(sess.Receive())
			speak(t, ctx, sess, 300*time.Millisecond)
			answered := false
			select {
			case <-c.audio:
				answered = true
			case <-time.After(1500 * time.Millisecond):
			}
			if answered != (send == "true") {
				t.Errorf("answered=%v", answered)
			}
			if eot := len(timeline.Events(rec.Records(), timeline.VADEOT)); (eot > 0) != (send == "true") {
				t.Errorf("%d vad.eot", eot)
			}
		})
	}
}

// Zoom refuses "calendar.create" as a function name: it is sent as
// calendar_create (TestTools checks calls come back under the scenario name).
func TestToolWireName(t *testing.T) {
	if got := toolDef(session.ToolDecl{Name: "calendar.create"}).Name; got != "calendar_create" {
		t.Errorf("wire name %q", got)
	}
	d := toolDef(session.ToolDecl{Name: "c", Arguments: map[string]any{"time": "16:00"}, Description: "Books.", Descriptions: map[string]string{"time": "24-hour HH:MM"}})
	if d.Description != "Books." || d.Parameters["properties"].(map[string]any)["time"].(map[string]any)["description"] != "24-hour HH:MM" {
		t.Errorf("descriptions not sent: %+v", d)
	}
	if got := session.FunctionName("a-b_C9"); got != "a-b_C9" {
		t.Errorf("valid name changed: %q", got)
	}
}
