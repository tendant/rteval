package texthttp

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/testtarget"
)

func run(t *testing.T, endpoint string, cfg map[string]string, text string) (stream.Item, *timeline.Recorder) {
	t.Helper()
	rec := timeline.NewRecorder(time.Now())
	s, err := Adapter{}.Open(context.Background(), target.Config{Adapter: Name, Endpoint: endpoint, Config: cfg}, rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), &stream.Text{Text: text}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	var last stream.Item
	for it := range s.Receive() {
		last = it
	}
	return last, rec
}

func TestSimpleShape(t *testing.T) {
	srv := httptest.NewServer(testtarget.TranslateServer{})
	defer srv.Close()
	it, rec := run(t, srv.URL+"/translate", map[string]string{"response_path": "translation", "body.target_lang": "de"}, "Where is the train station?")
	tr, ok := it.(*stream.Translation)
	if !ok || tr.Text != "Wo ist der Bahnhof?" {
		t.Fatalf("%+v", it)
	}
	recs := rec.Records()
	if ev := timeline.Events(recs, timeline.TranslationCompleted); len(ev) != 1 || ev[0].Attributes["text"] != tr.Text {
		t.Errorf("%+v", ev)
	}
	if len(timeline.Events(recs, timeline.TranslationStarted)) != 1 {
		t.Error("missing translation.started")
	}
}

func TestChatTemplateAndTextRole(t *testing.T) {
	srv := httptest.NewServer(testtarget.TranslateServer{})
	defer srv.Close()
	cfg := map[string]string{
		"body_template": `{"model":"m","messages":[{"role":"system","content":"Translate to German."},{"role":"user","content":{{text}}}]}`,
		"response_path": "choices.0.message.content",
		"role":          "text",
	}
	it, rec := run(t, srv.URL+"/translate?shape=chat", cfg, `Where is the "train" station?`)
	txt, ok := it.(*stream.Text)
	if !ok || txt.Role != stream.RoleAgent || txt.Text != `[de] Where is the "train" station?` {
		t.Fatalf("%+v", it)
	}
	if len(timeline.Events(rec.Records(), timeline.TranslationCompleted)) != 0 {
		t.Error("role text must not record translation events")
	}
}

func TestErrors(t *testing.T) {
	srv := httptest.NewServer(testtarget.TranslateServer{})
	defer srv.Close()
	it, rec := run(t, srv.URL+"/translate?status=502", map[string]string{"response_path": "translation"}, "x")
	if e, ok := it.(*stream.Error); !ok || !e.Fatal || len(timeline.Events(rec.Records(), timeline.Error)) != 1 {
		t.Errorf("expected fatal error, got %+v", it)
	}
	it, _ = run(t, srv.URL+"/translate", map[string]string{"response_path": "nope"}, "x")
	if e, ok := it.(*stream.Error); !ok || e.Code != "bad_response" {
		t.Errorf("expected bad_response, got %+v", it)
	}
	rec = timeline.NewRecorder(time.Now())
	for _, cfg := range []target.Config{
		{},
		{Endpoint: "http://x", Config: map[string]string{"role": "audio"}},
		{Endpoint: "http://x", Config: map[string]string{"body_template": `{"a":1}`}},
		{Endpoint: "http://x", Config: map[string]string{"body_template": `{"a":{{text}}`}},
	} {
		if _, err := (Adapter{}).Open(context.Background(), cfg, rec); err == nil {
			t.Errorf("expected error for %+v", cfg)
		}
	}
}
