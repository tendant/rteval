package benchmark

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tendant/rteval/core/scenario"
)

func setup(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sc"), 0o755)
	os.WriteFile(filepath.Join(dir, "a.wav"), []byte("RIFF-a"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644)
	os.WriteFile(filepath.Join(dir, "sc", "one.yaml"), []byte("version: v1\nname: one\nsteps:\n  - send_audio:\n      file: ../a.wav\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "sc", "two.yaml"), []byte("version: v1\nname: two\nsteps:\n  - sleep: 1ms\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.yaml"), []byte("version: v1\nname: lat\nscenarios: [sc]\nrepeat: 3\nmeasure:\n  output_vad: 0.01\n  silence_gap: 300ms\n"), 0o644)
	return dir
}

func TestLoadResolveIdentity(t *testing.T) {
	dir := setup(t)
	b, err := Load(filepath.Join(dir, "b.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if b.Order != Interleaved || b.Seed != 1 || b.Warmup != 0 {
		t.Errorf("defaults: %+v", b)
	}
	if o := b.Measure.Overrides(); o["output_vad_threshold"] != "0.01" || o["silence_gap"] != "300ms" {
		t.Errorf("overrides %v", o)
	}
	scs, err := b.Resolve()
	if err != nil || len(scs) != 2 || scs[0].Name != "one" {
		t.Fatalf("%v %v", scs, err)
	}
	id, err := IdentityOf(b, scs)
	if err != nil {
		t.Fatal(err)
	}
	if len(id.Fixtures) != 2 || id.Fixtures["a.wav"] == "" || id.Fixtures["a.txt"] == "" || len(id.Scenarios) != 2 {
		t.Errorf("%+v", id)
	}
	again, _ := IdentityOf(b, scs)
	if again.SHA256 != id.SHA256 {
		t.Error("identity not stable")
	}
	// Any change to a fixture changes the identity.
	os.WriteFile(filepath.Join(dir, "a.wav"), []byte("RIFF-b"), 0o644)
	if changed, _ := IdentityOf(b, scs); changed.SHA256 == id.SHA256 {
		t.Error("fixture edit kept the identity")
	}
}

func TestValidate(t *testing.T) {
	for doc, want := range map[string]string{
		"version: v1\nname: x\nscenarios: [s]\n":                                      "repeat",
		"version: v1\nname: x\nscenarios: [s]\nrepeat: 2\norder: random\n":            "order",
		"version: v1\nname: x\nscenarios: [s]\nrepeat: 2\nmeasure: {output_vad: 2}\n": "output_vad",
		"version: v1\nname: x\nscenarios: [s]\nrepeat: 2\nrepeats: 3\n":               "repeats",
		"version: v2\nname: x\n":                                                      "version",
	} {
		if _, err := Parse([]byte(doc)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", doc, err, want)
		}
	}
}

func TestDuplicateScenario(t *testing.T) {
	dir := setup(t)
	os.WriteFile(filepath.Join(dir, "d.yaml"), []byte("version: v1\nname: d\nscenarios: [sc, sc/one.yaml]\nrepeat: 1\n"), 0o644)
	b, err := Load(filepath.Join(dir, "d.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Resolve(); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("got %v", err)
	}
}

func TestFixturesIncludeSpokenAudio(t *testing.T) {
	dir := t.TempDir()
	spoken := filepath.Join(t.TempDir(), "abc.wav") // the speech cache: elsewhere, absolute
	os.WriteFile(spoken, []byte("RIFF"), 0o644)
	os.WriteFile(strings.TrimSuffix(spoken, ".wav")+".txt", []byte("Hi.\n"), 0o644)
	sc := &scenario.Scenario{Path: filepath.Join(dir, "s.yaml"), Steps: []scenario.Step{
		{Kind: scenario.StepSendAudio, SendAudio: &scenario.SendAudio{Say: "Hi.", Spoken: spoken}},
	}}
	got := Fixtures(sc)
	if len(got) != 2 || got[0] != spoken || got[1] != strings.TrimSuffix(spoken, ".wav")+".txt" {
		t.Errorf("Fixtures = %v, want the spoken audio and its text", got)
	}
}
