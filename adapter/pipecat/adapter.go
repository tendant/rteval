// Package pipecat adapts a Pipecat bot (github.com/pipecat-ai/pipecat)
// served over a WebSocket with Pipecat's ProtobufFrameSerializer: the
// setup of its WebsocketServerTransport and FastAPIWebsocketTransport
// examples. Frames are binary protobuf messages (package wire); audio is
// PCM16 both ways, at the rate each frame declares.
//
// Target configuration (targets file):
//
//	my-pipecat-bot:
//	  adapter: pipecat
//	  endpoint: ws://localhost:8765
//	  config:
//	    audio_rate: "16000"     # the rate of the audio rteval sends; default 16000
//	    rtvi: "true"            # the bot has an RTVIProcessor; default false
//	    ready_timeout: 10s      # with rtvi: how long to wait for bot-ready
//	    send_silence: "true"    # stream silence between the runner's audio; default true
//
// Between the runner's audio the adapter streams silence, as a live
// microphone does: a Pipecat bot's VAD ends a turn on heard silence, and
// with no audio at all it waits out its idle timeout (1 s) instead, which
// would be measured as the bot's latency.
//
// Without RTVI, a Pipecat bot sends only audio (and an interruption frame
// when the user starts speaking), so every observation comes from the
// runner's own client-side events, as with GPT-Live. With rtvi: "true",
// rteval sends client-ready, waits for bot-ready (a bot may hold user
// audio until then), and reads RTVI messages: user-started-speaking and
// user-stopped-speaking as VAD, bot-output as what the agent says, and
// user-transcription as what it heard. Those add observe.vad and
// observe.agent_text.
//
// Not declared: observe.response (Pipecat sends an interruption frame
// whenever the user starts speaking, not only when a reply was cut, so it
// is no cancel event), text.input (an inbound TextFrame is not a user
// turn), and agent.tools (a Pipecat bot runs its functions itself).
//
// testtarget.PipecatServer imitates the protocol at /pipecat.
package pipecat

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tendant/rteval/adapter/pipecat/wire"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/transport/websocket"
)

// Name is the adapter identifier used in targets files.
const Name = "pipecat"

// Adapter implements session.Adapter.
type Adapter struct{}

// Name implements session.Adapter.
func (Adapter) Name() string { return Name }

// Capabilities implements session.Adapter: what any Pipecat bot offers.
func (Adapter) Capabilities() capability.Set {
	return capability.NewSet(
		capability.AudioInput, capability.AudioOutput,
		capability.AgentRealtime, capability.AgentInterruption,
		capability.TransportWebSocket,
	)
}

// CapabilitiesFor implements session.TargetCapabilities: an RTVI bot also
// reports its VAD and what it says.
func (a Adapter) CapabilitiesFor(cfg target.Config) capability.Set {
	caps := a.Capabilities()
	if rtviOn(cfg) {
		caps = capability.NewSet(append(caps.Sorted(), capability.ObserveVAD, capability.ObserveAgentText, capability.ASRStreaming)...)
	}
	return caps
}

func rtviOn(cfg target.Config) bool {
	v, _ := strconv.ParseBool(cfg.Config["rtvi"])
	return v
}

// Open implements session.Adapter.
func (Adapter) Open(ctx context.Context, cfg target.Config, rec *timeline.Recorder) (session.Session, error) {
	if cfg.Endpoint == "" {
		return nil, errors.New("pipecat: endpoint is required (the bot's WebSocket, e.g. ws://localhost:8765)")
	}
	rate := 16000
	if v := cfg.Config["audio_rate"]; v != "" {
		r, err := strconv.Atoi(v)
		if err != nil || r <= 0 {
			return nil, fmt.Errorf("pipecat: audio_rate must be a sample rate in Hz, got %q", v)
		}
		rate = r
	}
	readyTimeout := 10 * time.Second
	if v := cfg.Config["ready_timeout"]; v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("pipecat: ready_timeout: %w", err)
		}
		readyTimeout = d
	}

	sendSilence := true
	if v := cfg.Config["send_silence"]; v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("pipecat: send_silence must be true or false, got %q", v)
		}
		sendSilence = b
	}

	conn, err := websocket.Dial(ctx, cfg.Endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("pipecat: %w", err)
	}
	s := &Session{conn: conn, rec: rec, rate: rate, rtvi: rtviOn(cfg), out: make(chan stream.Item, 256)}
	s.readCtx, s.readCancel = context.WithCancel(context.Background())
	s.readDone = make(chan struct{})
	s.ready = make(chan wire.Message, 1)

	if s.rtvi {
		id := fmt.Sprintf("rteval-%d", time.Now().UnixNano())
		s.id = id
		ready := wire.MessageFrame(wire.Message{Type: wire.RTVIClientReady, ID: id, Data: map[string]any{
			"version": wire.RTVIVersion, "about": map[string]any{"library": "rteval"},
		}})
		if err := s.sendFrame(ctx, ready); err != nil {
			conn.Close()
			return nil, fmt.Errorf("pipecat: client-ready: %w", err)
		}
	}
	s.lastInput.Store(time.Now().UnixNano())
	go s.readLoop()
	if sendSilence {
		go s.silence()
	}
	if s.rtvi {
		t := time.NewTimer(readyTimeout)
		defer t.Stop()
		select {
		case m := <-s.ready:
			if m.Type != wire.RTVIBotReady {
				s.Close()
				return nil, fmt.Errorf("pipecat: client-ready answered with %s: %v", m.Type, m.Data)
			}
		case <-s.readDone:
			return nil, errors.New("pipecat: the bot closed the connection before bot-ready")
		case <-t.C:
			s.Close()
			return nil, fmt.Errorf("pipecat: no bot-ready within %s; is an RTVIProcessor in the pipeline? (set rtvi: \"false\" if not)", readyTimeout)
		case <-ctx.Done():
			s.Close()
			return nil, ctx.Err()
		}
	}
	return s, nil
}

// ErrUnsupported is returned for items a Pipecat bot cannot take.
var ErrUnsupported = errors.New("pipecat: unsupported by the protocol")

// Session implements session.Session over one Pipecat WebSocket.
type Session struct {
	id   string
	conn *websocket.Conn
	rec  *timeline.Recorder
	rate int
	rtvi bool
	out  chan stream.Item

	ready    chan wire.Message // the answer to client-ready
	readyOne sync.Once

	mu       sync.Mutex
	textType string // the one RTVI message type agent text is read from

	lastInput atomic.Int64 // unix ns of the runner's last audio

	readCtx    context.Context
	readCancel context.CancelFunc
	readDone   chan struct{}
	closeOnce  sync.Once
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
			return fmt.Errorf("pipecat: unsupported codec %q", it.Codec)
		}
		if it.SampleRate != s.rate || it.Channels != 1 {
			return fmt.Errorf("pipecat: session audio is %d Hz mono; fixture is %d Hz / %d ch (resample with ffmpeg or set audio_rate)",
				s.rate, it.SampleRate, it.Channels)
		}
		s.lastInput.Store(time.Now().UnixNano())
		return s.sendFrame(ctx, wire.Frame{Kind: wire.KindAudio, Name: "InputAudioRawFrame", Audio: it.Payload,
			SampleRate: uint32(s.rate), NumChannels: 1})
	case *stream.Control:
		switch it.Op {
		case stream.ControlClose:
			return s.Close()
		case stream.ControlStart, stream.ControlCommit:
			return nil // implicit: the bot's VAD ends turns
		}
		return fmt.Errorf("%w: control %s", ErrUnsupported, it.Op)
	}
	return fmt.Errorf("%w: item %s", ErrUnsupported, item.Kind())
}

func (s *Session) sendFrame(ctx context.Context, f wire.Frame) error {
	return s.conn.Send(ctx, websocket.Frame{Type: websocket.Binary, Data: wire.Encode(f)})
}

// SilenceFrame is the silence sent per tick while the runner sends
// nothing; SilenceIdle is how long the runner must be quiet first, above
// its 20 ms pacing, so silence never lands inside an utterance.
const (
	SilenceFrame = 20 * time.Millisecond
	SilenceIdle  = 40 * time.Millisecond
)

// silence keeps input audio flowing between the runner's audio.
func (s *Session) silence() {
	frame := wire.Frame{Kind: wire.KindAudio, Name: "InputAudioRawFrame", SampleRate: uint32(s.rate), NumChannels: 1,
		Audio: media.Silence(media.Format{SampleRate: s.rate, Channels: 1}, SilenceFrame)}
	tick := time.NewTicker(SilenceFrame)
	defer tick.Stop()
	for {
		select {
		case <-s.readCtx.Done():
			return
		case <-tick.C:
			if time.Since(time.Unix(0, s.lastInput.Load())) < SilenceIdle {
				continue
			}
			if err := s.sendFrame(s.readCtx, frame); err != nil {
				return
			}
		}
	}
}

// Close implements session.Session. Pipecat has no close message: the
// socket closing ends the bot's session.
func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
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
		if f.Type != websocket.Binary {
			s.recordError("bad_message", "a text WebSocket message: is the bot's serializer ProtobufFrameSerializer?", false, nil)
			continue
		}
		fr, err := wire.Decode(f.Data)
		if err != nil {
			s.recordError("bad_message", err.Error(), false, nil)
			continue
		}
		s.handle(fr)
	}
}

func (s *Session) handle(f wire.Frame) {
	switch f.Kind {
	case wire.KindAudio:
		rate := int(f.SampleRate)
		if rate == 0 {
			rate = s.rate
		}
		ch := int(f.NumChannels)
		if ch == 0 {
			ch = 1
		}
		if ch != 1 {
			s.recordError("bad_audio", fmt.Sprintf("%d-channel audio; rteval takes mono", ch), false, nil)
			return
		}
		s.emit(&stream.Audio{Codec: stream.CodecPCM16, SampleRate: rate, Channels: 1, Payload: f.Audio,
			Duration: time.Duration(len(f.Audio)/2) * time.Second / time.Duration(rate)})
	case wire.KindText:
		// A TextFrame that reached the bot's output transport: what it says.
		s.agentText(f.Text, "text_frame")
	case wire.KindTranscription:
		s.rec.Event(timeline.ASRFinal, timeline.WithSession(s.id), timeline.WithAttr("text", f.Text),
			timeline.WithAdapter("raw_frame", "transcription"))
		s.emit(&stream.Transcript{Text: f.Text, Final: true})
	case wire.KindInterruption:
		// The bot heard the user start speaking and dropped its queued
		// audio. Not a cancel (see the package comment), and audio stops
		// arriving by itself, so there is nothing to record or drop here.
	case wire.KindMessage:
		m, ok := wire.ParseMessage(f.Data)
		if !ok {
			return // a transport message of the bot's own
		}
		s.rtviMessage(m)
	}
}

func (s *Session) rtviMessage(m wire.Message) {
	switch m.Type {
	case wire.RTVIBotReady, wire.RTVIErrorResponse:
		s.readyOne.Do(func() { s.ready <- m })
	case wire.RTVIError:
		fatal := m.Bool("fatal", false)
		s.recordError("rtvi_error", m.Str("error"), fatal, map[string]any{"raw_event_type": m.Type})
	case wire.RTVIUserStartedSpeaking:
		s.rec.Event(timeline.VADSpeechStarted, timeline.WithSession(s.id), timeline.WithAdapter("raw_event_type", m.Type))
	case wire.RTVIUserStoppedSpeaking:
		s.rec.Event(timeline.VADEOT, timeline.WithSession(s.id), timeline.WithAdapter("raw_event_type", m.Type))
	case wire.RTVIUserTranscription:
		name := timeline.ASRPartial
		if m.Bool("final", false) {
			name = timeline.ASRFinal
		}
		s.rec.Event(name, timeline.WithSession(s.id), timeline.WithAttr("text", m.Str("text")),
			timeline.WithAdapter("raw_event_type", m.Type))
		s.emit(&stream.Transcript{Text: m.Str("text"), Final: name == timeline.ASRFinal})
	case wire.RTVIBotOutput:
		if m.Bool("spoken", true) {
			s.agentText(m.Str("text"), m.Type)
		}
	case wire.RTVIBotTranscription, wire.RTVIBotTTSText:
		s.agentText(m.Str("text"), m.Type)
	case wire.RTVIBotLLMStarted:
		s.rec.Event(timeline.LLMStarted, timeline.WithSession(s.id), timeline.WithAdapter("raw_event_type", m.Type))
	case wire.RTVIBotTTSStarted:
		s.rec.Event(timeline.TTSStarted, timeline.WithSession(s.id), timeline.WithAdapter("raw_event_type", m.Type))
	}
	// bot-started/stopped-speaking are the runner's own agent.audio.*,
	// observed on the client; function calls run inside the bot.
}

// agentText records what the agent says. A bot may send the same words
// as several RTVI messages (bot-output, and the deprecated
// bot-transcription and bot-tts-text); the first kind seen is the one
// used for the rest of the session.
func (s *Session) agentText(text, kind string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	if s.textType == "" {
		s.textType = kind
	}
	use := s.textType == kind
	s.mu.Unlock()
	if !use {
		return
	}
	s.rec.Event(timeline.AgentText, timeline.WithSession(s.id), timeline.WithAttr("text", text),
		timeline.WithAttr("final", true), timeline.WithAdapter("raw_event_type", kind))
	s.emit(&stream.Text{Role: stream.RoleAgent, Text: text})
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
