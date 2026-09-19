package artifact

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
)

func TestCreateWriteOpen(t *testing.T) {
	base := t.TempDir()
	t0 := time.Now()
	sc := &scenario.Scenario{Version: "v1", Name: "x", Steps: []scenario.Step{{Kind: scenario.StepSleep}}}
	tgt := target.Config{Name: "mock", Adapter: "canonical", Endpoint: "ws://x", Config: map[string]string{"api_key": "s3cret", "model": "m"}}
	d, err := Create(base, Run{Scenario: sc, Target: tgt, T0: t0, Versions: map[string]string{"rteval": "test"}})
	if err != nil {
		t.Fatal(err)
	}
	if d.Run.Target.Config["api_key"] != "<redacted>" || d.Run.Target.Config["model"] != "m" {
		t.Errorf("redaction: %v", d.Run.Target.Config)
	}

	rec := timeline.NewRecorder(t0)
	rec.AddSink(d.TimelineSink())
	rec.Event(timeline.SessionCreated)
	rec.Event(timeline.SessionClosed, timeline.WithSession("s1"))

	if err := d.WriteResult(result.ScenarioResult{Scenario: "x", Outcome: result.PASS}); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(result.PASS); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{RunFile, TimelineFile, ResultFile} {
		if _, err := os.Stat(filepath.Join(d.Path, f)); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}

	d2, recs, err := Open(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	if d2.Run.Outcome != result.PASS || d2.Run.Scenario.Name != "x" || len(recs) != 2 || recs[1].SessionID != "s1" {
		t.Errorf("reopen: %+v recs=%d", d2.Run, len(recs))
	}
	if _, _, err := Open(filepath.Join(base, "nope")); err == nil {
		t.Error("expected error")
	}
}

func TestNewIDSortable(t *testing.T) {
	a := NewID(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	b := NewID(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if !(a < b) || len(a) != len(b) {
		t.Errorf("%s %s", a, b)
	}
}
