// Package load runs many virtual users concurrently against one target
// (design §22-§25, §28). Each virtual user loops: pick a scenario from the
// profile's mix, run it through the functional runner as one session,
// think, repeat, until the profile's window closes. The load runner
// optimises for aggregate metrics and sampling, not per-session detail:
// artifacts are kept only for failed sessions unless asked otherwise.
//
// The generator validates itself (§25): if audio pacing lag across
// sessions exceeds the profile's threshold, the whole run is INVALID,
// because a saturated generator makes the target look slow.
package load

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tendant/rteval/core/loadprofile"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/report"
	"github.com/tendant/rteval/runner/functional"
)

// Outcome of a load run.
const (
	OutcomeValid   = "VALID"   // generator healthy; see per-scenario outcomes
	OutcomeInvalid = "INVALID" // generator saturated; results are not trustworthy
)

// Options tunes the load runner.
type Options struct {
	// RunsDir is where the load run directory is created (default "runs").
	RunsDir string
	// Runner options applied to every session (RunsDir is overridden).
	Session functional.Options
	// Progress receives a line every ProgressEvery (default 5s); nil discards.
	Progress      func(line string)
	ProgressEvery time.Duration
	// Grace bounds how long to wait for in-flight sessions after the
	// window closes (default 60s).
	Grace time.Duration
}

// Point is one row of the run's time series: connected sessions and the
// simultaneous-state model of design §24, derived from each session's
// client-observed events.
type Point struct {
	T             float64 `json:"t_s"`
	Active        int     `json:"active_sessions"`
	UserSpeaking  int     `json:"user_speaking"`
	AgentSpeaking int     `json:"agent_speaking"`
	Overlap       int     `json:"overlap"` // both speaking: barge-in in progress
	Idle          int     `json:"idle"`    // connected, nobody speaking
	Started       int     `json:"started"`
	Completed     int     `json:"completed"`
	Failed        int     `json:"failed"`
}

// states tracks per-session speaking state from timeline events.
type states struct {
	mu   sync.Mutex
	user map[string]bool
	agnt map[string]bool
}

func newStates() *states { return &states{user: map[string]bool{}, agnt: map[string]bool{}} }

func (s *states) observe(runID string, r timeline.Record) {
	if r.Kind != timeline.KindEvent {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Name {
	case timeline.UserAudioStarted:
		s.user[runID] = true
	case timeline.UserAudioEnded:
		s.user[runID] = false
	case timeline.AgentAudioStarted:
		s.agnt[runID] = true
	case timeline.AgentAudioStopped:
		s.agnt[runID] = false
	case timeline.SessionClosed:
		delete(s.user, runID)
		delete(s.agnt, runID)
	}
}

// counts returns (user speaking, agent speaking, both).
func (s *states) counts() (user, agent, both int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, u := range s.user {
		a := s.agnt[id]
		if u {
			user++
		}
		if u && a {
			both++
		}
	}
	for _, a := range s.agnt {
		if a {
			agent++
		}
	}
	return
}

// Summary is the machine-readable outcome, written as load.json.
type Summary struct {
	Profile     *loadprofile.Profile   `json:"profile"`
	Target      target.Config          `json:"target"`
	Started     time.Time              `json:"started"`
	Finished    time.Time              `json:"finished"`
	Outcome     string                 `json:"outcome"`
	Reason      string                 `json:"reason,omitempty"`
	Sessions    int                    `json:"sessions"`
	Outcomes    map[result.Outcome]int `json:"outcomes"`
	Aggregates  []report.Aggregate     `json:"aggregates"`
	Generator   Generator              `json:"generator"`
	FailureRate float64                `json:"session_failure_rate"`
	RunDir      string                 `json:"run_dir"`
}

// Generator is the load generator's own health (design §25).
type Generator struct {
	// SchedulerLagP95Ms is the worst per-session p95 pacing lag.
	SchedulerLagP95Ms float64 `json:"scheduler_lag_p95_ms"`
	SchedulerLagMaxMs float64 `json:"scheduler_lag_max_ms"`
	ThresholdMs       float64 `json:"threshold_ms"`
	PeakActive        int     `json:"peak_active_sessions"`
	// PeakOverlap is the most sessions in which user and agent spoke at
	// once (design §24): simultaneous barge-ins are the hard case.
	PeakOverlap int `json:"peak_overlap_sessions"`
}

// Runner executes load profiles.
type Runner struct {
	Functional *functional.Runner
	Opts       Options
}

// Run executes the profile against tgt until its window closes and
// in-flight sessions finish.
func (r *Runner) Run(ctx context.Context, p *loadprofile.Profile, tgt target.Config) (*Summary, error) {
	opts := r.Opts
	if opts.RunsDir == "" {
		opts.RunsDir = "runs"
	}
	if opts.ProgressEvery <= 0 {
		opts.ProgressEvery = 5 * time.Second
	}
	if opts.Grace <= 0 {
		opts.Grace = 60 * time.Second
	}
	entries, err := p.Resolve()
	if err != nil {
		return nil, err
	}
	// Synthesise spoken text once, before any virtual user starts.
	for _, e := range entries {
		if err := opts.Session.Speaker.Prepare(ctx, e.Scenario); err != nil {
			return nil, err
		}
	}

	start := time.Now()
	dir := filepath.Join(opts.RunsDir, "load-"+start.UTC().Format("20060102T150405Z")+"-"+p.Name)
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o755); err != nil {
		return nil, err
	}
	st := newStates()
	sessionRunner := *r.Functional
	sessionRunner.Opts = opts.Session
	sessionRunner.Opts.RunsDir = filepath.Join(dir, "sessions")
	sessionRunner.Opts.Logf = nil
	sessionRunner.Opts.Sink = st.observe

	var (
		mu        sync.Mutex
		results   []result.ScenarioResult
		active    atomic.Int32
		started   atomic.Int32
		completed atomic.Int32
		failed    atomic.Int32
		peak      int32
		series    []Point
		picker    = loadprofile.NewPicker(entries, p.Seed)
		pickMu    sync.Mutex
	)
	window := p.RampUp.D() + p.Duration.D()
	windowCtx, stopWindow := context.WithTimeout(ctx, window)
	defer stopWindow()

	tsFile, _ := os.Create(filepath.Join(dir, "timeseries.jsonl"))
	defer tsFile.Close()
	var peakOverlap int
	sample := func() Point {
		u, a, both := st.counts()
		act := int(active.Load())
		idle := act - u - a + both
		if idle < 0 {
			idle = 0
		}
		pt := Point{T: time.Since(start).Seconds(), Active: act, UserSpeaking: u, AgentSpeaking: a, Overlap: both, Idle: idle,
			Started: int(started.Load()), Completed: int(completed.Load()), Failed: int(failed.Load())}
		if both > peakOverlap {
			peakOverlap = both
		}
		mu.Lock()
		series = append(series, pt)
		if tsFile != nil {
			b, _ := json.Marshal(pt)
			tsFile.Write(append(b, '\n'))
		}
		mu.Unlock()
		return pt
	}

	// Progress and time series.
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		last := time.Time{}
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				pt := sample()
				if opts.Progress != nil && time.Since(last) >= opts.ProgressEvery {
					last = time.Now()
					opts.Progress(fmt.Sprintf("t=%3.0fs active=%-3d user=%-3d agent=%-3d overlap=%-3d idle=%-3d done=%-4d failed=%d",
						pt.T, pt.Active, pt.UserSpeaking, pt.AgentSpeaking, pt.Overlap, pt.Idle, pt.Completed, pt.Failed))
				}
			}
		}
	}()

	// Virtual users, started evenly across the ramp.
	var wg sync.WaitGroup
	for i := 0; i < p.Users; i++ {
		delay := time.Duration(0)
		if p.Users > 1 && p.RampUp > 0 {
			delay = time.Duration(int64(p.RampUp.D()) * int64(i) / int64(p.Users))
		}
		wg.Add(1)
		go func(delay time.Duration) {
			defer wg.Done()
			select {
			case <-time.After(delay):
			case <-windowCtx.Done():
				return
			}
			for windowCtx.Err() == nil {
				pickMu.Lock()
				sc := picker.Pick()
				pickMu.Unlock()

				n := active.Add(1)
				for {
					old := atomic.LoadInt32(&peak)
					if n <= old || atomic.CompareAndSwapInt32(&peak, old, n) {
						break
					}
				}
				started.Add(1)
				// Sessions run to completion on the parent ctx: closing the
				// window stops new sessions, it does not cut running ones.
				res, _ := sessionRunner.Run(ctx, sc, tgt)
				active.Add(-1)
				completed.Add(1)
				if res.Outcome == result.FAIL || res.Outcome == result.ERROR {
					failed.Add(1)
				}
				keep := p.Artifacts == "all" || (p.Artifacts == "failed" && (res.Outcome == result.FAIL || res.Outcome == result.ERROR))
				if !keep && res.RunDir != "" {
					os.RemoveAll(res.RunDir)
					res.RunDir = ""
				}
				mu.Lock()
				results = append(results, res)
				mu.Unlock()

				if p.ThinkTime > 0 {
					select {
					case <-time.After(p.ThinkTime.D()):
					case <-windowCtx.Done():
					}
				}
			}
		}(delay)
	}

	// Wait for the window, then for in-flight sessions within the grace.
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-ctx.Done():
	}
	<-windowCtx.Done()
	select {
	case <-finished:
	case <-time.After(opts.Grace):
	}
	close(done)
	sample()

	mu.Lock()
	rs := append([]result.ScenarioResult(nil), results...)
	mu.Unlock()

	sum := &Summary{Profile: p, Target: tgt, Started: start, Finished: time.Now(), Sessions: len(rs),
		Outcomes: map[result.Outcome]int{}, Aggregates: report.Build(rs), RunDir: dir,
		Generator: Generator{ThresholdMs: p.MaxSchedulerLagMs, PeakActive: int(atomic.LoadInt32(&peak)), PeakOverlap: peakOverlap}}
	for _, res := range rs {
		sum.Outcomes[res.Outcome]++
		if lag, ok := res.Metrics["scheduler_lag_ms"]; ok && lag.Count > 0 {
			if lag.P95 > sum.Generator.SchedulerLagP95Ms {
				sum.Generator.SchedulerLagP95Ms = lag.P95
			}
			if lag.Max > sum.Generator.SchedulerLagMaxMs {
				sum.Generator.SchedulerLagMaxMs = lag.Max
			}
		}
	}
	if len(rs) > 0 {
		sum.FailureRate = float64(sum.Outcomes[result.FAIL]+sum.Outcomes[result.ERROR]) / float64(len(rs))
	}
	sum.Outcome = OutcomeValid
	if sum.Generator.SchedulerLagP95Ms > p.MaxSchedulerLagMs {
		sum.Outcome = OutcomeInvalid
		sum.Reason = fmt.Sprintf("generator scheduler lag p95 %.1fms exceeds %.0fms: the load generator, not the target, was saturated",
			sum.Generator.SchedulerLagP95Ms, p.MaxSchedulerLagMs)
	}
	if len(rs) == 0 {
		sum.Outcome = OutcomeInvalid
		sum.Reason = "no sessions completed within the window"
	}
	b, _ := json.MarshalIndent(sum, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "load.json"), b, 0o644); err != nil {
		return sum, err
	}
	return sum, nil
}

// ExitCode maps a load summary to the CLI exit code: INVALID is an ERROR
// (infrastructure), otherwise the worst scenario outcome decides.
func ExitCode(s *Summary) int {
	if s.Outcome == OutcomeInvalid {
		return result.ExitError
	}
	return report.ExitCode(s.Aggregates)
}
