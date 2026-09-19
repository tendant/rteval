// Package asrhttp is a generic batch speech-to-text adapter over HTTP for
// the common request shape: multipart/form-data with a `file` part (WAV)
// and optional text fields, JSON response carrying the transcript. It
// covers OpenAI-style /audio/transcriptions endpoints and most self-hosted
// recognisers.
//
// Target configuration:
//
//	local-asr:
//	  adapter: generic-asr-http
//	  endpoint: http://localhost:8080/transcribe
//	  config:
//	    api_key: ${ASR_API_KEY}     # optional; Authorization: Bearer
//	    model: whisper-1            # optional; sent as a form field
//	    file_field: file            # default
//	    text_field: text            # JSON key holding the transcript
//	    form.<name>: <value>        # any extra form fields
//
// Session semantics: audio items are buffered; a commit control (or Close)
// sends the request. The adapter records an `asr` span and `asr.final`.
package asrhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	stdhttp "net/http"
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
const Name = "generic-asr-http"

// Adapter implements session.Adapter.
type Adapter struct {
	// Client overrides the HTTP client (tests).
	Client *http.Client
}

// Name implements session.Adapter.
func (Adapter) Name() string { return Name }

// Capabilities implements session.Adapter.
func (Adapter) Capabilities() capability.Set {
	return capability.NewSet(capability.AudioInput, capability.TextOutput, capability.ASRBatch, capability.TransportHTTP)
}

// Open implements session.Adapter. No connection is made until commit.
func (a Adapter) Open(_ context.Context, cfg target.Config, rec *timeline.Recorder) (session.Session, error) {
	if cfg.Endpoint == "" {
		return nil, fmt.Errorf("%s: endpoint is required", Name)
	}
	c := a.Client
	if c == nil {
		c = &http.Client{}
	}
	s := &Session{
		id: fmt.Sprintf("asr-%d", time.Now().UnixNano()), cfg: cfg, rec: rec, client: c,
		fileField: "file", textField: "text", fields: map[string]string{},
		out: make(chan stream.Item, 16),
	}
	if v := cfg.Config["file_field"]; v != "" {
		s.fileField = v
	}
	if v := cfg.Config["text_field"]; v != "" {
		s.textField = v
	}
	if v := cfg.Config["model"]; v != "" {
		s.fields["model"] = v
	}
	for k, v := range cfg.Config {
		if name, ok := strings.CutPrefix(k, "form."); ok {
			s.fields[name] = v
		}
	}
	return s, nil
}

// Session implements session.Session for one request/response exchange.
type Session struct {
	id        string
	cfg       target.Config
	rec       *timeline.Recorder
	client    *http.Client
	fileField string
	textField string
	fields    map[string]string
	out       chan stream.Item

	mu        sync.Mutex
	format    *media.Format
	buf       bytes.Buffer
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
	case *stream.Audio:
		if it.Codec != stream.CodecPCM16 {
			return fmt.Errorf("%s: unsupported codec %q", Name, it.Codec)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		f := media.Format{SampleRate: it.SampleRate, Channels: it.Channels}
		if s.format == nil {
			s.format = &f
		} else if *s.format != f {
			return fmt.Errorf("%s: audio format changed mid-utterance", Name)
		}
		s.buf.Write(it.Payload)
		return nil
	case *stream.Control:
		switch it.Op {
		case stream.ControlCommit:
			return s.transcribe(ctx)
		case stream.ControlClose:
			return s.Close()
		case stream.ControlStart, stream.ControlCancel:
			return nil
		}
		return fmt.Errorf("%s: unsupported control %q", Name, it.Op)
	}
	return fmt.Errorf("%s: unsupported item %q", Name, item.Kind())
}

// transcribe sends the buffered audio and emits the transcript.
func (s *Session) transcribe(ctx context.Context) error {
	s.mu.Lock()
	if s.format == nil || s.buf.Len() == 0 {
		s.mu.Unlock()
		return fmt.Errorf("%s: commit with no audio buffered", Name)
	}
	var wav bytes.Buffer
	if err := media.WriteWAV(&wav, *s.format, s.buf.Bytes()); err != nil {
		s.mu.Unlock()
		return err
	}
	s.buf.Reset()
	s.format = nil
	s.requests++
	n := s.requests
	s.mu.Unlock()

	body, ct, err := http.Multipart(s.fileField, "audio.wav", wav.Bytes(), s.fields)
	if err != nil {
		return err
	}
	header := stdhttp.Header{}
	if key := s.cfg.Config["api_key"]; key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
	start := time.Now()
	resp, err := s.client.Do(ctx, http.Request{Method: "POST", URL: s.cfg.Endpoint, Header: header, ContentType: ct, Body: body})
	end := time.Now()
	s.rec.Span("asr", start, end, timeline.WithSession(s.id), timeline.WithSpan(fmt.Sprintf("asr-%d", n), ""),
		timeline.WithAttr("status", resp.Status), timeline.WithAttr("request_bytes", len(body)))
	if err != nil {
		s.rec.Event(timeline.Error, timeline.WithSession(s.id), timeline.WithAttr("code", "request"),
			timeline.WithAttr("message", err.Error()))
		// For a batch target the request is the whole interaction, so a
		// failed request is fatal to the session. It is still a FAIL for the
		// oracles rather than a harness ERROR.
		s.emit(&stream.Error{Code: "request", Message: err.Error(), Fatal: true})
		return nil
	}
	text, err := extractText(resp.Body, s.textField)
	if err != nil {
		s.rec.Event(timeline.Error, timeline.WithSession(s.id), timeline.WithAttr("code", "bad_response"),
			timeline.WithAttr("message", err.Error()))
		s.emit(&stream.Error{Code: "bad_response", Message: err.Error(), Fatal: true})
		return nil
	}
	s.rec.EventAt(end, timeline.ASRFinal, timeline.WithSession(s.id), timeline.WithAttr("text", text),
		timeline.WithAdapter("status", resp.Status))
	s.emit(&stream.Transcript{Text: text, Final: true})
	return nil
}

// extractText reads a top-level (or dotted-path) string field from JSON.
func extractText(body []byte, path string) (string, error) {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return "", fmt.Errorf("response is not JSON: %w", err)
	}
	cur := v
	for _, key := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return "", fmt.Errorf("response has no %q field", path)
		}
		cur, ok = m[key]
		if !ok {
			return "", fmt.Errorf("response has no %q field", path)
		}
	}
	text, ok := cur.(string)
	if !ok {
		return "", fmt.Errorf("response field %q is not a string", path)
	}
	return text, nil
}

// Close implements session.Session. Buffered, uncommitted audio is
// discarded: an explicit commit step is required.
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
