// Package testtarget is an in-repo mock live agent (design §44). It speaks
// the reference protocol in adapter/canonical/wire over WebSocket and
// simulates server-side VAD, a delayed paced audio response, and
// cancel-on-speech (barge-in) with configurable latencies.
//
// Its purpose is to make L0/L1 hermetic and to let tests provoke oracle
// failures deterministically. It is not a reference implementation of a
// good agent.
package testtarget

import (
	"context"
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

// Server is an http.Handler that upgrades every request to a mock session.
type Server struct {
	Config Config
	// Logf receives diagnostic output; nil discards.
	Logf func(format string, args ...any)

	nextID atomic.Int64
}

// New creates a server with cfg.
func New(cfg Config) *Server { return &Server{Config: cfg} }

// ListenAndServe serves on addr until ctx is done and returns the bound
// address (useful with ":0").
func (s *Server) ListenAndServe(ctx context.Context, addr string) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	srv := &http.Server{Handler: s}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			s.logf("serve: %v", err)
		}
	}()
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
	sess := &session{id: id, cfg: cfg, conn: conn, logf: s.logf, format: media.Default}
	sess.run(r.Context())
}

// session is one mock conversation. All state transitions happen under mu;
// the response goroutine only reads its own cancel context.
type session struct {
	id     string
	cfg    Config
	conn   *websocket.Conn
	logf   func(string, ...any)
	format media.Format

	mu          sync.Mutex
	speaking    bool        // user speech in progress
	eotTimer    *time.Timer // fires VADSilence after the last speech frame
	responding  bool
	cancelResp  context.CancelFunc
	stopTimer   *time.Timer // fires StopLatency after speech during response
	respDone    chan struct{}
	eventSeq    int
	utteranceID int
}

func (s *session) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.conn.Close()
	defer s.teardown()

	if s.cfg.ErrorAfter > 0 {
		time.AfterFunc(s.cfg.ErrorAfter, func() {
			s.sendError(ctx, "injected", "error_after elapsed", true)
			cancel()
		})
	}

	for {
		f, err := s.conn.Receive(ctx)
		if err != nil {
			return
		}
		switch f.Type {
		case websocket.Text:
			m, err := wire.Decode(f.Data)
			if err != nil {
				s.sendError(ctx, "bad_message", err.Error(), false)
				continue
			}
			if done := s.handleMessage(ctx, m); done {
				return
			}
		case websocket.Binary:
			s.handleAudio(ctx, f.Data)
		}
	}
}

func (s *session) handleMessage(ctx context.Context, m wire.Message) (done bool) {
	switch m.Type {
	case wire.SessionStart:
		if m.Audio != nil {
			if m.Audio.Codec != "pcm16" {
				s.sendError(ctx, "unsupported_codec", "only pcm16 is supported", true)
				return true
			}
			s.format = media.Format{SampleRate: m.Audio.SampleRate, Channels: m.Audio.Channels}
		}
		s.send(ctx, wire.Message{Type: wire.SessionStarted, SessionID: s.id, Audio: &wire.AudioFormat{
			Codec: "pcm16", SampleRate: s.format.SampleRate, Channels: s.format.Channels,
		}})
	case wire.InputText:
		// Text input is treated as an instant utterance: EOT now.
		s.mu.Lock()
		s.utteranceID++
		s.mu.Unlock()
		s.event(ctx, "asr.final", map[string]any{"text": m.Text})
		s.onEOT(ctx)
	case wire.InputCommit:
		s.mu.Lock()
		if s.speaking {
			s.mu.Unlock()
			s.endSpeech(ctx)
		} else {
			s.mu.Unlock()
		}
	case wire.ResponseCancel:
		s.cancelResponse(ctx, "client")
	case wire.SessionClose:
		return true
	default:
		s.sendError(ctx, "unknown_type", m.Type, false)
	}
	return false
}

func (s *session) handleAudio(ctx context.Context, pcm []byte) {
	isSpeech := media.RMS(pcm) >= s.cfg.VADThreshold
	s.mu.Lock()
	if !isSpeech {
		s.mu.Unlock()
		return
	}
	if !s.speaking {
		s.speaking = true
		s.utteranceID++
		s.mu.Unlock()
		s.event(ctx, "vad.speech.started", nil)
		s.mu.Lock()
	}
	// Re-arm EOT.
	if s.eotTimer != nil {
		s.eotTimer.Stop()
	}
	s.eotTimer = time.AfterFunc(s.cfg.VADSilence, func() { s.endSpeech(ctx) })
	// Barge-in: speech while responding stops the response after StopLatency.
	if s.responding && s.stopTimer == nil {
		s.stopTimer = time.AfterFunc(s.cfg.StopLatency, func() { s.cancelResponse(ctx, "barge_in") })
	}
	s.mu.Unlock()
}

func (s *session) endSpeech(ctx context.Context) {
	s.mu.Lock()
	if !s.speaking {
		s.mu.Unlock()
		return
	}
	s.speaking = false
	s.mu.Unlock()
	s.event(ctx, "vad.speech.ended", nil)
	s.onEOT(ctx)
}

func (s *session) onEOT(ctx context.Context) {
	s.event(ctx, "vad.eot", nil)
	s.mu.Lock()
	if s.responding {
		// A response is already playing (e.g. speech ended before the
		// stop timer fired); cancel it first, then answer the new input.
		s.mu.Unlock()
		s.cancelResponse(ctx, "new_input")
		s.mu.Lock()
	}
	rctx, cancel := context.WithCancel(ctx)
	s.responding = true
	s.cancelResp = cancel
	s.respDone = make(chan struct{})
	done := s.respDone
	s.mu.Unlock()
	go s.respond(rctx, done)
}

func (s *session) respond(ctx context.Context, done chan struct{}) {
	defer close(done)
	select {
	case <-time.After(s.cfg.ResponseDelay):
	case <-ctx.Done():
		return
	}
	s.event(ctx, "agent.response.started", nil)
	frame := media.Tone(s.format, s.cfg.ToneHz, 0.3, s.cfg.FrameInterval)
	tick := time.NewTicker(s.cfg.FrameInterval)
	defer tick.Stop()
	deadline := time.Now().Add(s.cfg.ResponseDuration)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := s.conn.Send(ctx, websocket.Frame{Type: websocket.Binary, Data: frame}); err != nil {
				return
			}
		}
	}
	s.finishResponse(context.WithoutCancel(ctx), "agent.response.completed", nil)
}

// cancelResponse stops a playing response. Safe to call when idle.
func (s *session) cancelResponse(ctx context.Context, reason string) {
	s.mu.Lock()
	if !s.responding {
		s.mu.Unlock()
		return
	}
	cancel, done := s.cancelResp, s.respDone
	s.mu.Unlock()
	cancel()
	<-done
	s.finishResponse(ctx, "agent.response.cancelled", map[string]any{"reason": reason})
}

func (s *session) finishResponse(ctx context.Context, eventName string, attrs map[string]any) {
	s.mu.Lock()
	if !s.responding {
		s.mu.Unlock()
		return
	}
	s.responding = false
	s.cancelResp = nil
	if s.stopTimer != nil {
		s.stopTimer.Stop()
		s.stopTimer = nil
	}
	s.mu.Unlock()
	s.send(ctx, wire.Message{Type: wire.AudioEnd})
	s.event(ctx, eventName, attrs)
}

func (s *session) teardown() {
	s.mu.Lock()
	if s.eotTimer != nil {
		s.eotTimer.Stop()
	}
	if s.stopTimer != nil {
		s.stopTimer.Stop()
	}
	cancel := s.cancelResp
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *session) event(ctx context.Context, name string, attrs map[string]any) {
	s.mu.Lock()
	s.eventSeq++
	id := fmt.Sprintf("evt_%d", s.eventSeq)
	utt := s.utteranceID
	s.mu.Unlock()
	if attrs == nil {
		attrs = map[string]any{}
	}
	attrs["utterance"] = utt
	s.send(ctx, wire.Message{Type: wire.Event, Name: name, ID: id, Attributes: attrs})
}

func (s *session) sendError(ctx context.Context, code, msg string, fatal bool) {
	s.send(ctx, wire.Message{Type: wire.Error, Code: code, Message: msg, Fatal: fatal})
}

func (s *session) send(ctx context.Context, m wire.Message) {
	if err := s.conn.Send(ctx, websocket.Frame{Type: websocket.Text, Data: wire.Encode(m)}); err != nil {
		s.logf("%s: send %s: %v", s.id, m.Type, err)
	}
}
