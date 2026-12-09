package speech

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/media"
)

// toneVoice "speaks" a 300 ms tone between 100 ms of silence each side.
type toneVoice struct {
	rate  int
	calls int
}

func (v *toneVoice) ID() string { return "tone" }

func (v *toneVoice) Synthesize(_ context.Context, text string) (media.Format, []byte, error) {
	v.calls++
	f := media.Format{SampleRate: v.rate, Channels: 1}
	pad := media.Silence(f, 100*time.Millisecond)
	pcm := append(append(append([]byte(nil), pad...), media.Tone(f, 300, 0.5, 300*time.Millisecond)...), pad...)
	return f, pcm, nil
}

func newSpeaker(t *testing.T, v Voice) *Speaker {
	t.Helper()
	return &Speaker{Dir: t.TempDir(), Default: "tone", Open: func(name string) (Voice, error) { return v, nil }}
}

func TestSpeakCachesTrimmedAudioWithItsText(t *testing.T) {
	v := &toneVoice{rate: 16000}
	s := newSpeaker(t, v)
	p1, err := s.Speak(context.Background(), "", "Hello there.")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.Speak(context.Background(), "", "Hello there.")
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 || v.calls != 1 {
		t.Errorf("second Speak: %s vs %s, %d syntheses; want the cached file", p1, p2, v.calls)
	}
	if p3, _ := s.Speak(context.Background(), "", "Something else."); p3 == p1 {
		t.Error("different texts share a file")
	}
	f, pcm, err := media.ReadWAVFile(p1)
	if err != nil {
		t.Fatal(err)
	}
	// The tone's first and last samples sit at zero crossings, so trimming
	// may take a sample or two of the tone with the silence.
	if d := f.Duration(len(pcm)); d < 299*time.Millisecond || d > 300*time.Millisecond {
		t.Errorf("duration %s, want the 300 ms tone without its silence", d)
	}
	txt, err := os.ReadFile(strings.TrimSuffix(p1, ".wav") + ".txt")
	if err != nil || strings.TrimSpace(string(txt)) != "Hello there." {
		t.Errorf("reference text %q, %v", txt, err)
	}
}

func TestSpeakResamplesTo16k(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	p, err := newSpeaker(t, &toneVoice{rate: 22050}).Speak(context.Background(), "", "Hi.")
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := media.ReadWAVFile(p)
	if err != nil || f != media.Default {
		t.Errorf("format %+v, %v; want %+v", f, err, media.Default)
	}
}

func TestPrepare(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.yaml")
	os.WriteFile(path, []byte(`
version: v1
name: say
steps:
  - send_audio: {say: "Book a table.", realtime: true}
  - send_audio: {file: plain.wav}
  - converse: {timeout: 10s}
user:
  replies:
    - id: yes
      when: {agent_says: [shall i]}
      say: Yes, please.
    - id: typed
      when: {agent_says: [anything else]}
      say: {text: No.}
    - id: other
      say: {text: Bye., speak: true}
      end: true
oracles: [no_error]
`), 0o644)
	sc, err := scenario.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !Needs(sc) {
		t.Fatal("Needs: false")
	}
	if err := (*Speaker)(nil).Prepare(context.Background(), sc); err == nil {
		t.Error("a scenario that says text ran without a voice")
	}
	opened := map[string]int{}
	s := &Speaker{Dir: t.TempDir(), Default: "tone", Open: func(name string) (Voice, error) {
		opened[name]++
		return &toneVoice{rate: 16000}, nil
	}}
	for range 2 {
		if err := s.Prepare(context.Background(), sc); err != nil {
			t.Fatal(err)
		}
	}
	if sc.Steps[0].SendAudio.Spoken == "" || sc.Steps[1].SendAudio.Spoken != "" {
		t.Errorf("send_audio spoken: %q, %q", sc.Steps[0].SendAudio.Spoken, sc.Steps[1].SendAudio.Spoken)
	}
	r := sc.User.Replies
	if r[0].Say.Spoken == "" || r[1].Say.Spoken != "" || r[2].Say.Spoken == "" {
		t.Errorf("replies spoken: %q, %q, %q", r[0].Say.Spoken, r[1].Say.Spoken, r[2].Say.Spoken)
	}
	if len(opened) != 1 || opened["tone"] != 1 {
		t.Errorf("voices opened %v, want the default once", opened)
	}
}

func TestTrim(t *testing.T) {
	pcm := []byte{0, 0, 10, 0, 0, 0x10, 0x00, 0xf0, 5, 0, 0, 0} // 0, 10, 4096, -4096, 5, 0
	got := Trim(pcm, -50)
	if string(got) != string(pcm[4:8]) {
		t.Errorf("Trim = %v, want %v", got, pcm[4:8])
	}
	if len(Trim(make([]byte, 8), -50)) != 0 {
		t.Error("silence not trimmed to nothing")
	}
}

func TestPiperVoiceURL(t *testing.T) {
	if _, err := (&Piper{Voice: "ljspeech", Dir: t.TempDir()}).model(context.Background()); err == nil || !strings.Contains(err.Error(), "en_US-ljspeech-high") {
		t.Errorf("bad voice name: %v", err)
	}
}
