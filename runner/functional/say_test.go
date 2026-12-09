package functional

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tendant/rteval/adapter/canonical"
	"github.com/tendant/rteval/artifact"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/speech"
)

// toneVoice stands in for Piper: the mock's VAD hears energy, not words.
type toneVoice struct{}

func (toneVoice) ID() string { return "tone" }
func (toneVoice) Synthesize(context.Context, string) (media.Format, []byte, error) {
	return media.Default, media.Tone(media.Default, 300, 0.5, 400*time.Millisecond), nil
}

const sayScenario = `
version: v1
name: say
requires:
  all: [audio.input, audio.output, agent.realtime]
user:
  replies:
    - id: bye
      say: Thanks. That is all.
      end: true
steps:
  - send_audio: {say: "What is the weather like?", realtime: true}
  - converse: {max_turns: 2, quiet: 500ms, timeout: 10s}
  - wait_quiet: {duration: 500ms, timeout: 10s}
oracles:
  - count: {event: user.audio.started, eq: 2}
  - count: {event: user.reply, eq: 1, attrs: {id: bye}}
  - no_error
`

func TestSaySpeaksTextBeforeTheSession(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "say.yaml")
	if err := os.WriteFile(path, []byte(sayScenario), 0o644); err != nil {
		t.Fatal(err)
	}
	tgt := target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: mock(t, fastMock())}

	// Without a voice the scenario cannot run: an ERROR, not a FAIL.
	sc, err := scenario.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if res, _ := newRunner(t, dir).Run(context.Background(), sc, tgt); res.Outcome != result.ERROR {
		t.Errorf("no voice: %s, want ERROR", res.Outcome)
	}

	r := newRunner(t, dir)
	r.Opts.Speaker = &speech.Speaker{Dir: filepath.Join(dir, "speech"), Default: "tone",
		Open: func(string) (speech.Voice, error) { return toneVoice{}, nil }}
	res, err := r.Run(context.Background(), sc, tgt)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != result.PASS {
		t.Fatalf("outcome %s: %s\n%+v", res.Outcome, res.Reason, res.Oracles)
	}
	_, recs, err := artifact.Open(res.RunDir)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, e := range timeline.Events(recs, timeline.UserAudioStarted) {
		s, _ := e.Attributes["text"].(string)
		said = append(said, s)
	}
	if len(said) != 2 || said[0] != "What is the weather like?" || said[1] != "Thanks. That is all." {
		t.Errorf("user said %q; the spoken text should be on the timeline", said)
	}
}
