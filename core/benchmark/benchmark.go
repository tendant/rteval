// Package benchmark defines a benchmark: a fixed, hashable definition of
// which scenarios run how often, in what order and with which measurement
// settings, so a latency measurement can be repeated later and compared
// across targets (design §36.1). A scenario says what one session does; a
// benchmark says how to measure it fairly.
package benchmark

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/tendant/rteval/core/scenario"
)

// Version is the only supported benchmark schema version.
const Version = "v1"

// DefaultMinEffect is MinEffect when the benchmark sets none.
const DefaultMinEffect = scenario.Duration(20 * time.Millisecond)

// Order values.
const (
	// Interleaved runs every target once per (repeat, scenario) round,
	// shuffled with the seed, so drift during the run hits all targets.
	Interleaved = "interleaved"
	// Sequential runs all of one target, then the next (as matrix does).
	Sequential = "sequential"
)

// Benchmark is a parsed benchmark file.
type Benchmark struct {
	Version string `yaml:"version" json:"version"`
	Name    string `yaml:"name" json:"name"`
	// Scenarios lists scenario files or directories (non-recursive),
	// relative to the benchmark file.
	Scenarios []string `yaml:"scenarios" json:"scenarios"`
	// Repeat is the measured sessions per scenario per target (>= 1).
	Repeat int `yaml:"repeat" json:"repeat"`
	// Warmup is the sessions per target run first and discarded, so DNS,
	// TLS and a cold service do not land in the figures (default 0).
	Warmup int `yaml:"warmup,omitempty" json:"warmup,omitempty"`
	// Order is interleaved (default) or sequential.
	Order string `yaml:"order,omitempty" json:"order,omitempty"`
	// Seed makes the interleaving and the bootstrap intervals
	// repeatable (default 1).
	Seed int64 `yaml:"seed,omitempty" json:"seed,omitempty"`
	// MinEffect is the smallest median difference reported as a real
	// difference (default 20ms): below it two targets are "not
	// distinguishable" however tight the intervals, because a few
	// milliseconds are neither perceptible nor stable across runs.
	MinEffect scenario.Duration `yaml:"min_effect,omitempty" json:"min_effect,omitempty"`
	// Measure pins measurement settings for every target, overriding the
	// target's own config, so the same thing is measured everywhere.
	Measure Measure `yaml:"measure,omitempty" json:"measure,omitempty"`

	Path string `yaml:"-" json:"path,omitempty"`
}

// Measure is what decides when an event is recorded, as opposed to what
// the target does. Unset fields leave the target's value (or the runner
// default) in place; the report shows the effective value per target.
type Measure struct {
	// OutputVAD is the RMS level below which agent audio counts as
	// silence (target config key output_vad_threshold).
	OutputVAD *float64 `yaml:"output_vad,omitempty" json:"output_vad,omitempty"`
	// SilenceGap is the agent audio inactivity that ends agent audio
	// (target config key silence_gap).
	SilenceGap scenario.Duration `yaml:"silence_gap,omitempty" json:"silence_gap,omitempty"`
	// Playback times agent audio by arrival ("arrival") or by when a
	// client would play it ("realtime") (target config key playback).
	Playback string `yaml:"playback,omitempty" json:"playback,omitempty"`
}

// Overrides returns the target config keys the measure settings pin.
func (m Measure) Overrides() map[string]string {
	out := map[string]string{}
	if m.OutputVAD != nil {
		out["output_vad_threshold"] = strconv.FormatFloat(*m.OutputVAD, 'g', -1, 64)
	}
	if m.SilenceGap > 0 {
		out["silence_gap"] = m.SilenceGap.D().String()
	}
	if m.Playback != "" {
		out["playback"] = m.Playback
	}
	return out
}

// MeasureKeys are the target config keys that change what is measured.
var MeasureKeys = []string{"output_vad_threshold", "silence_gap", "playback"}

// Load reads and validates a benchmark file.
func Load(path string) (*Benchmark, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	bm, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	bm.Path = path
	return bm, nil
}

// Parse parses and validates a benchmark document.
func Parse(b []byte) (*Benchmark, error) {
	var bm Benchmark
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&bm); err != nil {
		return nil, err
	}
	if err := bm.Validate(); err != nil {
		return nil, err
	}
	return &bm, nil
}

// Validate checks structural rules and fills defaults.
func (b *Benchmark) Validate() error {
	if b.Version != Version {
		return fmt.Errorf("unsupported benchmark version %q (want %s)", b.Version, Version)
	}
	if b.Name == "" {
		return fmt.Errorf("name is required")
	}
	if len(b.Scenarios) == 0 {
		return fmt.Errorf("scenarios is required")
	}
	if b.Repeat < 1 {
		return fmt.Errorf("repeat must be >= 1")
	}
	if b.Warmup < 0 {
		return fmt.Errorf("warmup must not be negative")
	}
	switch b.Order {
	case "":
		b.Order = Interleaved
	case Interleaved, Sequential:
	default:
		return fmt.Errorf("order must be %s or %s", Interleaved, Sequential)
	}
	if b.Seed == 0 {
		b.Seed = 1
	}
	if b.MinEffect < 0 {
		return fmt.Errorf("min_effect must not be negative")
	}
	if b.MinEffect == 0 {
		b.MinEffect = DefaultMinEffect
	}
	if v := b.Measure.OutputVAD; v != nil && (*v < 0 || *v >= 1) {
		return fmt.Errorf("measure.output_vad must be in [0, 1)")
	}
	if b.Measure.SilenceGap < 0 {
		return fmt.Errorf("measure.silence_gap must not be negative")
	}
	if p := b.Measure.Playback; p != "" && p != "arrival" && p != "realtime" {
		return fmt.Errorf("measure.playback must be arrival or realtime, got %q", p)
	}
	return nil
}

// Resolve loads the scenarios in file order (directories sorted). A
// scenario name may appear once.
func (b *Benchmark) Resolve() ([]*scenario.Scenario, error) {
	base := filepath.Dir(b.Path)
	var out []*scenario.Scenario
	seen := map[string]string{}
	for _, ref := range b.Scenarios {
		path := ref
		if !filepath.IsAbs(path) {
			path = filepath.Join(base, ref)
		}
		st, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		files := []string{path}
		if st.IsDir() {
			files, _ = filepath.Glob(filepath.Join(path, "*.yaml"))
			sort.Strings(files)
		}
		for _, f := range files {
			sc, err := scenario.Load(f)
			if err != nil {
				return nil, err
			}
			if prev, dup := seen[sc.Name]; dup {
				return nil, fmt.Errorf("scenario %q appears twice (%s, %s)", sc.Name, prev, f)
			}
			seen[sc.Name] = f
			out = append(out, sc)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no scenarios found")
	}
	return out, nil
}

// Identity is the content hash of everything that defines a benchmark:
// the benchmark file, each scenario file and each fixture they send.
// Paths are not hashed, so moving the repository keeps the identity; any
// edit to a file changes it.
type Identity struct {
	Name      string            `json:"name"`
	SHA256    string            `json:"sha256"`
	File      string            `json:"file"`
	Scenarios map[string]string `json:"scenarios"` // name -> sha256 of the file
	Fixtures  map[string]string `json:"fixtures"`  // path relative to the benchmark -> sha256
}

// Short is the first 12 hex digits of the identity hash.
func (id Identity) Short() string {
	if len(id.SHA256) < 12 {
		return id.SHA256
	}
	return id.SHA256[:12]
}

// IdentityOf hashes the benchmark and its resolved scenarios.
func IdentityOf(b *Benchmark, scs []*scenario.Scenario) (Identity, error) {
	id := Identity{Name: b.Name, File: b.Path, Scenarios: map[string]string{}, Fixtures: map[string]string{}}
	h := sha256.New()
	self, err := fileSHA(b.Path)
	if err != nil {
		return id, err
	}
	fmt.Fprintf(h, "benchmark %s\n", self)
	base := filepath.Dir(b.Path)
	for _, sc := range scs {
		s, err := fileSHA(sc.Path)
		if err != nil {
			return id, err
		}
		id.Scenarios[sc.Name] = s
		fmt.Fprintf(h, "scenario %s %s\n", sc.Name, s)
		for _, f := range Fixtures(sc) {
			fs, err := fileSHA(f)
			if err != nil {
				return id, fmt.Errorf("scenario %s: %w", sc.Name, err)
			}
			rel, err := filepath.Rel(base, f)
			if err != nil {
				rel = f
			}
			id.Fixtures[filepath.ToSlash(rel)] = fs
			fmt.Fprintf(h, "fixture %s\n", fs)
		}
	}
	id.SHA256 = hex.EncodeToString(h.Sum(nil))
	return id, nil
}

// Fixtures lists the media a scenario sends (send_audio files and
// simulated-user audio, synthesised speech once it has been spoken), with their .txt references where present, in
// step order.
func Fixtures(sc *scenario.Scenario) []string {
	dir := filepath.Dir(sc.Path)
	var out []string
	seen := map[string]bool{}
	add := func(rel string) {
		if rel == "" {
			return
		}
		p := rel
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, rel)
		}
		for _, f := range []string{p, p[:len(p)-len(filepath.Ext(p))] + ".txt"} {
			if seen[f] {
				continue
			}
			if _, err := os.Stat(f); err == nil || f == p {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	for _, st := range sc.Steps {
		if st.SendAudio != nil {
			add(st.SendAudio.File)
			add(st.SendAudio.Spoken)
		}
	}
	if sc.User != nil {
		for _, r := range sc.User.Replies {
			if r.Say != nil {
				add(r.Say.Audio)
				add(r.Say.Spoken)
			}
		}
	}
	return out
}

func fileSHA(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:]), nil
}
