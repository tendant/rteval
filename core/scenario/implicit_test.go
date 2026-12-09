package scenario

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tendant/rteval/core/capability"
)

func TestEntities(t *testing.T) {
	got := Entities("Transfer $1,520.35 to account 493817 by 2026-09-25 at 16:00, ref 7. Done.")
	want := []string{"$1,520.35", "493817", "2026-09-25", "16:00", "7"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	if len(Entities("no numbers here")) != 0 {
		t.Error("expected none")
	}
}

func TestFromFixture(t *testing.T) {
	dir := t.TempDir()
	wav := filepath.Join(dir, "order.wav")
	os.WriteFile(wav, []byte("RIFF"), 0o644)
	os.WriteFile(filepath.Join(dir, "order.txt"), []byte("Transfer $1,520.35 to account 493817.\n"), 0o644)
	txt := filepath.Join(dir, "prompt.txt")
	os.WriteFile(txt, []byte("Tell me a story."), 0o644)

	asr := capability.NewSet(capability.AudioInput, capability.ASRBatch)
	agent := capability.NewSet(capability.AudioInput, capability.AudioOutput, capability.TextInput, capability.AgentRealtime)
	tts := capability.NewSet(capability.TextInput, capability.AudioOutput, capability.TTSBatch)
	tr := capability.NewSet(capability.TextInput, capability.TextOutput, capability.TranslationText)

	sc, err := FromFixture(wav, asr)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Name != "order" || sc.Path != wav || sc.Steps[0].SendAudio.File != "order.wav" || sc.Steps[1].Kind != StepCommit {
		t.Errorf("%+v", sc)
	}
	kinds := func(s *Scenario) []string {
		var k []string
		for _, o := range s.Oracles {
			k = append(k, o.Kind)
		}
		return k
	}
	if !reflect.DeepEqual(kinds(sc), []string{"transcript", "wer", "entities", "no_error"}) {
		t.Errorf("asr oracles %v", kinds(sc))
	}
	if ents := sc.Oracles[2].Params["expect"].([]string); len(ents) != 2 {
		t.Errorf("entities %v", ents)
	}

	sc, err = FromFixture(wav, agent)
	if err != nil || sc.Steps[0].SendAudio.Realtime != true || sc.Steps[2].Kind != StepWaitQuiet {
		t.Errorf("agent: %v %+v", err, sc)
	}
	if sc, err = FromFixture(txt, tts); err != nil || kinds(sc)[0] != "latency" || sc.Steps[0].SendText.Text != "Tell me a story." {
		t.Errorf("tts: %v %+v", err, sc)
	}
	if sc, err = FromFixture(txt, tr); err != nil || kinds(sc)[0] != "transcript" {
		t.Errorf("translation: %v %+v", err, sc)
	}
	if sc, err = FromFixture(txt, agent); err != nil || sc.Steps[1].WaitFor.Event != "agent.audio.started" {
		t.Errorf("agent by text: %v %+v", err, sc)
	}
	if _, err = FromFixture(wav, tts); err == nil {
		t.Error("audio into a TTS engine should be rejected")
	}
	if _, err = FromFixture(filepath.Join(dir, "x.mp3"), asr); err == nil {
		t.Error("unknown extension should be rejected")
	}
	if !IsFixture("a.WAV") || IsFixture("a.yaml") {
		t.Error("IsFixture")
	}
}

func TestFromFixtureSpeaksTextToListeningAgent(t *testing.T) {
	txt := filepath.Join(t.TempDir(), "prompt.txt")
	os.WriteFile(txt, []byte("Tell me a story.\n"), 0o644)
	listener := capability.NewSet(capability.AudioInput, capability.AudioOutput, capability.AgentRealtime)
	sc, err := FromFixture(txt, listener)
	if err != nil {
		t.Fatal(err)
	}
	if sa := sc.Steps[0].SendAudio; sa == nil || sa.Say != "Tell me a story." || !sa.Realtime {
		t.Errorf("first step %+v, want the text spoken", sc.Steps[0])
	}
}
