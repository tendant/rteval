// Package texthttp is a generic text-in, text-out adapter over HTTP: one
// JSON request per text item, a string somewhere in the JSON response. It
// covers translation services and LLM chat endpoints used as translators.
//
// Target configuration:
//
//	deepl-ish:
//	  adapter: generic-text-http
//	  endpoint: http://localhost:8080/translate
//	  config:
//	    api_key: ${KEY}                 # optional; Authorization: Bearer
//	    text_field: text                # request JSON field (simple shape)
//	    body.target_lang: de            # extra request fields (simple shape)
//	    response_path: translation      # dotted path to the output string
//	    role: translation               # translation (default) | text
//
//	openai-translate:
//	  adapter: generic-text-http
//	  endpoint: https://api.openai.com/v1/chat/completions
//	  config:
//	    api_key: ${OPENAI_API_KEY}
//	    body_template: '{"model":"gpt-4o-mini","messages":[{"role":"system","content":"Translate to German. Output only the translation."},{"role":"user","content":{{text}}}]}'
//	    response_path: choices.0.message.content
//
// With body_template, {{text}} is replaced by the JSON-encoded input text
// and text_field/body.* are ignored. The adapter records
// translation.started/completed (role translation) and emits a Translation
// item, or emits a Text item for role text.
package texthttp

import (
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
	"github.com/tendant/rteval/transport/http"
)

// Name is the adapter identifier used in targets files.
const Name = "generic-text-http"

// Adapter implements session.Adapter.
type Adapter struct {
	Client *http.Client
}

// Name implements session.Adapter.
func (Adapter) Name() string { return Name }

// Capabilities implements session.Adapter.
func (Adapter) Capabilities() capability.Set {
	return capability.NewSet(capability.TextInput, capability.TextOutput, capability.TranslationText, capability.TransportHTTP)
}

// Open implements session.Adapter.
func (a Adapter) Open(_ context.Context, cfg target.Config, rec *timeline.Recorder) (session.Session, error) {
	if cfg.Endpoint == "" {
		return nil, fmt.Errorf("%s: endpoint is required", Name)
	}
	c := a.Client
	if c == nil {
		c = &http.Client{}
	}
	s := &Session{
		id: fmt.Sprintf("text-%d", time.Now().UnixNano()), cfg: cfg, rec: rec, client: c,
		textField: "text", responsePath: "text", role: "translation",
		fields: map[string]string{}, out: make(chan stream.Item, 16),
	}
	if v := cfg.Config["text_field"]; v != "" {
		s.textField = v
	}
	if v := cfg.Config["response_path"]; v != "" {
		s.responsePath = v
	}
	if v := cfg.Config["role"]; v != "" {
		if v != "translation" && v != "text" {
			return nil, fmt.Errorf("%s: role must be translation or text", Name)
		}
		s.role = v
	}
	if tpl := cfg.Config["body_template"]; tpl != "" {
		if !strings.Contains(tpl, "{{text}}") {
			return nil, fmt.Errorf("%s: body_template must contain {{text}}", Name)
		}
		if !json.Valid([]byte(strings.ReplaceAll(tpl, "{{text}}", `""`))) {
			return nil, fmt.Errorf("%s: body_template is not valid JSON once {{text}} is filled", Name)
		}
		s.template = tpl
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
	id           string
	cfg          target.Config
	rec          *timeline.Recorder
	client       *http.Client
	textField    string
	responsePath string
	role         string
	template     string
	fields       map[string]string
	out          chan stream.Item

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
		return s.request(ctx, it.Text)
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

func (s *Session) body(text string) ([]byte, error) {
	if s.template != "" {
		enc, _ := json.Marshal(text)
		return []byte(strings.ReplaceAll(s.template, "{{text}}", string(enc))), nil
	}
	body := map[string]string{s.textField: text}
	for k, v := range s.fields {
		body[k] = v
	}
	return json.Marshal(body)
}

func (s *Session) request(ctx context.Context, text string) error {
	s.mu.Lock()
	s.requests++
	n := s.requests
	s.mu.Unlock()

	payload, err := s.body(text)
	if err != nil {
		return err
	}
	header := stdhttp.Header{}
	if key := s.cfg.Config["api_key"]; key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
	spanName, started, completed := "text", "", ""
	if s.role == "translation" {
		spanName, started, completed = "translation", timeline.TranslationStarted, timeline.TranslationCompleted
	}
	start := time.Now()
	if started != "" {
		s.rec.EventAt(start, started, timeline.WithSession(s.id), timeline.WithAttr("chars", len(text)))
	}
	resp, err := s.client.Do(ctx, http.Request{Method: "POST", URL: s.cfg.Endpoint, Header: header, ContentType: "application/json", Body: payload})
	end := time.Now()
	s.rec.Span(spanName, start, end, timeline.WithSession(s.id), timeline.WithSpan(fmt.Sprintf("%s-%d", spanName, n), ""),
		timeline.WithAttr("status", resp.Status))
	if err != nil {
		s.fail("request", err.Error())
		return nil
	}
	out, err := http.ExtractString(resp.Body, s.responsePath)
	if err != nil {
		s.fail("bad_response", err.Error())
		return nil
	}
	out = strings.TrimSpace(out)
	if completed != "" {
		s.rec.EventAt(end, completed, timeline.WithSession(s.id), timeline.WithAttr("text", out))
		s.emit(&stream.Translation{Text: out, Final: true})
	} else {
		s.emit(&stream.Text{Role: stream.RoleAgent, Text: out, Final: true})
	}
	return nil
}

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
