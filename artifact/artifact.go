// Package artifact writes the portable run directory (design §30):
//
//	runs/<id>/
//	├── run.json        execution identity: scenario, target, t0, versions
//	├── timeline.jsonl  canonical observations, streamed as they happen
//	├── result.json     scenario + oracle outcomes
//	├── metrics.json    named latency summaries
//	└── media/          input fixtures and captured output audio
package artifact

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
)

// Files inside a run directory.
const (
	RunFile      = "run.json"
	TimelineFile = "timeline.jsonl"
	ResultFile   = "result.json"
	MetricsFile  = "metrics.json"
	StateFile    = "state.json" // final external state, when the target exposes one
	MediaDir     = "media"
)

// Run is the execution identity recorded in run.json.
type Run struct {
	ID        string             `json:"id"`
	Scenario  *scenario.Scenario `json:"scenario"`
	Target    target.Config      `json:"target"`
	T0        time.Time          `json:"t0"`
	Finished  time.Time          `json:"finished,omitempty"`
	Versions  map[string]string  `json:"versions,omitempty"`
	Outcome   result.Outcome     `json:"outcome,omitempty"`
	SessionID string             `json:"session_id,omitempty"`
}

// Dir is an open run directory.
type Dir struct {
	Path string
	Run  Run

	tl *os.File
	tw *timeline.Writer
}

// NewID returns a time-sortable, unique run id.
func NewID(t time.Time) string {
	var b [3]byte
	rand.Read(b[:])
	return t.UTC().Format("20060102T150405.000Z") + "-" + hex.EncodeToString(b[:])
}

// Create makes runs/<id>/ under base and opens the timeline sink.
func Create(base string, run Run) (*Dir, error) {
	if run.ID == "" {
		run.ID = NewID(run.T0)
	}
	run.Target = Redact(run.Target)
	path := filepath.Join(base, run.ID)
	if err := os.MkdirAll(filepath.Join(path, MediaDir), 0o755); err != nil {
		return nil, err
	}
	d := &Dir{Path: path, Run: run}
	if err := d.WriteRun(); err != nil {
		return nil, err
	}
	f, err := os.Create(filepath.Join(path, TimelineFile))
	if err != nil {
		return nil, err
	}
	d.tl = f
	d.tw = timeline.NewWriter(f)
	return d, nil
}

// TimelineSink returns the sink to attach to the run's Recorder.
func (d *Dir) TimelineSink() timeline.Sink { return d.tw.Sink() }

// MediaPath returns the path for a media file.
func (d *Dir) MediaPath(name string) string { return filepath.Join(d.Path, MediaDir, name) }

// WriteRun rewrites run.json.
func (d *Dir) WriteRun() error { return writeJSON(filepath.Join(d.Path, RunFile), d.Run) }

// WriteResult writes result.json.
func (d *Dir) WriteResult(r result.ScenarioResult) error {
	return writeJSON(filepath.Join(d.Path, ResultFile), r)
}

// WriteMetrics writes metrics.json.
func (d *Dir) WriteMetrics(m any) error { return writeJSON(filepath.Join(d.Path, MetricsFile), m) }

// Close finalises the timeline file and run.json.
func (d *Dir) Close(outcome result.Outcome) error {
	var first error
	if d.tl != nil {
		if err := d.tw.Err(); err != nil {
			first = err
		}
		if err := d.tl.Close(); err != nil && first == nil {
			first = err
		}
		d.tl = nil
	}
	d.Run.Outcome = outcome
	d.Run.Finished = time.Now()
	if err := d.WriteRun(); err != nil && first == nil {
		first = err
	}
	return first
}

// Open loads an existing run directory for replay.
func Open(path string) (*Dir, []timeline.Record, error) {
	var run Run
	if err := readJSON(filepath.Join(path, RunFile), &run); err != nil {
		return nil, nil, fmt.Errorf("artifact: %w", err)
	}
	f, err := os.Open(filepath.Join(path, TimelineFile))
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	recs, err := timeline.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	return &Dir{Path: path, Run: run}, recs, nil
}

// Redact blanks target config values whose keys look like credentials so
// artifacts stay portable (design §30 "sanitize").
func Redact(c target.Config) target.Config {
	if c.Config == nil {
		return c
	}
	out := c
	out.Config = make(map[string]string, len(c.Config))
	for k, v := range c.Config {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "key") || strings.Contains(lk, "token") || strings.Contains(lk, "secret") || strings.Contains(lk, "password") {
			v = "<redacted>"
		}
		out.Config[k] = v
	}
	return out
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
