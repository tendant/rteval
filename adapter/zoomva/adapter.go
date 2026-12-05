// Package zoomva adapts Zoom's Voice Agent live-session WebSocket API to
// the canonical model.
//
// Unlike GPT-Live, the protocol reports server VAD and turn detection
// (input_audio_buffer.speech_started / speech_stopped) and a response
// lifecycle (response.created ... response.done), so a target on this
// adapter gets vad.* and agent.response.* events, and the benchmark can
// split its latency into end-of-turn detection and generation.
// response.output_audio.done marks the end of agent audio, so
// agent.audio.stopped does not depend on the runner's silence gap.
//
// Barge-in follows Zoom's guide for clients: when the user starts speaking
// during a response, the adapter sends response.cancel and truncates the
// item to the audio received so far. Set client_cancel: "false" to leave
// interruption entirely to the service. The service sends audio faster
// than real time, so its targets use playback: realtime and the cancel
// also flushes the runner's playback (stream.ControlFlush).
//
// The service wants continuous input audio ("including silence"): its
// turn detection only ends a turn while audio keeps arriving. Scenarios
// send utterances, not a microphone, so between them the adapter sends
// silence (send_silence: "false" turns that off).
//
// Target configuration (targets file):
//
//	zoom-va:
//	  adapter: zoom-voice-agent
//	  endpoint: wss://api.zoom.us/v2/ws/aiservices/voice-agent/live   # default
//	  config:
//	    api_key: ${ZOOM_API_KEY}       # API key or JWT, sent as Authorization: Bearer
//	    voice: jenna                   # default
//	    instructions: "Be concise."    # optional
//	    provider: zoom                 # zoom (default), openai or anthropic
//	    model: gemma-4                 # optional; the provider's default otherwise
//	    provider_api_key: ...          # required for openai/anthropic, sent as X-Api-Key
//	    reasoning_effort: low          # optional
//	    audio_rate: "16000"            # input rate; output is always 16000
//	    client_cancel: "true"          # default
//	    send_silence: "true"           # default: keep the mic open between utterances
//
// The same adapter runs against testtarget.ZoomServer, which imitates the
// protocol without credentials.
package zoomva

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tendant/rteval/adapter/zoomva/wire"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/transport/websocket"
)

// Name is the adapter identifier used in targets files.
const Name = "zoom-voice-agent"

// Adapter implements session.Adapter.
type Adapter struct{}

// Name implements session.Adapter.
func (Adapter) Name() string { return Name }

// Capabilities implements session.Adapter. Absent on purpose: text.input
// (the docs define no text-message item for the live session).
func (Adapter) Capabilities() capability.Set {
	return capability.NewSet(
		capability.AudioInput, capability.AudioOutput,
		capability.ASRStreaming,
		capability.AgentRealtime, capability.AgentInterruption, capability.AgentTools,
		capability.ObserveVAD, capability.ObserveResponse, capability.ObserveAgentText,
		capability.TransportWebSocket,
	)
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
		if err != nil || r <= 0 {
			return nil, fmt.Errorf("zoom-voice-agent: audio_rate must be a positive integer, got %q", v)
		}
		rate = r
	}
	clientCancel := true
	if v := cfg.Config["client_cancel"]; v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("zoom-voice-agent: client_cancel must be true or false, got %q", v)
		}
		clientCancel = b
	}
	sendSilence := true
	if v := cfg.Config["send_silence"]; v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("zoom-voice-agent: send_silence must be true or false, got %q", v)
		}
		sendSilence = b
	}
	think := &wire.Think{Instructions: session.Instructions(ctx, cfg.Config["instructions"])}
	if p, m := cfg.Config["provider"], cfg.Config["model"]; p != "" || m != "" {
		think.Provider = &wire.Provider{Type: p, Model: m}
		if p == "" {
			think.Provider.Type = "zoom"
		}
		if k := cfg.Config["provider_api_key"]; k != "" {
			think.Provider.Headers = map[string]string{"X-Api-Key": k}
		}
	}
	if e := cfg.Config["reasoning_effort"]; e != "" {
		think.Reasoning = &wire.Reasoning{Effort: e}
	}
	tools := session.ToolsFromContext(ctx)
	toolNames := map[string]string{} // wire name -> scenario name
	for _, t := range tools {
		d := toolDef(t)
		toolNames[d.Name] = t.Name
		think.Tools = append(think.Tools, d)
	}
	if len(think.Tools) > 0 {
		think.ToolChoice = "auto"
	}
	voice := cfg.Config["voice"]
	if voice == "" {
		voice = "jenna"
	}

	header := http.Header{}
	if key := cfg.Config["api_key"]; key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
	conn, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{Header: header, Subprotocols: []string{wire.Subprotocol}})
	if err != nil {
		return nil, err
	}
	fail := func(err error) (session.Session, error) {
		conn.Close()
		return nil, err
	}

	// Handshake: session.created, then our session.update (it must be the
	// first client event), then session.updated or an error.
	var sessionID string
	created := false
	for !created {
		ev, err := receive(ctx, conn)
		if err != nil {
			return fail(fmt.Errorf("zoom-voice-agent: handshake: %w", err))
		}
		switch ev.Type {
		case wire.SessionCreated:
			created = true
			if ev.Session != nil {
				sessionID = ev.Session.ID
			}
		case wire.Error:
			return fail(fmt.Errorf("zoom-voice-agent: connection rejected: %s", describe(ev.Error)))
		}
	}
	update := wire.Event{Type: wire.SessionUpdate, EventID: "rteval_update", Session: &wire.Session{
		Listen: &wire.Listen{Format: &wire.Format{Type: "pcm16", Rate: rate}},
		Think:  think,
		Speak:  &wire.Speak{Format: &wire.Format{Type: "pcm16", Rate: wire.OutputRate}, Voice: voice},
	}}
	if err := conn.Send(ctx, websocket.Frame{Type: websocket.Text, Data: wire.Encode(update)}); err != nil {
		return fail(err)
	}
	for {
		ev, err := receive(ctx, conn)
		if err != nil {
			return fail(fmt.Errorf("zoom-voice-agent: handshake: %w", err))
		}
		if ev.Type == wire.Error {
			return fail(fmt.Errorf("zoom-voice-agent: session.update rejected: %s", describe(ev.Error)))
		}
		if ev.Type == wire.SessionUpdated {
			if ev.Session != nil && ev.Session.ID != "" {
				sessionID = ev.Session.ID
			}
			break
		}
	}

	s := &Session{
		id: sessionID, conn: conn, rec: rec, clientCancel: clientCancel,
		inRate: rate, outFormat: media.Format{SampleRate: wire.OutputRate, Channels: 1},
		out: make(chan stream.Item, 256), toolNames: toolNames,
	}
	s.readCtx, s.readCancel = context.WithCancel(context.Background())
	s.readDone = make(chan struct{})
	s.lastInput.Store(time.Now().UnixNano())
	go s.readLoop()
	if sendSilence {
		go s.silence()
	}
	return s, nil
}

// SilenceFrame is the silence the adapter sends per tick while the runner
// sends nothing; SilenceIdle is how long the runner must be quiet first,
// above its 20 ms pacing, so silence never lands inside an utterance.
const (
	SilenceFrame = 20 * time.Millisecond
	SilenceIdle  = 40 * time.Millisecond
)

// silence keeps input audio flowing between utterances.
func (s *Session) silence() {
	frame := base64.StdEncoding.EncodeToString(media.Silence(media.Format{SampleRate: s.inRate, Channels: 1}, SilenceFrame))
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
			if err := s.send(s.readCtx, wire.Event{Type: wire.InputAudioAppend, Audio: frame}); err != nil {
				return
			}
		}
	}
}

func receive(ctx context.Context, conn *websocket.Conn) (wire.Event, error) {
	f, err := conn.Receive(ctx)
	if err != nil {
		return wire.Event{}, err
	}
	return wire.Decode(f.Data)
}

// toolDef turns a scenario tool into a function definition. Scenarios
// declare example arguments, not a schema, so the schema is inferred from
// them.
func toolDef(t session.ToolDecl) wire.Tool {
	props := map[string]any{}
	names := make([]string, 0, len(t.Arguments))
	for k, v := range t.Arguments {
		typ := "string"
		switch v.(type) {
		case float64, float32, int, int64:
			typ = "number"
		case bool:
			typ = "boolean"
		}
		// The example doubles as a hint to the model (and is what the
		// in-repo imitation calls the tool with).
		props[k] = map[string]any{"type": typ, "examples": []any{v}}
		if d := t.Descriptions[k]; d != "" {
			props[k].(map[string]any)["description"] = d
		}
		names = append(names, k)
	}
	sort.Strings(names)
	desc := t.Description
	if desc == "" {
		desc = "Tool " + t.Name + " offered by the test scenario."
	}
	return wire.Tool{Type: "function", Name: wireName(t.Name), Description: desc,
		Parameters: map[string]any{"type": "object", "properties": props, "required": names}}
}

// wireName makes a scenario tool name a valid function identifier
// (letters, digits, _ and -; Zoom refuses "calendar.create"): other
// characters become _. Tool calls are mapped back to the scenario name.
func wireName(name string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, name)
}

func describe(e *wire.ErrorBody) string {
	if e == nil {
		return "unknown error"
	}
	if e.Code != "" {
		return fmt.Sprintf("%s/%s: %s", e.Type, e.Code, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Type, e.Message)
}

// ErrUnsupported is returned for items the protocol cannot express here.
var ErrUnsupported = errors.New("zoom-voice-agent: unsupported by the protocol")

// Session implements session.Session over one Voice Agent WebSocket.
type Session struct {
	id           string
	conn         *websocket.Conn
	rec          *timeline.Recorder
	clientCancel bool
	inRate       int
	outFormat    media.Format
	toolNames    map[string]string // function name sent -> scenario tool name
	out          chan stream.Item

	mu         sync.Mutex
	responseID string // active response, "" when idle
	itemID     string // current output item
	itemBytes  int    // agent audio received for itemID
	wantReply  bool   // a tool result awaits response.create
	dropping   bool   // discard audio of a response the client cancelled

	lastInput atomic.Int64 // unix ns of the runner's last audio
	cancelAt  atomic.Int64 // unix ns of our last response.cancel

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
			return fmt.Errorf("zoom-voice-agent: unsupported codec %q", it.Codec)
		}
		if it.SampleRate != s.inRate || it.Channels != 1 {
			return fmt.Errorf("zoom-voice-agent: session input is %d Hz mono; fixture is %d Hz / %d ch (set audio_rate)",
				s.inRate, it.SampleRate, it.Channels)
		}
		if len(it.Payload)%2 != 0 {
			return fmt.Errorf("zoom-voice-agent: PCM16 payload must have an even byte length")
		}
		s.lastInput.Store(time.Now().UnixNano())
		return s.send(ctx, wire.Event{Type: wire.InputAudioAppend, Audio: base64.StdEncoding.EncodeToString(it.Payload)})
	case *stream.ToolResult:
		out := it.Result
		if it.Error != "" {
			out = map[string]any{"error": it.Error}
		}
		b, err := json.Marshal(out)
		if err != nil {
			return fmt.Errorf("zoom-voice-agent: tool result: %w", err)
		}
		if err := s.send(ctx, wire.Event{Type: wire.ConversationCreate, EventID: "rteval_tool_" + it.ID,
			Item: &wire.Item{Type: "function_call_output", CallID: it.ID, Output: string(b)}}); err != nil {
			return err
		}
		// Only one response may be active: ask for the next one now if the
		// service is idle, else when the current one is done.
		s.mu.Lock()
		idle := s.responseID == ""
		s.wantReply = !idle
		s.mu.Unlock()
		if idle {
			return s.send(ctx, wire.Event{Type: wire.ResponseCreate, EventID: "rteval_reply_" + it.ID})
		}
		return nil
	case *stream.Control:
		switch it.Op {
		case stream.ControlClose:
			return s.Close()
		case stream.ControlStart, stream.ControlCommit:
			return nil // server turn detection; no commit event
		case stream.ControlCancel:
			s.cancel(ctx)
			return nil
		}
		return fmt.Errorf("%w: control %s", ErrUnsupported, it.Op)
	}
	return fmt.Errorf("%w: item %s", ErrUnsupported, item.Kind())
}

func (s *Session) send(ctx context.Context, e wire.Event) error {
	return s.conn.Send(ctx, websocket.Frame{Type: websocket.Text, Data: wire.Encode(e)})
}

// cancel stops the active response and truncates its item to the audio
// received so far (the client has no playback; received is what it heard).
// It reports the cancelled response, or "" if none was active.
func (s *Session) cancel(ctx context.Context) string {
	s.mu.Lock()
	resp, item, n := s.responseID, s.itemID, s.itemBytes
	s.mu.Unlock()
	if resp == "" {
		return ""
	}
	s.cancelAt.Store(time.Now().UnixNano())
	_ = s.send(ctx, wire.Event{Type: wire.ResponseCancel, EventID: "rteval_cancel", ResponseID: resp})
	if item != "" {
		zero, ms := 0, int(s.outFormat.Duration(n).Milliseconds())
		_ = s.send(ctx, wire.Event{Type: wire.ItemTruncate, EventID: "rteval_truncate", ItemID: item, ContentIndex: &zero, AudioEndMs: &ms})
	}
	return resp
}

// Close implements session.Session. The protocol has no close event.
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
	base := func() []timeline.Option {
		return []timeline.Option{timeline.WithSession(s.id), timeline.WithAdapter("raw_event_id", ev.EventID)}
	}
	switch ev.Type {
	case wire.OutputAudioDelta:
		pcm, err := base64.StdEncoding.DecodeString(ev.Delta)
		if err != nil {
			s.recordError("bad_audio", err.Error(), false, meta())
			return
		}
		s.mu.Lock()
		drop := s.dropping
		if !drop {
			if ev.ItemID != "" && ev.ItemID != s.itemID {
				s.itemID, s.itemBytes = ev.ItemID, 0
			}
			s.itemBytes += len(pcm)
		}
		s.mu.Unlock()
		if drop {
			return // the client cancelled this response: never played
		}
		s.emit(&stream.Audio{
			Codec: stream.CodecPCM16, SampleRate: s.outFormat.SampleRate, Channels: 1,
			Payload: pcm, Duration: s.outFormat.Duration(len(pcm)),
		})
	case wire.OutputAudioDone:
		s.emit(&stream.Control{Meta: stream.Meta{Adapter: meta()}, Op: stream.ControlEndOfAudio})
	case wire.SpeechStarted:
		opts := base()
		if ev.AudioStartMs != nil {
			opts = append(opts, timeline.WithAdapter("audio_start_ms", *ev.AudioStartMs))
		}
		if s.clientCancel {
			if resp := s.cancel(s.readCtx); resp != "" {
				opts = append(opts, timeline.WithAdapter("client_cancel", resp))
				// Audio still in flight for it is not played.
				s.mu.Lock()
				s.dropping = true
				s.mu.Unlock()
			}
			// The client stops its own playback. The service finishes
			// sending long before the audio has played, so this matters
			// even when no response is active any more.
			s.emit(&stream.Control{Meta: stream.Meta{Adapter: meta()}, Op: stream.ControlFlush})
		}
		s.rec.Event(timeline.VADSpeechStarted, opts...)
	case wire.SpeechStopped:
		// One event for both: the service's speech end is its turn end.
		s.rec.Event(timeline.VADSpeechEnded, base()...)
		s.rec.Event(timeline.VADEOT, base()...)
	case wire.InputTranscript:
		s.rec.Event(timeline.ASRFinal, append(base(), timeline.WithAttr("text", ev.Transcript))...)
		s.emit(&stream.Transcript{Meta: stream.Meta{Adapter: meta()}, Text: ev.Transcript, Final: true})
	case wire.ResponseCreated:
		id := ev.ResponseID
		if ev.Response != nil && ev.Response.ID != "" {
			id = ev.Response.ID
		}
		if id == "" {
			id = "response"
		}
		s.mu.Lock()
		s.responseID = id
		s.dropping = false
		s.mu.Unlock()
		s.rec.Event(timeline.AgentResponseStarted, append(base(), timeline.WithAdapter("response_id", id))...)
	case wire.OutputItemAdded:
		if ev.Item != nil && ev.Item.ID != "" {
			s.mu.Lock()
			s.itemID, s.itemBytes = ev.Item.ID, 0
			s.mu.Unlock()
		}
	case wire.OutputTranscriptDelta:
		s.rec.Event(timeline.AgentText, append(base(), timeline.WithAttr("text", ev.Delta), timeline.WithAttr("final", false))...)
		s.emit(&stream.Text{Meta: stream.Meta{Adapter: meta()}, Role: stream.RoleAgent, Text: ev.Delta})
	case wire.FunctionCallDone:
		args := map[string]any{}
		if ev.Arguments != "" {
			if err := json.Unmarshal([]byte(ev.Arguments), &args); err != nil {
				s.recordError("bad_arguments", err.Error(), false, meta())
			}
		}
		name := ev.Name
		if n, ok := s.toolNames[name]; ok {
			name = n
		}
		s.rec.Event(timeline.ToolRequested, append(base(), timeline.WithAttr("name", name),
			timeline.WithAttr("id", ev.CallID), timeline.WithAttr("arguments", args))...)
		s.emit(&stream.ToolCall{Meta: stream.Meta{Adapter: meta()}, ID: ev.CallID, Name: name, Arguments: args})
	case wire.ResponseDone:
		status := ""
		if ev.Response != nil {
			status = ev.Response.Status
		}
		s.mu.Lock()
		id := s.responseID
		s.responseID, s.itemID, s.itemBytes = "", "", 0
		reply := s.wantReply
		s.wantReply = false
		s.mu.Unlock()
		// Audio is over whatever the status; output_audio.done may not come
		// for a cancelled response.
		s.emit(&stream.Control{Meta: stream.Meta{Adapter: meta()}, Op: stream.ControlEndOfAudio})
		opts := append(base(), timeline.WithAdapter("response_id", id), timeline.WithAttr("status", status))
		switch status {
		case wire.StatusCancelled:
			s.rec.Event(timeline.AgentResponseCancelled, opts...)
		case wire.StatusFailed:
			s.recordError("response_failed", "response "+id+" failed", false, meta())
			s.rec.Event(timeline.AgentResponseCompleted, opts...)
		default:
			s.rec.Event(timeline.AgentResponseCompleted, opts...)
		}
		if reply {
			_ = s.send(s.readCtx, wire.Event{Type: wire.ResponseCreate, EventID: "rteval_reply"})
		}
	case wire.Error:
		if s.redundantCancel(ev.Error) {
			// The service cancels on barge-in itself, often just before
			// our cancel arrives (2026-11-03). Harmless; kept as a sample.
			s.rec.Sample("redundant_cancel", 1, append(base(), timeline.WithAdapter("message", ev.Error.Message))...)
			return
		}
		fatal := ev.Error != nil && ev.Error.Type == "server_error"
		code := "error"
		if ev.Error != nil && ev.Error.Code != "" {
			code = ev.Error.Code
		}
		s.recordError(code, describe(ev.Error), fatal, meta())
	case wire.SessionCreated, wire.SessionUpdated:
		// Acknowledgements.
	default:
		if wire.Acks[ev.Type] {
			return
		}
		s.rec.Event(timeline.Error, timeline.WithSession(s.id), timeline.WithAttr("code", "unknown_event"),
			timeline.WithAdapter("raw_event_type", ev.Type), timeline.WithAdapter("raw_event_id", ev.EventID))
	}
}

// redundantCancel reports whether e is the service rejecting our own
// response.cancel because the response had already ended.
func (s *Session) redundantCancel(e *wire.ErrorBody) bool {
	at := s.cancelAt.Load()
	return e != nil && e.Type == "invalid_request_error" && strings.Contains(e.Message, "No active response") &&
		at != 0 && time.Since(time.Unix(0, at)) < 2*time.Second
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
