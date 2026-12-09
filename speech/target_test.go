package speech

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tendant/rteval/adapter/asrhttp"
	"github.com/tendant/rteval/adapter/ttshttp"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/testtarget"
)

func TestTargetVoice(t *testing.T) {
	srv := httptest.NewServer(testtarget.TTSServer{})
	t.Cleanup(srv.Close)
	tgt := target.Config{Name: "mock-tts", Adapter: ttshttp.Name, Transport: "http", Endpoint: srv.URL,
		Config: map[string]string{"api_key": "secret"}}
	v, err := NewTargetVoice(ttshttp.Adapter{}, tgt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(v.ID(), "secret") {
		t.Errorf("ID %q leaks the key", v.ID())
	}
	f, pcm, err := v.Synthesize(context.Background(), "Hello there.")
	if err != nil {
		t.Fatal(err)
	}
	if f.Channels != 1 || len(pcm) == 0 {
		t.Errorf("format %+v, %d bytes", f, len(pcm))
	}

	// A target that cannot speak is refused up front.
	if _, err := NewTargetVoice(asrhttp.Adapter{}, target.Config{Name: "asr", Adapter: asrhttp.Name}); err == nil {
		t.Error("a recogniser was accepted as a voice")
	}
}
