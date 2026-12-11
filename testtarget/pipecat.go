package testtarget

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tendant/rteval/adapter/pipecat/wire"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/transport/websocket"
)

// PipecatServer imitates a Pipecat bot behind a WebSocket transport with
// ProtobufFrameSerializer, on top of the shared Engine: binary protobuf
// frames, PCM16 audio both ways, an interruption frame whenever the user
// starts speaking, and, once the client sends RTVI client-ready, bot-ready
// and the RTVI events an RTVIProcessor sends (user speaking, user
// transcription, bot-output).
//
// Extra query knobs beyond Config.FromQuery:
//
//	rtvi=false        a bot without an RTVIProcessor: client-ready is
//	                  ignored and only audio and interruptions are sent
//	sample_rate=24000 the rate of the bot's audio and the one it expects
//	                  (default 16000)
type PipecatServer struct {
	Config Config
	Logf   func(format string, args ...any)

	nextID atomic.Int64
}

func (s *PipecatServer) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

// ServeHTTP implements http.Handler.
func (s *PipecatServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cfg, err := s.Config.FromQuery(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rate := 16000
	if v := q.Get("sample_rate"); v != "" {
		if rate, err = strconv.Atoi(v); err != nil || rate <= 0 {
			http.Error(w, "sample_rate: "+v, http.StatusBadRequest)
			return
		}
	}
	conn, err := websocket.Accept(w, r)
	if err != nil {
		s.logf("accept: %v", err)
		return
	}
	ps := &pipecatSession{
		id: fmt.Sprintf("pipecat_mock_%d", s.nextID.Add(1)), cfg: cfg, conn: conn, logf: s.logf,
		rtvi: q.Get("rtvi") != "false", format: media.Format{SampleRate: rate, Channels: 1},
	}
	ps.run(r.Context())
}

type pipecatSession struct {
	id     string
	cfg    Config
	conn   *websocket.Conn
	logf   func(string, ...any)
	rtvi   bool
	format media.Format

	ctx    context.Context
	engine *Engine

	mu          sync.Mutex
	clientReady bool // RTVI events go only to a client that said client-ready
}

func (s *pipecatSession) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.conn.Close()
	s.ctx = ctx
	s.engine = NewEngine(s.cfg, s.format, s)
	// Pipecat's VAD ends a turn on silence it hears, so a client that
	// stops sending audio leaves the turn open, as with the real bot.
	s.engine.UseAudioClock(s.format)
	defer s.engine.Close()
	if s.cfg.ErrorAfter > 0 {
		// A crashed bot: the socket just closes.
		go func() {
			select {
			case <-ctx.Done():
			case <-time.After(s.cfg.ErrorAfter):
				cancel()
			}
		}()
	}
	for {
		f, err := s.conn.Receive(ctx)
		if err != nil {
			return
		}
		if f.Type != websocket.Binary {
			continue // a ProtobufFrameSerializer bot ignores what it cannot decode
		}
		fr, err := wire.Decode(f.Data)
		if err != nil {
			continue
		}
		switch fr.Kind {
		case wire.KindAudio:
			if int(fr.SampleRate) != s.format.SampleRate || (fr.NumChannels != 0 && fr.NumChannels != 1) {
				s.logf("%s: audio at %d Hz / %d ch, expected %d Hz mono", s.id, fr.SampleRate, fr.NumChannels, s.format.SampleRate)
				continue
			}
			s.engine.Audio(fr.Audio)
		case wire.KindMessage:
			m, ok := wire.ParseMessage(fr.Data)
			if !ok || !s.rtvi || m.Type != wire.RTVIClientReady {
				continue
			}
			s.mu.Lock()
			s.clientReady = true
			s.mu.Unlock()
			s.sendRTVI(wire.RTVIBotReady, m.ID, map[string]any{"version": wire.RTVIVersion,
				"about": map[string]any{"library": "pipecat-ai (rteval mock)"}})
		}
	}
}

// Emitter implementation.

func (s *pipecatSession) Event(name string, attrs map[string]any) {
	switch name {
	case "vad.speech.started":
		// Pipecat broadcasts an interruption on every user turn start,
		// whether or not the bot was speaking.
		s.send(wire.Frame{Kind: wire.KindInterruption, Name: "InterruptionFrame"})
		s.sendRTVI(wire.RTVIUserStartedSpeaking, "", nil)
	case "vad.eot":
		s.sendRTVI(wire.RTVIUserStoppedSpeaking, "", nil)
		s.sendRTVI(wire.RTVIUserTranscription, "", map[string]any{"text": fmt.Sprintf("(utterance %v)", attrs["utterance"]),
			"final": true, "user_id": ""})
	case "agent.response.started":
		s.sendRTVI(wire.RTVIBotLLMStarted, "", nil)
	case "agent.response.cancelled":
		s.sendRTVI(wire.RTVIBotInterrupted, "", nil)
	}
}

func (s *pipecatSession) Audio(pcm []byte) {
	s.send(wire.Frame{Kind: wire.KindAudio, Name: "OutputAudioRawFrame", Audio: pcm,
		SampleRate: uint32(s.format.SampleRate), NumChannels: 1})
}

func (s *pipecatSession) AudioEnd() {}

func (s *pipecatSession) Transcript(string) {}

func (s *pipecatSession) ToolCall(string, string, map[string]any) {} // functions run inside the bot

func (s *pipecatSession) AgentText(text string) {
	s.sendRTVI(wire.RTVIBotOutput, "", map[string]any{"text": text, "spoken": true, "aggregated_by": "sentence"})
}

func (s *pipecatSession) sendRTVI(typ, id string, data map[string]any) {
	s.mu.Lock()
	ok := s.rtvi && (s.clientReady || typ == wire.RTVIBotReady)
	s.mu.Unlock()
	if ok {
		s.send(wire.MessageFrame(wire.Message{Type: typ, ID: id, Data: data}))
	}
}

func (s *pipecatSession) send(f wire.Frame) {
	if err := s.conn.Send(s.ctx, websocket.Frame{Type: websocket.Binary, Data: wire.Encode(f)}); err != nil {
		s.logf("%s: send %s: %v", s.id, f.Kind, err)
	}
}
