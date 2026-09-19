package target

import "testing"

func TestParse(t *testing.T) {
	doc := []byte(`
targets:
  staging:
    adapter: canonical
    transport: websocket
    endpoint: ${STAGING_ENDPOINT}
    config:
      model: ${MODEL}
  local:
    adapter: canonical
    paid: true
    endpoint: ${UNSET_VAR:-ws://localhost:9000}/?x=${MODEL:-fallback}
`)
	env := map[string]string{"STAGING_ENDPOINT": "wss://x.example", "MODEL": "m1"}
	f, err := Parse(doc, func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.Get("staging")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "staging" || s.Endpoint != "wss://x.example" || s.Config["model"] != "m1" {
		t.Errorf("%+v", s)
	}
	if l, _ := f.Get("local"); l.Endpoint != "ws://localhost:9000/?x=m1" || !l.Paid {
		t.Errorf("default expansion / paid: %+v", l)
	}
	if s.Paid {
		t.Error("paid should default to false")
	}
	if got := f.Names(); len(got) != 2 || got[0] != "local" {
		t.Errorf("names %v", got)
	}
	if _, err := f.Get("nope"); err == nil {
		t.Error("expected unknown target error")
	}
}

func TestParseErrors(t *testing.T) {
	if _, err := Parse([]byte("targets: {}"), nil); err == nil {
		t.Error("empty targets should fail")
	}
	if _, err := Parse([]byte("targets:\n  a:\n    endpoint: x\n"), nil); err == nil {
		t.Error("missing adapter should fail")
	}
}
