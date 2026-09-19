// Package loadprofile defines how many virtual users run which scenarios
// and when (design §23). A scenario says what one user does; a profile says
// how many users do it.
package loadprofile

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/tendant/rteval/core/scenario"
)

// Version is the only supported profile schema version.
const Version = "v1"

// Profile is a parsed load profile.
type Profile struct {
	Version string `yaml:"version" json:"version"`
	Name    string `yaml:"name" json:"name"`
	// Users is the target number of concurrent virtual users.
	Users int `yaml:"users" json:"users"`
	// RampUp is the time over which users start, evenly spaced.
	RampUp scenario.Duration `yaml:"ramp_up,omitempty" json:"ramp_up,omitempty"`
	// Duration is the steady-state time after ramp-up; no new sessions
	// start once ramp_up + duration has elapsed.
	Duration scenario.Duration `yaml:"duration" json:"duration"`
	// Scenarios lists scenario files or directories, relative to the
	// profile file, that the mix names refer to.
	Scenarios []string `yaml:"scenarios" json:"scenarios"`
	// Mix maps scenario names to relative weights; a trailing % is
	// allowed for readability ("60%" and "60" are the same weight). An
	// empty mix runs every listed scenario equally.
	Mix map[string]string `yaml:"mix,omitempty" json:"mix,omitempty"`
	// ThinkTime is the pause a virtual user takes between sessions.
	ThinkTime scenario.Duration `yaml:"think_time,omitempty" json:"think_time,omitempty"`
	// MaxSchedulerLagMs invalidates the run when the generator's own
	// audio pacing lag (p95 across sessions) exceeds it (design §25).
	// Default 50.
	MaxSchedulerLagMs float64 `yaml:"max_scheduler_lag_ms,omitempty" json:"max_scheduler_lag_ms,omitempty"`
	// Artifacts controls what is kept per session: failed (default), all,
	// none (design §29).
	Artifacts string `yaml:"artifacts,omitempty" json:"artifacts,omitempty"`
	// Seed makes the scenario mix deterministic (default 1).
	Seed int64 `yaml:"seed,omitempty" json:"seed,omitempty"`

	Path string `yaml:"-" json:"path,omitempty"`
}

// Load reads and validates a profile file.
func Load(path string) (*Profile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	p.Path = path
	return p, nil
}

// Parse parses and validates a profile document.
func Parse(b []byte) (*Profile, error) {
	var p Profile
	if err := yaml.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

// Validate checks structural rules.
func (p *Profile) Validate() error {
	if p.Version != Version {
		return fmt.Errorf("unsupported profile version %q (want %s)", p.Version, Version)
	}
	if p.Name == "" {
		return fmt.Errorf("name is required")
	}
	if p.Users < 1 {
		return fmt.Errorf("users must be >= 1")
	}
	if p.Duration <= 0 {
		return fmt.Errorf("duration is required")
	}
	if p.RampUp < 0 || p.ThinkTime < 0 {
		return fmt.Errorf("ramp_up and think_time must not be negative")
	}
	if len(p.Scenarios) == 0 {
		return fmt.Errorf("scenarios is required")
	}
	if p.MaxSchedulerLagMs == 0 {
		p.MaxSchedulerLagMs = 50
	}
	switch p.Artifacts {
	case "":
		p.Artifacts = "failed"
	case "failed", "all", "none":
	default:
		return fmt.Errorf("artifacts must be failed, all or none")
	}
	if p.Seed == 0 {
		p.Seed = 1
	}
	for name, w := range p.Mix {
		if _, err := parseWeight(w); err != nil {
			return fmt.Errorf("mix %s: %w", name, err)
		}
	}
	return nil
}

func parseWeight(s string) (float64, error) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "%")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("invalid weight %q", s)
	}
	return v, nil
}

// Entry is one scenario in the resolved mix.
type Entry struct {
	Scenario *scenario.Scenario
	Weight   float64 // normalised, sums to 1
}

// Resolve loads the scenarios and normalises the mix.
func (p *Profile) Resolve() ([]Entry, error) {
	base := filepath.Dir(p.Path)
	byName := map[string]*scenario.Scenario{}
	var order []string
	for _, ref := range p.Scenarios {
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
			if _, dup := byName[sc.Name]; !dup {
				order = append(order, sc.Name)
			}
			byName[sc.Name] = sc
		}
	}
	if len(byName) == 0 {
		return nil, fmt.Errorf("no scenarios found")
	}
	var entries []Entry
	if len(p.Mix) == 0 {
		for _, name := range order {
			entries = append(entries, Entry{Scenario: byName[name], Weight: 1})
		}
	} else {
		names := make([]string, 0, len(p.Mix))
		for n := range p.Mix {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, name := range names {
			sc, ok := byName[name]
			if !ok {
				return nil, fmt.Errorf("mix names unknown scenario %q (have %v)", name, order)
			}
			w, _ := parseWeight(p.Mix[name])
			if w > 0 {
				entries = append(entries, Entry{Scenario: sc, Weight: w})
			}
		}
	}
	var total float64
	for _, e := range entries {
		total += e.Weight
	}
	if total == 0 {
		return nil, fmt.Errorf("mix has no positive weights")
	}
	for i := range entries {
		entries[i].Weight /= total
	}
	return entries, nil
}

// Picker selects scenarios according to the mix, deterministically.
type Picker struct {
	entries []Entry
	rng     *rand.Rand
}

// NewPicker creates a picker over resolved entries.
func NewPicker(entries []Entry, seed int64) *Picker {
	return &Picker{entries: entries, rng: rand.New(rand.NewSource(seed))}
}

// Pick returns the next scenario.
func (p *Picker) Pick() *scenario.Scenario {
	r := p.rng.Float64()
	acc := 0.0
	for _, e := range p.entries {
		acc += e.Weight
		if r < acc {
			return e.Scenario
		}
	}
	return p.entries[len(p.entries)-1].Scenario
}
