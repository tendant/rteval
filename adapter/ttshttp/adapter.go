// Package ttshttp is a generic batch text-to-speech adapter over HTTP for
// the common request shape: JSON body with the text (and model/voice),
// audio bytes back. It covers OpenAI-style /audio/speech endpoints and most
// self-hosted engines.
//
// Target configuration:
//
//	openai-tts:
//	  adapter: generic-tts-http
//	  endpoint: https://api.openai.com/v1/audio/speech
//	  config:
//	    api_key: ${OPENAI_API_KEY}   # optional; Authorization: Bearer
//	    model: gpt-4o-mini-tts       # optional; JSON field "model"
//	    voice: alloy                 # optional; JSON field "voice"
//	    text_field: input            # default
//	    response: wav                # wav (default) | pcm
//	    format_field: response_format  # JSON field carrying the format (default; "" to omit)
//	    sample_rate: "24000"         # for response: pcm
//	    body.<name>: <value>         # any extra JSON string fields
//
// Session semantics: each Text item is one synthesis request, sent
// synchronously. The adapter records tts.started, tts.first_audio,
// tts.completed and a `tts` span, then emits the audio as one item followed
// by an end-of-audio control.
package ttshttp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	stdhttp "net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/transport/http"
)

// Name is the adapter identifier used in targets files.
const Name = "generic-tts-http"

// Adapter implements session.Adapter.
type Adapter struct {
	Client *http.Client
}

// Name implements session.Adapter.
func (Adapter) Name() string { return Name }

// Capabilities implements session.Adapter.
func (Adapter) Capabilities() capability.Set {
	return capability.NewSet(capability.TextInput, capability.AudioOutput, capability.TTSBatch, capability.TransportHTTP)
}

// Open implements session.Adapter. No connection is made until text is sent.
func (a Adapter) Open(_ context.Context, cfg target.Config, rec *timeline.Recorder) (session.Session, error) {
	if cfg.Endpoint == "" {
		return nil, fmt.Errorf("%s: endpoint is required", Name)
	}
	c := a.Client
	if c == nil {
		c = &http.Client{}
	}
	s := &Session{
		id: fmt.Sprintf("tts-%d", time.Now().UnixNano()), cfg: cfg, rec: rec, client: c,
		textField: "input", formatField: "response_format", response: "wav",
		fields: map[string]string{}, out: make(chan stream.Item, 16),
	}
	if v := cfg.Config["text_field"]; v != "" {
		s.textField = v
	}
	if v, ok := cfg.Config["format_field"]; ok {
		s.formatField = v
	}
	if v := cfg.Config["response"]; v != "" {
		if v != "wav" && v != "pcm" {
			return nil, fmt.Errorf("%s: response must be wav or pcm", Name)
		}
		s.response = v
	}
	if s.response == "pcm" {
		rate, err := strconv.Atoi(cfg.Config["sample_rate"])
		if err != nil || rate <= 0 {
			return nil, fmt.Errorf("%s: response: pcm needs a numeric sample_rate", Name)
		}
		s.pcmFormat = media.Format{SampleRate: rate, Channels: 1}
	}
	for _, k := range []string{"model", "voice"} {
		if v := cfg.Config[k]; v != "" {
			s.fields[k] = v
		}
	}
	for k, v := range cfg.Config {
		if name, ok := strings.CutPrefix(k, "body."); ok {
			s.fields[name] = v
		}
	}
	return s, nil
}

// Session implements session.Session.
type Session struct {
	id          string
	cfg         target.Config
	rec         *timeline.Recorder
	client      *http.Client
	textField   string
	formatField string
	response    string
	pcmFormat   media.Format
	fields      map[string]string
	out         chan stream.Item

	mu        sync.Mutex
	requests  int
	closeOnce sync.Once
}

// ID implements session.Session.
func (s *Session) ID() string { return s.id }

// Receive implements session.Session.
func (s *Session) Receive() <-chan stream.Item { return s.out }

// Send implements session.Session.
func (s *Session) Send(ctx context.Context, item stream.Item) error {
	switch it := item.(type) {
	case *stream.Text:
		return s.synthesize(ctx, it.Text)
	case *stream.Control:
		switch it.Op {
		case stream.ControlClose:
			return s.Close()
		case stream.ControlStart, stream.ControlCommit, stream.ControlCancel:
			return nil
		}
		return fmt.Errorf("%s: unsupported control %q", Name, it.Op)
	}
	return fmt.Errorf("%s: unsupported item %q", Name, item.Kind())
}

func (s *Session) synthesize(ctx context.Context, text string) error {
	s.mu.Lock()
	s.requests++
	n := s.requests
	s.mu.Unlock()

	body := map[string]string{s.textField: text}
	for k, v := range s.fields {
		body[k] = v
	}
	if s.formatField != "" {
		body[s.formatField] = s.response
	}
	payload, _ := json.Marshal(body)
	header := stdhttp.Header{}
	if key := s.cfg.Config["api_key"]; key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
	span := timeline.WithSpan(fmt.Sprintf("tts-%d", n), "")
	start := time.Now()
	s.rec.EventAt(start, timeline.TTSStarted, timeline.WithSession(s.id), timeline.WithAttr("chars", len(text)))
	resp, err := s.client.Do(ctx, http.Request{Method: "POST", URL: s.cfg.Endpoint, Header: header, ContentType: "application/json", Body: payload})
	end := time.Now()
	s.rec.Span("tts", start, end, timeline.WithSession(s.id), span, timeline.WithAttr("status", resp.Status), timeline.WithAttr("response_bytes", len(resp.Body)))
	if err != nil {
		s.fail("request", err.Error())
		return nil
	}
	var format media.Format
	var pcm []byte
	if s.response == "pcm" {
		format, pcm = s.pcmFormat, resp.Body
	} else {
		format, pcm, err = media.ReadWAV(bytes.NewReader(resp.Body))
		if err != nil {
			s.fail("bad_audio", err.Error())
			return nil
		}
	}
	// A non-streaming endpoint delivers all audio at once: first audio and
	// completion coincide with the response, so time-to-first-audio is the
	// whole synthesis time. The real-time factor (synthesis time / audio
	// duration) is the more telling number for batch TTS.
	audioDur := format.Duration(len(pcm))
	rtf := 0.0
	if audioDur > 0 {
		rtf = float64(end.Sub(start)) / float64(audioDur)
	}
	s.rec.EventAt(end, timeline.TTSFirstAudio, timeline.WithSession(s.id))
	s.rec.EventAt(end, timeline.TTSCompleted, timeline.WithSession(s.id),
		timeline.WithAttr("duration_ms", audioDur.Milliseconds()), timeline.WithAttr("realtime_factor", rtf))
	s.emit(&stream.Audio{Codec: stream.CodecPCM16, SampleRate: format.SampleRate, Channels: format.Channels,
		Payload: pcm, Duration: format.Duration(len(pcm))})
	s.emit(&stream.Control{Op: stream.ControlEndOfAudio})
	return nil
}

// fail records a target failure; fatal because the request is the whole
// interaction for a batch target (FAIL for oracles, not a harness ERROR).
func (s *Session) fail(code, msg string) {
	s.rec.Event(timeline.Error, timeline.WithSession(s.id), timeline.WithAttr("code", code), timeline.WithAttr("message", msg))
	s.emit(&stream.Error{Code: code, Message: msg, Fatal: true})
}

// Close implements session.Session.
func (s *Session) Close() error {
	s.closeOnce.Do(func() { close(s.out) })
	return nil
}

func (s *Session) emit(it stream.Item) {
	select {
	case s.out <- it:
	case <-time.After(5 * time.Second):
		s.rec.Event(timeline.Error, timeline.WithSession(s.id), timeline.WithAttr("code", "consumer_stalled"))
	}
}
