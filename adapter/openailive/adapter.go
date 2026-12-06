// Package openailive adapts OpenAI's GPT-Live WebSocket API to the
// canonical model. It is the first "real vendor" adapter and a deliberate
// stress test of the design: GPT-Live reports no VAD, response-lifecycle,
// or audio-done events, so nearly every observation in a scenario comes
// from the runner's own client-side events (design §14.2).
//
// Target configuration (targets file):
//
//	openai-live:
//	  adapter: openai-live
//	  endpoint: wss://api.openai.com/v1/live/sessions   # default
//	  config:
//	    api_key: ${OPENAI_API_KEY}     # sent as Authorization: Bearer
//	    model: gpt-live-1              # default
//	    voice: marin                   # default
//	    audio_rate: "16000"            # 16000 or 24000; default 16000
//	    instructions: "Be concise."    # optional
//
// The same adapter runs against testtarget.LiveServer, which imitates the
// protocol without credentials.
package openailive

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/tendant/rteval/adapter/openailive/wire"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/transport/websocket"
)

// Name is the adapter identifier used in targets files.
const Name = "openai-live"

// Adapter implements session.Adapter.
type Adapter struct{}

// Name implements session.Adapter.
func (Adapter) Name() string { return Name }

// Capabilities implements session.Adapter. Absent on purpose: text.input
// (no text-turn event on the primary WebSocket), observe.vad and
// observe.response (the protocol has no such events), and agent.tools:
// GPT-Live does not call tools, it delegates (CapabilitiesFor).
func (Adapter) Capabilities() capability.Set {
	return capability.NewSet(
		capability.AudioInput, capability.AudioOutput,
		capability.ASRStreaming,
		capability.AgentRealtime, capability.AgentInterruption,
		capability.ObserveAgentText,
		capability.TransportWebSocket,
	)
}

// CapabilitiesFor implements session.TargetCapabilities: a target with a
// backend_url takes tools, through delegation to the backend the runner
// plays (runner/functional/backend.go).
func (a Adapter) CapabilitiesFor(cfg target.Config) capability.Set {
	caps := a.Capabilities()
	if cfg.Config["backend_url"] != "" {
		caps = capability.NewSet(append(caps.Sorted(), capability.AgentTools)...)
	}
	return caps
}

// Open implements session.Adapter.
func (Adapter) Open(ctx context.Context, cfg target.Config, rec *timeline.Recorder) (session.Session, error) {
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = wire.Endpoint
	}
	rate := 16000
	if v := cfg.Config["audio_rate"]; v != "" {
		r, err := strconv.Atoi(v)
		if err != nil || (r != 16000 && r != 24000) {
			return nil, fmt.Errorf("openai-live: audio_rate must be 16000 or 24000, got %q", v)
		}
		rate = r
	}
	model := cfg.Config["model"]
	if model == "" {
		model = "gpt-live-1"
	}
	voice := cfg.Config["voice"]
	if voice == "" {
		voice = "marin"
	}
	header := http.Header{}
	if key := cfg.Config["api_key"]; key != "" {
		header.Set("Authorization", "Bearer "+key)
	}

	conn, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{Header: header})
	if err != nil {
		return nil, err
	}
	start := wire.Event{Type: wire.SessionStart, EventID: "rteval_start", Session: &wire.Session{
		Model:        model,
		Instructions: session.Instructions(ctx, cfg.Config["instructions"]),
		Audio: &wire.Audio{
			Format: &wire.Format{Type: "audio/pcm", Rate: rate},
			Output: &wire.Output{Voice: voice},
		},
	}}
	if err := conn.Send(ctx, websocket.Frame{Type: websocket.Text, Data: wire.Encode(start)}); err != nil {
		conn.Close()
		return nil, err
	}

	// Handshake: skip informational events until session.started or error.
	var started wire.Event
	for {
		f, err := conn.Receive(ctx)
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("openai-live: handshake: %w", err)
		}
		ev, err := wire.Decode(f.Data)
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("openai-live: handshake: %w", err)
		}
		switch ev.Type {
		case wire.SessionStarted:
			started = ev
		case wire.Error:
			conn.Close()
			return nil, fmt.Errorf("openai-live: session.start rejected: %s", describe(ev.Error))
		case wire.Info:
			continue
		default:
			conn.Close()
			return nil, fmt.Errorf("openai-live: handshake: unexpected %s before session.started", ev.Type)
		}
		break
	}
	format := media.Format{SampleRate: rate, Channels: 1}
	if a := started.Session; a != nil && a.Audio != nil && a.Audio.Format != nil && a.Audio.Format.Rate != 0 {
		format.SampleRate = a.Audio.Format.Rate
	}
	id := ""
	if started.Session != nil {
		id = started.Session.ID
	}

	s := &Session{id: id, conn: conn, rec: rec, format: format, out: make(chan stream.Item, 256), closed: make(chan struct{})}
	s.readCtx, s.readCancel = context.WithCancel(context.Background())
	s.readDone = make(chan struct{})
	go s.readLoop()
	return s, nil
}

func describe(e *wire.ErrorBody) string {
	if e == nil {
		return "unknown error"
	}
	return fmt.Sprintf("%s/%s: %s", e.Type, e.Code, e.Message)
}

// ErrUnsupported is returned for items GPT-Live cannot express: text
// turns and explicit cancel. Scenarios needing them should require the
// matching capability and will SKIP on this target.
var ErrUnsupported = errors.New("openai-live: unsupported by the protocol")

// Session implements session.Session over one GPT-Live WebSocket.
type Session struct {
	id     string
	conn   *websocket.Conn
	rec    *timeline.Recorder
	format media.Format
	out    chan stream.Item

	readCtx    context.Context
	readCancel context.CancelFunc
	readDone   chan struct{}
	closed     chan struct{} // closed when session.closed arrives
	closeOnce  sync.Once
	closedOnce sync.Once
}

// ID implements session.Session.
func (s *Session) ID() string { return s.id }

// Receive implements session.Session.
func (s *Session) Receive() <-chan stream.Item { return s.out }

// Send implements session.Session.
func (s *Session) Send(ctx context.Context, item stream.Item) error {
	switch it := item.(type) {
	case *stream.Audio:
		if it.Codec != stream.CodecPCM16 {
			return fmt.Errorf("openai-live: unsupported codec %q", it.Codec)
		}
		if it.SampleRate != s.format.SampleRate || it.Channels != 1 {
			return fmt.Errorf("openai-live: session audio is %d Hz mono; fixture is %d Hz / %d ch (resample with ffmpeg or set audio_rate)",
				s.format.SampleRate, it.SampleRate, it.Channels)
		}
		if len(it.Payload)%2 != 0 {
			return fmt.Errorf("openai-live: PCM16 payload must have an even byte length")
		}
		return s.send(ctx, wire.Event{Type: wire.InputAudioAppend, Audio: base64.StdEncoding.EncodeToString(it.Payload)})
	case *stream.ToolResult:
		// A client-delegation result. GPT-Live says commentary aloud and
		// treats thinking as silent context; results are text either way.
		typ := wire.CommentaryAppend
		if it.Error != "" {
			typ = wire.ThinkingAppend
		}
		content := it.Error
		if content == "" {
			content = fmt.Sprint(it.Result)
		}
		id := it.ID
		return s.send(ctx, wire.Event{Type: typ, EventID: "rteval_tool_" + id, DelegationID: &id, Content: content})
	case *stream.Control:
		switch it.Op {
		case stream.ControlClose:
			return s.Close()
		case stream.ControlStart, stream.ControlCommit:
			return nil // implicit: server VAD, no commit
		}
		return fmt.Errorf("%w: control %s", ErrUnsupported, it.Op)
	}
	return fmt.Errorf("%w: item %s", ErrUnsupported, item.Kind())
}

func (s *Session) send(ctx context.Context, e wire.Event) error {
	return s.conn.Send(ctx, websocket.Frame{Type: websocket.Text, Data: wire.Encode(e)})
}

// Close implements session.Session: sends session.close, waits briefly for
// session.closed (which carries final usage), then closes the socket.
func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if sendErr := s.send(ctx, wire.Event{Type: wire.SessionClose, EventID: "rteval_close"}); sendErr == nil {
			select {
			case <-s.closed:
			case <-s.readDone:
			case <-ctx.Done():
				s.rec.Event(timeline.Error, timeline.WithSession(s.id),
					timeline.WithAttr("code", "close_timeout"), timeline.WithAttr("message", "no session.closed within 3s"))
			}
		}
		s.readCancel()
		err = s.conn.Close()
		<-s.readDone
	})
	return err
}

func (s *Session) readLoop() {
	defer close(s.readDone)
	defer close(s.out)
	for {
		f, err := s.conn.Receive(s.readCtx)
		if err != nil {
			if s.readCtx.Err() == nil && !websocket.IsClosed(err) && !errors.Is(err, context.Canceled) {
				s.recordError("transport", err.Error(), true, nil)
			}
			return
		}
		ev, err := wire.Decode(f.Data)
		if err != nil {
			s.recordError("bad_message", err.Error(), false, nil)
			continue
		}
		s.handle(ev)
	}
}

func (s *Session) handle(ev wire.Event) {
	meta := func() map[string]any { return map[string]any{"raw_event_type": ev.Type, "raw_event_id": ev.EventID} }
	switch ev.Type {
	case wire.OutputAudioDelta:
		pcm, err := base64.StdEncoding.DecodeString(ev.Delta)
		if err != nil {
			s.recordError("bad_audio", err.Error(), false, meta())
			return
		}
		s.emit(&stream.Audio{
			Codec: stream.CodecPCM16, SampleRate: s.format.SampleRate, Channels: 1,
			Payload: pcm, Duration: s.format.Duration(len(pcm)),
		})
	case wire.InputTranscriptDelta:
		// Fragments never mark a completed turn, so they are partials.
		opts := []timeline.Option{timeline.WithSession(s.id), timeline.WithAttr("text", ev.Delta),
			timeline.WithAdapter("raw_event_id", ev.EventID)}
		if ev.StartMs != nil {
			opts = append(opts, timeline.WithAdapter("start_ms", *ev.StartMs))
		}
		if ev.EndMs != nil {
			opts = append(opts, timeline.WithAdapter("end_ms", *ev.EndMs))
		}
		s.rec.Event(timeline.ASRPartial, opts...)
		s.emit(&stream.Transcript{Meta: stream.Meta{Adapter: meta()}, Text: ev.Delta, Final: false})
	case wire.OutputTranscriptDelta:
		// Fragments of the agent's speech; the stream never marks one final.
		s.rec.Event(timeline.AgentText, timeline.WithSession(s.id), timeline.WithAttr("text", ev.Delta),
			timeline.WithAttr("final", false), timeline.WithAdapter("raw_event_id", ev.EventID))
		s.emit(&stream.Text{Meta: stream.Meta{Adapter: meta()}, Role: stream.RoleAgent, Text: ev.Delta})
	case wire.UsageUpdated:
		if ev.Usage != nil {
			s.rec.Sample("usage_audio_seconds", ev.Usage.Seconds, timeline.WithSession(s.id), timeline.WithUnit("s"))
		}
	case wire.SessionClosed:
		if ev.Usage != nil {
			s.rec.Sample("usage_audio_seconds", ev.Usage.Seconds, timeline.WithSession(s.id), timeline.WithUnit("s"),
				timeline.WithAdapter("reason", ev.Reason))
		}
		// Anything but a requested close is a session failure.
		if ev.Reason != "" && ev.Reason != "close_requested" {
			s.recordError("session_closed", "session closed: "+ev.Reason, true, meta())
		}
		s.closedOnce.Do(func() { close(s.closed) })
	case wire.Error:
		fatal := ev.Error != nil && ev.Error.Type == "server_error"
		s.recordError(errCode(ev.Error), describe(ev.Error), fatal, meta())
	case wire.DelegationCreated:
		// The model wants the client to do backend work: canonically a tool
		// request. GPT-Live does not say what for; the transcript does.
		id, target := "", ""
		if ev.Delegation != nil {
			id, target = ev.Delegation.ID, ev.Delegation.Target
		}
		opts := []timeline.Option{timeline.WithSession(s.id), timeline.WithAttr("name", "delegation"),
			timeline.WithAttr("id", id), timeline.WithAttr("arguments", map[string]any{"target": target}),
			timeline.WithAdapter("raw_event_type", ev.Type), timeline.WithAdapter("target", target)}
		if ev.OffsetMs != nil {
			opts = append(opts, timeline.WithAdapter("offset_ms", *ev.OffsetMs))
		}
		s.rec.Event(timeline.ToolRequested, opts...)
		s.emit(&stream.ToolCall{Meta: stream.Meta{Adapter: meta()}, ID: id, Name: "delegation", Arguments: map[string]any{"target": target}})
	case wire.SessionUpdated, wire.Info,
		"session.instructions.appended", "session.input_audio.muted", "session.input_audio.unmuted",
		"session.commentary.appended", "session.thinking.appended":
		// Acknowledgements: nothing canonical to record.
	default:
		// Unknown to this adapter version: keep as diagnostics only.
		s.rec.Event(timeline.Error, timeline.WithSession(s.id), timeline.WithAttr("code", "unknown_event"),
			timeline.WithAdapter("raw_event_type", ev.Type), timeline.WithAdapter("raw_event_id", ev.EventID))
	}
}

func errCode(e *wire.ErrorBody) string {
	if e == nil || e.Code == "" {
		return "error"
	}
	return e.Code
}

func (s *Session) recordError(code, msg string, fatal bool, adapter map[string]any) {
	opts := []timeline.Option{timeline.WithSession(s.id), timeline.WithAttr("code", code),
		timeline.WithAttr("message", msg), timeline.WithAttr("fatal", fatal)}
	for k, v := range adapter {
		opts = append(opts, timeline.WithAdapter(k, v))
	}
	s.rec.Event(timeline.Error, opts...)
	s.emit(&stream.Error{Meta: stream.Meta{Adapter: adapter}, Code: code, Message: msg, Fatal: fatal})
}

// emit delivers an item without blocking the read loop forever.
func (s *Session) emit(it stream.Item) {
	select {
	case s.out <- it:
	case <-s.readCtx.Done():
	case <-time.After(5 * time.Second):
		s.rec.Event(timeline.Error, timeline.WithSession(s.id),
			timeline.WithAttr("code", "consumer_stalled"), timeline.WithAttr("item", string(it.Kind())))
	}
}
