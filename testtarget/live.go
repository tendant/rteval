package testtarget

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tendant/rteval/adapter/openailive/wire"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/transport/websocket"
)

// LiveServer imitates OpenAI's GPT-Live WebSocket protocol on top of the
// shared Engine. It deliberately reproduces the protocol's shape: JSON
// only, base64 audio, transcript deltas with session-relative timing, and
// no VAD / response / cancel / audio-done events at all.
//
// Extra query knobs beyond Config.FromQuery:
//
//	require_auth=true     reject connections without "Authorization: Bearer"
//	stream_silence=true   emit continuous silence frames while not
//	                      responding, as a full-duplex service might
type LiveServer struct {
	Config Config
	Logf   func(format string, args ...any)

	nextID atomic.Int64
}

func (s *LiveServer) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

// ServeHTTP implements http.Handler.
func (s *LiveServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cfg, err := s.Config.FromQuery(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if q.Get("require_auth") == "true" && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		http.Error(w, `{"error":{"type":"invalid_request_error","code":"missing_api_key"}}`, http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r)
	if err != nil {
		s.logf("accept: %v", err)
		return
	}
	ls := &liveSession{
		id: fmt.Sprintf("live_mock_%d", s.nextID.Add(1)), cfg: cfg, conn: conn, logf: s.logf,
		streamSilence: q.Get("stream_silence") == "true", t0: time.Now(),
	}
	ls.run(r.Context())
}

type liveSession struct {
	id            string
	cfg           Config
	conn          *websocket.Conn
	logf          func(string, ...any)
	streamSilence bool
	t0            time.Time

	ctx      context.Context
	format   media.Format
	engine   *Engine
	eventSeq atomic.Int64

	mu           sync.Mutex
	audioSeconds float64
	utteranceAt  time.Time
}

func (s *liveSession) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.conn.Close()
	s.ctx = ctx

	// Handshake: the first message must be session.start with a model.
	f, err := s.conn.Receive(ctx)
	if err != nil {
		return
	}
	start, err := wire.Decode(f.Data)
	if err != nil || start.Type != wire.SessionStart {
		s.sendError("invalid_request_error", "invalid_event", "expected session.start as the first event", "", start.EventID)
		return
	}
	if start.Session == nil || start.Session.Model == "" {
		s.sendError("invalid_request_error", "missing_required_parameter", "Missing required parameter: 'session.model'.", "session.model", start.EventID)
		return
	}
	s.format = media.Format{SampleRate: 24000, Channels: 1}
	if a := start.Session.Audio; a != nil && a.Format != nil {
		if a.Format.Type != "audio/pcm" {
			s.sendError("invalid_request_error", "unsupported_value", "mock supports audio/pcm only", "session.audio.format.type", start.EventID)
			return
		}
		if a.Format.Rate != 0 {
			s.format.SampleRate = a.Format.Rate
		}
	}
	resolved := *start.Session
	resolved.ID = s.id
	resolved.Status = "active"
	resolved.ExpiresAt = float64(time.Now().Add(time.Hour).Unix())
	if resolved.Audio == nil {
		resolved.Audio = &wire.Audio{}
	}
	resolved.Audio.Format = &wire.Format{Type: "audio/pcm", Rate: s.format.SampleRate}
	if resolved.Audio.Output == nil || resolved.Audio.Output.Voice == "" {
		resolved.Audio.Output = &wire.Output{Voice: "marin"}
	}
	if resolved.Delegation == nil {
		resolved.Delegation = &wire.Delegation{Type: "client"}
	}
	s.engine = NewEngine(s.cfg, s.format, s)
	defer s.engine.Close()
	if s.cfg.Delegate {
		// Delegation as the engine's one tool: it waits for the answer.
		s.engine.SetTools([]ToolDecl{{Name: "delegation"}})
	}
	s.send(wire.Event{Type: wire.SessionStarted, EventID: s.nextEventID(), ClientEventID: start.EventID, Session: &resolved})

	if s.cfg.ErrorAfter > 0 {
		time.AfterFunc(s.cfg.ErrorAfter, func() {
			s.sendError("server_error", "injected", "error_after elapsed", "", "")
			s.send(wire.Event{Type: wire.SessionClosed, EventID: s.nextEventID(), Reason: "connection_lost", Session: &resolved, Usage: s.usage()})
			cancel()
		})
	}
	if s.streamSilence {
		go s.silence(ctx)
	}

	for {
		f, err := s.conn.Receive(ctx)
		if err != nil {
			return
		}
		if f.Type != websocket.Text {
			s.sendError("invalid_request_error", "invalid_frame", "binary frames are not supported; send session.input_audio.append", "", "")
			continue
		}
		ev, err := wire.Decode(f.Data)
		if err != nil {
			s.sendError("invalid_request_error", "invalid_json", err.Error(), "", "")
			continue
		}
		switch ev.Type {
		case wire.InputAudioAppend:
			pcm, err := base64.StdEncoding.DecodeString(ev.Audio)
			if err != nil || len(pcm)%2 != 0 {
				s.sendError("invalid_request_error", "invalid_audio", "audio must be base64 PCM16 with an even byte length", "audio", ev.EventID)
				continue
			}
			s.mu.Lock()
			s.audioSeconds += s.format.Duration(len(pcm)).Seconds()
			s.mu.Unlock()
			s.engine.Audio(pcm)
		case wire.CommentaryAppend, wire.ThinkingAppend:
			// A delegation's answer: the agent goes on.
			if ev.DelegationID != nil {
				s.engine.ToolResult(*ev.DelegationID)
			}
			ack := "session.commentary.appended"
			if ev.Type == wire.ThinkingAppend {
				ack = "session.thinking.appended"
			}
			s.send(wire.Event{Type: ack, EventID: s.nextEventID(), ClientEventID: ev.EventID})
		case wire.InstructionsAppend:
			s.send(wire.Event{Type: "session.instructions.appended", EventID: s.nextEventID(), ClientEventID: ev.EventID})
		case wire.InputAudioMute:
			s.send(wire.Event{Type: "session.input_audio.muted", EventID: s.nextEventID(), ClientEventID: ev.EventID})
		case wire.InputAudioUnmute:
			s.send(wire.Event{Type: "session.input_audio.unmuted", EventID: s.nextEventID(), ClientEventID: ev.EventID})
		case wire.SessionUpdate:
			s.send(wire.Event{Type: wire.SessionUpdated, EventID: s.nextEventID(), ClientEventID: ev.EventID, Session: &resolved})
		case wire.SessionClose:
			s.engine.Close()
			s.send(wire.Event{Type: wire.SessionClosed, EventID: s.nextEventID(), ClientEventID: ev.EventID,
				Reason: "close_requested", Session: &resolved, Usage: s.usage()})
			return
		default:
			s.sendError("invalid_request_error", "unknown_event", fmt.Sprintf("Unknown event type: %q.", ev.Type), "type", ev.EventID)
		}
	}
}

// silence streams zero frames whenever the engine is not responding.
func (s *liveSession) silence(ctx context.Context) {
	frame := media.Silence(s.format, s.cfg.FrameInterval)
	tick := time.NewTicker(s.cfg.FrameInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !s.engine.Responding() {
				s.Audio(frame)
			}
		}
	}
}

func (s *liveSession) usage() *wire.Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &wire.Usage{Seconds: s.audioSeconds}
}

func (s *liveSession) ms(t time.Time) *float64 {
	v := float64(t.Sub(s.t0).Milliseconds())
	return &v
}

// Emitter implementation: GPT-Live exposes no lifecycle events, so most
// engine events are dropped; transcripts stand in for what it does expose.

func (s *liveSession) Event(name string, attrs map[string]any) {
	switch name {
	case "vad.speech.started":
		s.mu.Lock()
		s.utteranceAt = time.Now()
		s.mu.Unlock()
	case "vad.eot":
		s.mu.Lock()
		start := s.utteranceAt
		s.mu.Unlock()
		if start.IsZero() {
			start = time.Now()
		}
		s.send(wire.Event{Type: wire.InputTranscriptDelta, EventID: s.nextEventID(),
			Delta: fmt.Sprintf("(utterance %v)", attrs["utterance"]), StartMs: s.ms(start), EndMs: s.ms(time.Now())})
	}
}

func (s *liveSession) AgentText(text string) {
	now := time.Now()
	s.send(wire.Event{Type: wire.OutputTranscriptDelta, EventID: s.nextEventID(),
		Delta: text, StartMs: s.ms(now), EndMs: s.ms(now.Add(s.cfg.ResponseDuration))})
}

func (s *liveSession) Audio(pcm []byte) {
	s.send(wire.Event{Type: wire.OutputAudioDelta, Delta: base64.StdEncoding.EncodeToString(pcm)})
}

func (s *liveSession) AudioEnd() {} // no such event on the primary WebSocket

// ToolCall is a delegation (with delegate=true): GPT-Live says "Let me
// check." and that it wants backend work, not which, then waits.
func (s *liveSession) ToolCall(id, _ string, _ map[string]any) {
	s.AgentText("Let me check.")
	s.Audio(media.Tone(s.format, 300, 0.5, 400*time.Millisecond))
	s.send(wire.Event{Type: wire.DelegationCreated, EventID: s.nextEventID(),
		Delegation: &wire.Delegation{Type: "client", ID: id, Target: "client"}})
}

func (s *liveSession) Transcript(text string) {
	now := time.Now()
	s.send(wire.Event{Type: wire.InputTranscriptDelta, EventID: s.nextEventID(), Delta: text, StartMs: s.ms(now), EndMs: s.ms(now)})
}

func (s *liveSession) nextEventID() string { return fmt.Sprintf("evt_%d", s.eventSeq.Add(1)) }

func (s *liveSession) sendError(typ, code, msg, param, clientEventID string) {
	s.send(wire.Event{Type: wire.Error, EventID: s.nextEventID(),
		Error: &wire.ErrorBody{Type: typ, Code: code, Message: msg, Param: param, ClientEventID: clientEventID}})
}

func (s *liveSession) send(e wire.Event) {
	if err := s.conn.Send(s.ctx, websocket.Frame{Type: websocket.Text, Data: wire.Encode(e)}); err != nil {
		s.logf("%s: send %s: %v", s.id, e.Type, err)
	}
}
