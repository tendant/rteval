// Package testtarget is an in-repo mock live agent (design §44). One
// behaviour engine (engine.go) sits behind two wire protocols:
//
//   - Server: the reference protocol in adapter/canonical/wire
//     (JSON control + binary audio, rich lifecycle events);
//   - LiveServer (live.go): an imitation of OpenAI's GPT-Live WebSocket
//     protocol (all JSON, base64 audio, no lifecycle events).
//
// Both simulate server-side VAD, a delayed paced audio response, and
// cancel-on-speech (barge-in) with configurable latencies. Their purpose is
// to make L0/L1 hermetic and to let tests provoke oracle failures
// deterministically; neither is a reference implementation of a good agent.
package testtarget

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tendant/rteval/adapter/canonical/wire"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/transport/websocket"
)

// Server serves the reference protocol; it is an http.Handler that
// upgrades every request to a mock session.
type Server struct {
	Config Config
	// Logf receives diagnostic output; nil discards.
	Logf func(format string, args ...any)
	// World records tool calls per session; StateHandler serves it.
	World *World

	nextID atomic.Int64
}

// New creates a reference-protocol server with cfg.
func New(cfg Config) *Server { return &Server{Config: cfg, World: NewWorld()} }

// World is the mock's external state: which tools each session's agent
// asked to run, with what arguments. A final-state oracle reads it.
type World struct {
	mu    sync.Mutex
	calls map[string][]worldCall // session id -> calls
}

type worldCall struct {
	Name      string         `json:"name"`
	ID        string         `json:"id"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// NewWorld creates an empty world.
func NewWorld() *World { return &World{calls: map[string][]worldCall{}} }

// Record notes a tool call issued in a session.
func (w *World) Record(session, id, name string, args map[string]any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls[session] = append(w.calls[session], worldCall{Name: name, ID: id, Arguments: args})
}

// Snapshot returns a session's state: {"calls": [...], "counts": {name: n}}.
func (w *World) Snapshot(session string) map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	calls := w.calls[session]
	counts := map[string]int{}
	for _, c := range calls {
		counts[c.Name]++
	}
	if calls == nil {
		calls = []worldCall{}
	}
	return map[string]any{"session": session, "calls": calls, "counts": counts}
}

// StateHandler serves GET /state?session=<id> as JSON.
func (w *World) StateHandler() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		json.NewEncoder(rw).Encode(w.Snapshot(r.URL.Query().Get("session")))
	})
}

// Handler returns a mux serving the reference protocol at "/", the
// GPT-Live imitation at "/live", the Zoom Voice Agent imitation at
// "/zoom", the Pipecat imitation at "/pipecat", the batch ASR, TTS and translation imitations at "/asr", "/tts"
// and "/translate", and a model judge at "/judge".
func Handler(cfg Config, logf func(string, ...any)) http.Handler {
	mux := http.NewServeMux()
	srv := New(cfg)
	srv.Logf = logf
	mux.Handle("/state", srv.World.StateHandler())
	mux.Handle("/asr", ASRServer{})
	mux.Handle("/tts", TTSServer{})
	mux.Handle("/translate", TranslateServer{})
	mux.Handle("/judge", &JudgeServer{})
	mux.Handle("/backend", BackendServer{})
	mux.Handle("/live", &LiveServer{Config: cfg, Logf: logf})
	mux.Handle("/zoom", &ZoomServer{Config: cfg, Logf: logf, World: srv.World})
	mux.Handle("/pipecat", &PipecatServer{Config: cfg, Logf: logf})
	mux.Handle("/", srv)
	return mux
}

// ListenAndServe serves h on addr until ctx is done and returns the bound
// address (useful with ":0").
func ListenAndServe(ctx context.Context, addr string, h http.Handler) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	srv := &http.Server{Handler: h}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()
	go func() { srv.Serve(ln) }()
	return ln.Addr().String(), nil
}

func (s *Server) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.Config.FromQuery(r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	conn, err := websocket.Accept(w, r)
	if err != nil {
		s.logf("accept: %v", err)
		return
	}
	id := fmt.Sprintf("mock-%d", s.nextID.Add(1))
	world := s.World
	if world == nil {
		world = NewWorld()
	}
	sess := &session{id: id, cfg: cfg, conn: conn, logf: s.logf, format: media.Default, world: world}
	sess.run(r.Context())
}

// session is the reference-protocol front-end for one Engine.
type session struct {
	id     string
	cfg    Config
	conn   *websocket.Conn
	logf   func(string, ...any)
	format media.Format
	engine *Engine
	world  *World

	ctx      context.Context
	eventSeq atomic.Int64
}

func (s *session) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.conn.Close()
	s.ctx = ctx

	if s.cfg.ErrorAfter > 0 {
		time.AfterFunc(s.cfg.ErrorAfter, func() {
			s.sendError("injected", "error_after elapsed", true)
			cancel()
		})
	}

	for {
		f, err := s.conn.Receive(ctx)
		if err != nil {
			if s.engine != nil {
				s.engine.Close()
			}
			return
		}
		switch f.Type {
		case websocket.Text:
			m, err := wire.Decode(f.Data)
			if err != nil {
				s.sendError("bad_message", err.Error(), false)
				continue
			}
			if done := s.handleMessage(m); done {
				if s.engine != nil {
					s.engine.Close()
				}
				return
			}
		case websocket.Binary:
			if s.engine != nil {
				s.engine.Audio(f.Data)
			}
		}
	}
}

func (s *session) handleMessage(m wire.Message) (done bool) {
	switch m.Type {
	case wire.SessionStart:
		if m.Audio != nil {
			if m.Audio.Codec != "pcm16" {
				s.sendError("unsupported_codec", "only pcm16 is supported", true)
				return true
			}
			s.format = media.Format{SampleRate: m.Audio.SampleRate, Channels: m.Audio.Channels}
		}
		s.engine = NewEngine(s.cfg, s.format, s)
		var tools []ToolDecl
		for _, t := range m.Tools {
			tools = append(tools, ToolDecl{Name: t.Name, Arguments: t.Arguments})
		}
		s.engine.SetTools(tools)
		s.send(wire.Message{Type: wire.SessionStarted, Protocol: wire.ProtocolVersion, SessionID: s.id, Audio: &wire.AudioFormat{
			Codec: "pcm16", SampleRate: s.format.SampleRate, Channels: s.format.Channels,
		}})
	case wire.InputText:
		if s.engine != nil {
			s.engine.Text(m.Text)
		}
	case wire.InputCommit:
		if s.engine != nil {
			s.engine.Commit()
		}
	case wire.ResponseCancel:
		if s.engine != nil {
			s.engine.CancelResponse("client")
		}
	case wire.ToolResult:
		if s.engine != nil {
			s.engine.ToolResult(m.CallID)
		}
	case wire.SessionClose:
		return true
	default:
		s.sendError("unknown_type", m.Type, false)
	}
	return false
}

// Emitter implementation.

func (s *session) Event(name string, attrs map[string]any) {
	id := fmt.Sprintf("evt_%d", s.eventSeq.Add(1))
	s.send(wire.Message{Type: wire.Event, Name: name, ID: id, Attributes: attrs})
}

func (s *session) Audio(pcm []byte) {
	if err := s.conn.Send(s.ctx, websocket.Frame{Type: websocket.Binary, Data: pcm}); err != nil {
		s.logf("%s: send audio: %v", s.id, err)
	}
}

func (s *session) AudioEnd() { s.send(wire.Message{Type: wire.AudioEnd}) }

func (s *session) Transcript(string) {} // reported through the asr.final event

func (s *session) AgentText(text string) {
	s.send(wire.Message{Type: wire.AgentText, Text: text, Final: true})
}

func (s *session) ToolCall(id, name string, args map[string]any) {
	s.world.Record(s.id, id, name, args)
	s.send(wire.Message{Type: wire.ToolCall, CallID: id, Name: name, Arguments: args})
}

func (s *session) sendError(code, msg string, fatal bool) {
	s.send(wire.Message{Type: wire.Error, Code: code, Message: msg, Fatal: fatal})
}

func (s *session) send(m wire.Message) {
	if err := s.conn.Send(s.ctx, websocket.Frame{Type: websocket.Text, Data: wire.Encode(m)}); err != nil {
		s.logf("%s: send %s: %v", s.id, m.Type, err)
	}
}
