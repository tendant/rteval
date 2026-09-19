package loadprofile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeScenarios(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "sc"), 0o755)
	for _, n := range []string{"a", "b", "c"} {
		os.WriteFile(filepath.Join(dir, "sc", n+".yaml"), []byte("version: v1\nname: "+n+"\nsteps:\n  - sleep: 1ms\n"), 0o644)
	}
	return dir
}

func TestParseResolvePick(t *testing.T) {
	dir := writeScenarios(t)
	doc := `
version: v1
name: peak
users: 10
ramp_up: 5s
duration: 30s
scenarios: [sc]
mix:
  a: 60%
  b: "40"
`
	os.WriteFile(filepath.Join(dir, "p.yaml"), []byte(doc), 0o644)
	p, err := Load(filepath.Join(dir, "p.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Users != 10 || p.RampUp.D() != 5*time.Second || p.Artifacts != "failed" || p.MaxSchedulerLagMs != 50 {
		t.Errorf("%+v", p)
	}
	entries, err := p.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Scenario.Name != "a" || entries[0].Weight != 0.6 || entries[1].Weight != 0.4 {
		t.Errorf("%+v", entries)
	}
	pk := NewPicker(entries, 1)
	counts := map[string]int{}
	for i := 0; i < 1000; i++ {
		counts[pk.Pick().Name]++
	}
	if counts["a"] < 550 || counts["a"] > 650 || counts["c"] != 0 {
		t.Errorf("%v", counts)
	}

	// No mix: every scenario equally.
	p2, _ := Parse([]byte("version: v1\nname: x\nusers: 1\nduration: 1s\nscenarios: [sc]\n"))
	p2.Path = filepath.Join(dir, "p.yaml")
	e2, _ := p2.Resolve()
	if len(e2) != 3 || e2[0].Weight < 0.33 {
		t.Errorf("%+v", e2)
	}
}

func TestErrors(t *testing.T) {
	for doc, want := range map[string]string{
		"version: v2\nname: x\nusers: 1\nduration: 1s\nscenarios: [a]\n":                  "unsupported",
		"version: v1\nname: x\nusers: 0\nduration: 1s\nscenarios: [a]\n":                  "users",
		"version: v1\nname: x\nusers: 1\nscenarios: [a]\n":                                "duration",
		"version: v1\nname: x\nusers: 1\nduration: 1s\n":                                  "scenarios",
		"version: v1\nname: x\nusers: 1\nduration: 1s\nscenarios: [a]\nartifacts: some\n": "artifacts",
		"version: v1\nname: x\nusers: 1\nduration: 1s\nscenarios: [a]\nmix: {a: lots}\n":  "invalid weight",
	} {
		if _, err := Parse([]byte(doc)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v want %q", doc, err, want)
		}
	}
	dir := writeScenarios(t)
	p, _ := Parse([]byte("version: v1\nname: x\nusers: 1\nduration: 1s\nscenarios: [sc]\nmix: {zzz: 1}\n"))
	p.Path = filepath.Join(dir, "p.yaml")
	if _, err := p.Resolve(); err == nil || !strings.Contains(err.Error(), "unknown scenario") {
		t.Errorf("got %v", err)
	}
}
