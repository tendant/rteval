// Package canonical is the adapter for the reference protocol in
// adapter/canonical/wire, as spoken by the in-repo mock target. It is the
// thinnest possible adapter and serves as the template for real ones:
// translate items to frames and back, and record target-reported events.
package canonical

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/tendant/rteval/adapter/canonical/wire"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/transport/websocket"
)

// Name is the adapter identifier used in targets files.
const Name = "canonical"

// Adapter implements session.Adapter.
type Adapter struct{}

// Name implements session.Adapter.
func (Adapter) Name() string { return Name }

// Capabilities implements session.Adapter.
func (Adapter) Capabilities() capability.Set {
	return capability.NewSet(
		capability.AudioInput, capability.AudioOutput,
		capability.TextInput,
		capability.AgentRealtime, capability.AgentInterruption, capability.AgentTools,
		capability.ObserveVAD, capability.ObserveResponse, capability.ObserveAgentText,
		capability.TransportWebSocket,
	)
}

// Open implements session.Adapter. Supported cfg.Config keys:
// sample_rate (default 16000).
func (Adapter) Open(ctx context.Context, cfg target.Config, rec *timeline.Recorder) (session.Session, error) {
	if cfg.Endpoint == "" {
		return nil, fmt.Errorf("canonical: endpoint is required")
	}
	format, err := FormatFrom(cfg)
	if err != nil {
		return nil, fmt.Errorf("canonical: %w", err)
	}
	conn, err := websocket.Dial(ctx, cfg.Endpoint, nil)
	if err != nil {
		return nil, err
	}
	s, err := Start(ctx, WebSocketLink(conn), rec, StartOptions{Format: format, Tools: session.ToolsFromContext(ctx)})
	if err != nil {
		return nil, fmt.Errorf("canonical: %w", err)
	}
	return s, nil
}

// FormatFrom reads the audio format from a target's sample_rate key.
func FormatFrom(cfg target.Config) (media.Format, error) {
	format := media.Default
	if v := cfg.Config["sample_rate"]; v != "" {
		if _, err := fmt.Sscanf(v, "%d", &format.SampleRate); err != nil {
			return format, fmt.Errorf("sample_rate: %w", err)
		}
	}
	return format, nil
}

// StartOptions configure the session.start handshake.
type StartOptions struct {
	Format media.Format
	Tools  []session.ToolDecl
	// Config is sent to the peer (external bridges need their settings).
	Config map[string]string
	// RequireProtocol makes a session.started without the protocol
	// version an error (external bridges must echo it).
	RequireProtocol bool
	// Declared, when set, must all be offered by the peer if its
	// session.started lists capabilities.
	Declared capability.Set
}

// Start performs the handshake over l and returns the session. The link
// is closed on failure.
func Start(ctx context.Context, l Link, rec *timeline.Recorder, o StartOptions) (*Session, error) {
	start := wire.Message{Type: wire.SessionStart, Protocol: wire.ProtocolVersion, Config: o.Config, Audio: &wire.AudioFormat{
		Codec: "pcm16", SampleRate: o.Format.SampleRate, Channels: o.Format.Channels,
	}}
	for _, t := range o.Tools {
		start.Tools = append(start.Tools, wire.Tool{Name: t.Name, Arguments: t.Arguments})
	}
	fail := func(err error) (*Session, error) {
		l.Close()
		return nil, err
	}
	if err := l.SendMessage(ctx, start); err != nil {
		return fail(err)
	}
	// Handshake: the first message must be session.started.
	m, err := l.Receive(ctx)
	if err != nil {
		return fail(fmt.Errorf("handshake: %w", err))
	}
	if m.Type == wire.Error && m.Message != "" {
		return fail(fmt.Errorf("handshake: the peer refused the session: %s", m.Message))
	}
	if m.Type != wire.SessionStarted {
		return fail(fmt.Errorf("handshake: expected %s, got %q", wire.SessionStarted, m.Type))
	}
	switch {
	case m.Protocol == 0 && o.RequireProtocol:
		return fail(fmt.Errorf("handshake: session.started must echo \"protocol\": %d", wire.ProtocolVersion))
	case m.Protocol != 0 && m.Protocol != wire.ProtocolVersion:
		return fail(fmt.Errorf("handshake: peer speaks protocol %d, rteval speaks %d", m.Protocol, wire.ProtocolVersion))
	}
	if len(m.Capabilities) > 0 && o.Declared != nil {
		offered := capability.Set{}
		for _, c := range m.Capabilities {
			offered[capability.Capability(c)] = struct{}{}
		}
		var missing []string
		for _, c := range o.Declared.Sorted() {
			if !offered.Has(c) {
				missing = append(missing, string(c))
			}
		}
		if len(missing) > 0 {
			return fail(fmt.Errorf("handshake: the targets file declares %v, which the peer does not offer", missing))
		}
	}
	format := o.Format
	if m.Audio != nil {
		format = media.Format{SampleRate: m.Audio.SampleRate, Channels: m.Audio.Channels}
	}
	s := &Session{id: m.SessionID, link: l, rec: rec, format: format, out: make(chan stream.Item, 256), Offered: m.Capabilities}
	s.readCtx, s.readCancel = context.WithCancel(context.Background())
	s.readDone = make(chan struct{})
	go s.readLoop()
	return s, nil
}

// Session implements session.Session over one link.
type Session struct {
	// Offered is what the peer listed in session.started, if anything.
	Offered []string

	id     string
	link   Link
	rec    *timeline.Recorder
	format media.Format
	out    chan stream.Item

	readCtx    context.Context
	readCancel context.CancelFunc
	readDone   chan struct{}
	closeOnce  sync.Once
}

// ID implements session.Session.
func (s *Session) ID() string { return s.id }

// Format is the negotiated audio format.
func (s *Session) Format() media.Format { return s.format }

// Receive implements session.Session.
func (s *Session) Receive() <-chan stream.Item { return s.out }

// Send implements session.Session.
func (s *Session) Send(ctx context.Context, item stream.Item) error {
	switch it := item.(type) {
	case *stream.Audio:
		if it.Codec != stream.CodecPCM16 {
			return fmt.Errorf("canonical: unsupported codec %q", it.Codec)
		}
		return s.link.SendAudio(ctx, it.Payload)
	case *stream.Text:
		return s.SendMessage(ctx, wire.Message{Type: wire.InputText, Text: it.Text})
	case *stream.ToolResult:
		return s.SendMessage(ctx, wire.Message{Type: wire.ToolResult, CallID: it.ID, Name: it.Name, Result: it.Result, ErrorText: it.Error})
	case *stream.Control:
		switch it.Op {
		case stream.ControlCommit:
			return s.SendMessage(ctx, wire.Message{Type: wire.InputCommit})
		case stream.ControlCancel:
			return s.SendMessage(ctx, wire.Message{Type: wire.ResponseCancel})
		case stream.ControlClose:
			return s.Close()
		case stream.ControlStart:
			return nil // implicit in Open
		}
		return fmt.Errorf("canonical: unsupported control %q", it.Op)
	}
	return fmt.Errorf("canonical: unsupported item %q", item.Kind())
}

// SendMessage sends a raw protocol message (conformance checks use it to
// send messages the canonical model has no item for).
func (s *Session) SendMessage(ctx context.Context, m wire.Message) error {
	return s.link.SendMessage(ctx, m)
}

// Close implements session.Session. It is idempotent.
func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.SendMessage(ctx, wire.Message{Type: wire.SessionClose})
		s.readCancel()
		err = s.link.Close()
		<-s.readDone
	})
	return err
}

func (s *Session) readLoop() {
	defer close(s.readDone)
	defer close(s.out)
	for {
		m, err := s.link.Receive(s.readCtx)
		if err != nil {
			var bad *BadMessageError
			if errors.As(err, &bad) {
				s.rec.Event(timeline.Error, timeline.WithSession(s.id),
					timeline.WithAttr("code", "bad_message"), timeline.WithAttr("message", err.Error()))
				continue
			}
			if s.readCtx.Err() == nil && !s.link.IsClosed(err) && !errors.Is(err, context.Canceled) {
				s.emit(&stream.Error{Code: "transport", Message: err.Error(), Fatal: true})
				s.rec.Event(timeline.Error, timeline.WithSession(s.id),
					timeline.WithAttr("code", "transport"), timeline.WithAttr("message", err.Error()))
			}
			return
		}
		if m.Type == wire.Audio {
			s.emit(&stream.Audio{
				Codec: stream.CodecPCM16, SampleRate: s.format.SampleRate, Channels: s.format.Channels,
				Payload: m.Data, Duration: s.format.Duration(len(m.Data)),
			})
			continue
		}
		s.handle(m)
	}
}

func (s *Session) handle(m wire.Message) {
	switch m.Type {
	case wire.Event:
		if !timeline.KnownEvents[m.Name] {
			// A target event we do not model: keep it as diagnostics only.
			s.rec.Event(timeline.Error, timeline.WithSession(s.id),
				timeline.WithAttr("code", "unknown_event"), timeline.WithAdapter("raw_event_type", m.Name))
			return
		}
		opts := []timeline.Option{timeline.WithSession(s.id), timeline.WithAdapter("raw_event_id", m.ID)}
		for k, v := range m.Attributes {
			opts = append(opts, timeline.WithAttr(k, v))
		}
		s.rec.Event(m.Name, opts...)
		if m.Name == timeline.ASRFinal {
			text, _ := m.Attributes["text"].(string)
			s.emit(&stream.Transcript{Text: text, Final: true})
		}
	case wire.Transcript:
		s.emit(&stream.Transcript{Text: m.Text, Final: m.Final})
	case wire.AgentText:
		s.rec.Event(timeline.AgentText, timeline.WithSession(s.id), timeline.WithAttr("text", m.Text), timeline.WithAttr("final", m.Final))
		s.emit(&stream.Text{Role: stream.RoleAgent, Text: m.Text, Final: m.Final})
	case wire.AudioEnd:
		s.emit(&stream.Control{Op: stream.ControlEndOfAudio})
	case wire.ToolCall:
		s.rec.Event(timeline.ToolRequested, timeline.WithSession(s.id), timeline.WithAttr("name", m.Name),
			timeline.WithAttr("id", m.CallID), timeline.WithAttr("arguments", m.Arguments))
		s.emit(&stream.ToolCall{ID: m.CallID, Name: m.Name, Arguments: m.Arguments})
	case wire.Error:
		s.rec.Event(timeline.Error, timeline.WithSession(s.id),
			timeline.WithAttr("code", m.Code), timeline.WithAttr("message", m.Message), timeline.WithAttr("fatal", m.Fatal))
		s.emit(&stream.Error{Code: m.Code, Message: m.Message, Fatal: m.Fatal})
	}
}

// emit delivers an item without blocking the read loop forever: a consumer
// that has stopped reading gets the session's items dropped once the buffer
// is full, which is recorded as an error rather than silently deadlocking.
func (s *Session) emit(it stream.Item) {
	select {
	case s.out <- it:
	case <-s.readCtx.Done():
	case <-time.After(5 * time.Second):
		s.rec.Event(timeline.Error, timeline.WithSession(s.id),
			timeline.WithAttr("code", "consumer_stalled"), timeline.WithAttr("item", string(it.Kind())))
	}
}
