package testtarget

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tendant/rteval/adapter/zoomva/wire"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/transport/websocket"
)

// ZoomServer imitates Zoom's Voice Agent live-session protocol on top of
// the shared Engine: the voice-agent.zoom.v2 subprotocol, session.created
// then a required session.update, enveloped server events, server VAD and
// turn events, a response lifecycle, client cancel and truncate, and
// function calls answered with function_call_output items.
//
// Extra query knobs beyond Config.FromQuery:
//
//	require_auth=true   reject connections without "Authorization: Bearer"
type ZoomServer struct {
	Config Config
	Logf   func(format string, args ...any)
	// World, when set, records tool calls for the state endpoint (shared
	// with the reference server by Handler).
	World *World

	nextID atomic.Int64
}

func (s *ZoomServer) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

// ServeHTTP implements http.Handler.
func (s *ZoomServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cfg, err := s.Config.FromQuery(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if q.Get("require_auth") == "true" && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		http.Error(w, `{"error":{"type":"invalid_request_error","message":"missing credentials"}}`, http.StatusUnauthorized)
		return
	}
	if !strings.Contains(r.Header.Get("Sec-WebSocket-Protocol"), wire.Subprotocol) {
		http.Error(w, "subprotocol "+wire.Subprotocol+" required", http.StatusBadRequest)
		return
	}
	conn, err := websocket.AcceptProtocols(w, r, wire.Subprotocol)
	if err != nil {
		s.logf("accept: %v", err)
		return
	}
	world := s.World
	if world == nil {
		world = NewWorld()
	}
	zs := &zoomSession{id: fmt.Sprintf("zoom_mock_%d", s.nextID.Add(1)), cfg: cfg, conn: conn, logf: s.logf, world: world}
	zs.run(r.Context())
}

type zoomSession struct {
	id    string
	cfg   Config
	conn  *websocket.Conn
	logf  func(string, ...any)
	world *World

	ctx    context.Context
	engine *Engine
	seq    atomic.Int64

	mu       sync.Mutex
	response string
	item     string
	utt      any
}

func (s *zoomSession) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.conn.Close()
	s.ctx = ctx

	s.send(wire.Event{Type: wire.SessionCreated, Session: &wire.Session{ID: s.id}})
	f, err := s.conn.Receive(ctx)
	if err != nil {
		return
	}
	upd, err := wire.Decode(f.Data)
	if err != nil || upd.Type != wire.SessionUpdate || upd.Session == nil {
		s.sendError("invalid_request_error", "the first client event must be session.update")
		return
	}
	in := media.Format{SampleRate: 16000, Channels: 1}
	if l := upd.Session.Listen; l != nil && l.Format != nil {
		if l.Format.Type != "" && l.Format.Type != "pcm16" {
			s.sendError("invalid_request_error", "unsupported listen.format.type "+l.Format.Type)
			return
		}
		if l.Format.Rate != 0 {
			in.SampleRate = l.Format.Rate
		}
	}
	if sp := upd.Session.Speak; sp != nil && sp.Format != nil && sp.Format.Rate != 0 && sp.Format.Rate != wire.OutputRate {
		s.sendError("invalid_request_error", "speak.format.rate must be 16000")
		return
	}
	// The engine paces output at the input format; the service always
	// speaks at 16 kHz, so the mock answers at 16 kHz too.
	s.engine = NewEngine(s.cfg, media.Format{SampleRate: wire.OutputRate, Channels: 1}, s)
	// Like the service, end a turn only on received silence: a client
	// that stops sending audio never gets an answer.
	s.engine.UseAudioClock(in)
	defer s.engine.Close()
	if th := upd.Session.Think; th != nil {
		var decls []ToolDecl
		for _, t := range th.Tools {
			decls = append(decls, ToolDecl{Name: t.Name, Arguments: exampleArgs(t.Parameters)})
		}
		s.engine.SetTools(decls)
	}
	echo := *upd.Session
	echo.ID = s.id
	if echo.Think != nil {
		th := *echo.Think
		th.Tools = nil // not echoed
		if th.Provider != nil {
			p := *th.Provider
			p.Headers = nil // never echoed
			th.Provider = &p
		}
		echo.Think = &th
	}
	s.send(wire.Event{Type: wire.SessionUpdated, Session: &echo})

	if s.cfg.ErrorAfter > 0 {
		go func() {
			select {
			case <-ctx.Done():
			case <-time.After(s.cfg.ErrorAfter):
				s.sendError("server_error", "injected: error_after elapsed")
				cancel()
			}
		}()
	}

	for {
		f, err := s.conn.Receive(ctx)
		if err != nil {
			return
		}
		ev, err := wire.Decode(f.Data)
		if err != nil {
			s.sendError("invalid_request_error", "invalid JSON: "+err.Error())
			continue
		}
		switch ev.Type {
		case wire.InputAudioAppend:
			pcm, err := base64.StdEncoding.DecodeString(ev.Audio)
			if err != nil || len(pcm)%2 != 0 {
				s.sendError("invalid_request_error", "audio must be base64 PCM16")
				continue
			}
			s.engine.Audio(pcm)
		case wire.ResponseCancel:
			if !s.engine.Responding() {
				s.sendError("invalid_request_error", "No active response to cancel")
				continue
			}
			s.engine.CancelResponse("client_cancel")
		case wire.ItemTruncate:
			s.send(wire.Event{Type: "conversation.item.truncated", ItemID: ev.ItemID})
		case wire.ConversationCreate:
			if ev.Item != nil && ev.Item.Type == "function_call_output" {
				s.engine.ToolResult(ev.Item.CallID)
			}
		case wire.ResponseCreate:
			// The engine answers tool results on its own.
		case wire.SessionUpdate:
			s.send(wire.Event{Type: wire.SessionUpdated, Session: &echo})
		default:
			s.sendError("invalid_request_error", fmt.Sprintf("unknown event type %q", ev.Type))
		}
	}
}

// exampleArgs returns the arguments the mock calls a tool with: each
// property's first example, as the adapter declares them.
func exampleArgs(params map[string]any) map[string]any {
	props, _ := params["properties"].(map[string]any)
	out := map[string]any{}
	for k, v := range props {
		p, _ := v.(map[string]any)
		if ex, ok := p["examples"].([]any); ok && len(ex) > 0 {
			out[k] = ex[0]
		} else {
			out[k] = "value"
		}
	}
	return out
}

// Emitter implementation.

func (s *zoomSession) Event(name string, attrs map[string]any) {
	switch name {
	case "vad.speech.started":
		s.send(wire.Event{Type: wire.SpeechStarted})
		// Barge-in is built in: the service cancels the response itself,
		// right after speech_started (seen 2026-11-03). With min_barge_in
		// the engine decides instead, ignoring short sounds.
		if s.engine.cfg.MinBargeIn == 0 {
			s.engine.CancelResponse("barge_in")
		}
	case "vad.speech.ended":
		s.send(wire.Event{Type: wire.SpeechStopped})
		s.send(wire.Event{Type: "input_audio_buffer.committed"}) // as the real service does
		s.send(wire.Event{Type: wire.InputTranscript, Transcript: fmt.Sprintf("(utterance %v)", attrs["utterance"])})
	case "agent.response.started":
		id := s.nextID("resp")
		item := s.nextID("item")
		s.mu.Lock()
		s.response, s.item = id, item
		s.mu.Unlock()
		s.send(wire.Event{Type: wire.ResponseCreated, Response: &wire.Response{ID: id, Status: "in_progress"}})
		zero := 0
		s.send(wire.Event{Type: wire.OutputItemAdded, ResponseID: id, OutputIndex: &zero, Item: &wire.Item{ID: item}})
	case "agent.response.completed", "agent.response.cancelled":
		status := wire.StatusCompleted
		if name == "agent.response.cancelled" {
			status = wire.StatusCancelled
		}
		s.mu.Lock()
		id, item := s.response, s.item
		s.response, s.item = "", ""
		s.mu.Unlock()
		s.send(wire.Event{Type: "response.output_item.done", ResponseID: id, Item: &wire.Item{ID: item}})
		s.send(wire.Event{Type: wire.ResponseDone, Response: &wire.Response{ID: id, Status: status}})
	}
}

func (s *zoomSession) AgentText(text string) {
	s.mu.Lock()
	id, item := s.response, s.item
	s.mu.Unlock()
	s.send(wire.Event{Type: wire.OutputTranscriptDelta, ResponseID: id, ItemID: item, Delta: text})
}

func (s *zoomSession) Audio(pcm []byte) {
	s.mu.Lock()
	id, item := s.response, s.item
	s.mu.Unlock()
	s.send(wire.Event{Type: wire.OutputAudioDelta, ResponseID: id, ItemID: item, Delta: base64.StdEncoding.EncodeToString(pcm)})
}

func (s *zoomSession) AudioEnd() {
	s.mu.Lock()
	id, item := s.response, s.item
	s.mu.Unlock()
	s.send(wire.Event{Type: wire.OutputAudioDone, ResponseID: id, ItemID: item})
}

func (s *zoomSession) Transcript(string) {} // no text input

func (s *zoomSession) ToolCall(id, name string, args map[string]any) {
	s.world.Record(s.id, id, name, args)
	b, _ := json.Marshal(args)
	s.send(wire.Event{Type: wire.FunctionCallDone, CallID: id, Name: name, Arguments: string(b)})
}

func (s *zoomSession) nextID(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, s.seq.Add(1))
}

func (s *zoomSession) sendError(typ, msg string) {
	s.send(wire.Event{Type: wire.Error, Error: &wire.ErrorBody{Type: typ, Message: msg}})
}

func (s *zoomSession) send(e wire.Event) {
	e.EventID = s.nextID("evt")
	if err := s.conn.Send(s.ctx, websocket.Frame{Type: websocket.Text, Data: wire.EncodeServer(e)}); err != nil {
		s.logf("%s: send %s: %v", s.id, e.Type, err)
	}
}
