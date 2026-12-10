// Package functional executes one scenario against one target and produces
// a complete, replayable artifact (design §22). It optimises for
// determinism, exact assertions, and debuggability, not throughput.
package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tendant/rteval/artifact"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/fault"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/speech"
	"github.com/tendant/rteval/transport/http"
)

// Options tunes the runner.
type Options struct {
	// RunsDir is where artifacts are written (default "runs").
	RunsDir string
	// SilenceGap is the agent audio inactivity that yields agent.audio.stopped
	// (default 300ms, design §14.2). It is deliberately short: the event
	// means "audio stopped flowing", which is what barge-in latency needs.
	// Turn-level "the agent has finished" is the scenario's wait_quiet
	// step. The event's timestamp is the last audio frame regardless of
	// the gap. A target may override it with config key "silence_gap".
	SilenceGap time.Duration
	// OutputVADThreshold, when > 0, is the RMS level below which received
	// agent audio counts as silence for agent.audio.started/stopped. Needed
	// for full-duplex targets that stream silence continuously. A target
	// may override it with config key "output_vad_threshold".
	OutputVADThreshold float64
	// Frame is the default pacing frame for realtime audio (default 20ms).
	Frame time.Duration
	// Settle bounds how long the runner waits after the last step for agent
	// audio to go quiet before closing the session (default 2s).
	Settle time.Duration
	// TurnQuiet is the agent silence that ends a turn in a converse step
	// when the step sets no quiet (default 1s). How long an agent pauses
	// between sentences depends on the target, so a target may override
	// it with config key "turn_quiet".
	TurnQuiet time.Duration
	// Judge, when set, is given to oracles (judge oracles SKIP without it).
	Judge oracle.Judge
	// Versions is recorded in run.json (e.g. rteval version).
	Versions map[string]string
	// Sink, when set, receives every timeline record of every run as it is
	// appended, tagged with the run id. The load runner uses it to keep the
	// simultaneous-state model (design §24).
	Sink func(runID string, rec timeline.Record)
	// Logf receives progress output; nil discards.
	Logf func(format string, args ...any)
	// Speaker speaks the text scenarios say (send_audio say, spoken
	// replies); without one such scenarios are an ERROR.
	Speaker *speech.Speaker
}

func (o Options) withDefaults() Options {
	if o.RunsDir == "" {
		o.RunsDir = "runs"
	}
	if o.SilenceGap <= 0 {
		o.SilenceGap = 300 * time.Millisecond
	}
	if o.Frame <= 0 {
		o.Frame = 20 * time.Millisecond
	}
	if o.Settle <= 0 {
		o.Settle = 2 * time.Second
	}
	if o.TurnQuiet <= 0 {
		o.TurnQuiet = time.Second
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	return o
}

// Runner executes scenarios.
type Runner struct {
	Adapters *session.Registry
	Oracles  *oracle.Registry
	Opts     Options
}

// stepError is a behavioural failure during step execution (timeout, send
// failure). It yields FAIL, not ERROR: the target misbehaved, the harness
// did not.
type stepError struct{ error }

func (e stepError) Unwrap() error { return e.error }

// Run executes sc against tgt. Infrastructure problems are returned as an
// error alongside an ERROR result; behavioural problems are FAIL results
// with a nil error.
func (r *Runner) Run(ctx context.Context, sc *scenario.Scenario, tgt target.Config) (result.ScenarioResult, error) {
	opts := r.Opts.withDefaults()
	started := time.Now()
	res := result.ScenarioResult{Scenario: sc.Name, Target: tgt.Name, Behavior: sc.Behavior}
	fail := func(outcome result.Outcome, err error) (result.ScenarioResult, error) {
		res.Outcome = outcome
		res.Reason = err.Error()
		res.Duration = time.Since(started)
		if outcome == result.ERROR {
			return res, err
		}
		return res, nil
	}

	ad, err := r.Adapters.Get(tgt.Adapter)
	if err != nil {
		return fail(result.ERROR, err)
	}
	if d := capability.Check(sc.Requires, session.CapabilitiesOf(ad, tgt)); !d.Run {
		res.Outcome = result.SKIP
		res.Reason = "the target does not offer " + strings.Join(capNames(d.Missing), ", ")
		res.Duration = time.Since(started)
		return res, nil
	}
	oracles, err := r.Oracles.Build(sc)
	if err != nil {
		return fail(result.ERROR, err)
	}
	// Speech is synthesised here, before the session opens, so it costs
	// the scenario's timing nothing.
	if err := opts.Speaker.Prepare(ctx, sc); err != nil {
		return fail(result.ERROR, err)
	}

	t0 := time.Now()
	dir, err := artifact.Create(opts.RunsDir, artifact.Run{Scenario: sc, Target: tgt, T0: t0, Versions: opts.Versions})
	if err != nil {
		return fail(result.ERROR, fmt.Errorf("artifact: %w", err))
	}
	res.RunDir = dir.Path
	opts.Logf("run %s: %s -> %s", dir.Run.ID, sc.Name, tgt.Name)

	rec := timeline.NewRecorder(t0)
	rec.AddSink(dir.TimelineSink())
	if opts.Sink != nil {
		id := dir.Run.ID
		rec.AddSink(func(r timeline.Record) { opts.Sink(id, r) })
	}

	// Faults are attached to the context the adapter dials with; the
	// transports apply them below the adapter (design §26). Tools the
	// scenario offers travel the same way for adapters that announce them.
	spec := faultSpec(sc)
	openCtx := fault.With(ctx, spec)
	openCtx = session.WithTools(openCtx, toolDecls(sc))
	openCtx = session.WithInstructions(openCtx, sc.Instructions)
	openCtx = session.WithLogDir(openCtx, dir.Path)
	var createdOpts []timeline.Option
	if !spec.IsZero() {
		createdOpts = append(createdOpts, timeline.WithAttr("faults", spec.String()))
	}
	rec.Event(timeline.SessionCreated, createdOpts...)
	sess, err := ad.Open(openCtx, tgt, rec)
	if err != nil {
		rec.Event(timeline.Error, timeline.WithAttr("code", "open"), timeline.WithAttr("message", err.Error()))
		dir.Close(result.ERROR)
		return fail(result.ERROR, fmt.Errorf("open session: %w", err))
	}
	sid := sess.ID()
	dir.Run.SessionID = sid
	rec.Event(timeline.SessionConnected, timeline.WithSession(sid))

	vad := opts.OutputVADThreshold
	if v := tgt.Config["output_vad_threshold"]; v != "" {
		if _, err := fmt.Sscanf(v, "%g", &vad); err != nil {
			sess.Close()
			dir.Close(result.ERROR)
			return fail(result.ERROR, fmt.Errorf("target %s: output_vad_threshold: %w", tgt.Name, err))
		}
	}
	gap := opts.SilenceGap
	if v := tgt.Config["silence_gap"]; v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			sess.Close()
			dir.Close(result.ERROR)
			return fail(result.ERROR, fmt.Errorf("target %s: silence_gap: invalid duration %q", tgt.Name, v))
		}
		gap = d
	}
	var play *playout
	switch v := tgt.Config["playback"]; v {
	case "", PlaybackArrival:
	case PlaybackRealtime:
		play = &playout{}
	default:
		sess.Close()
		dir.Close(result.ERROR)
		return fail(result.ERROR, fmt.Errorf("target %s: playback must be %s or %s, got %q", tgt.Name, PlaybackArrival, PlaybackRealtime, v))
	}
	turnQuiet := opts.TurnQuiet
	if v := tgt.Config["turn_quiet"]; v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			sess.Close()
			dir.Close(result.ERROR)
			return fail(result.ERROR, fmt.Errorf("target %s: turn_quiet: invalid duration %q", tgt.Name, v))
		}
		turnQuiet = d
	}
	capture := media.NewWriter(media.Default)
	obs := newObserver(rec, sid, gap, vad, capture)
	obs.play = play
	world := &world{rec: rec, sess: sess, sid: sid, tools: sc.Tools}
	// A delegating agent's requests go to the backend, when the target
	// names one; any other call is answered by the world directly.
	bk := newBackend(tgt, sc, world, rec, sid, sess, filepath.Join(dir.Path, "backend.jsonl"))
	obs.onToolCall = func(call *stream.ToolCall) {
		if bk != nil && call.Name == DelegationTool {
			bk.delegate(ctx, call)
			return
		}
		world.answer(ctx, call)
	}
	obsCtx, obsCancel := context.WithCancel(ctx)
	go obs.run(obsCtx, sess)

	ex := &executor{rec: rec, sess: sess, sid: sid, dir: dir, opts: opts, obs: obs, base: filepath.Dir(sc.Path), cursor: rec.Len(),
		caps: session.CapabilitiesOf(ad, tgt), user: sc.User, turnQuiet: turnQuiet, bk: bk}
	stepErr := ex.runSteps(ctx, sc)
	ex.stopTail()

	// Let the agent finish or go quiet so agent.audio.stopped is observed.
	ex.settle(ctx)

	sess.Close()
	<-obs.done
	obs.tools.Wait()
	obsCancel()
	rec.Event(timeline.SessionClosed, timeline.WithSession(sid))

	// Final state (design §16): when the target exposes one, snapshot it
	// into the artifact so the state oracle judges it now and on replay.
	// Otherwise, when the runner played the scenario's tools, the state is
	// the calls it answered, in the same shape as the mock's.
	if u := tgt.Config["state_url"]; u != "" {
		if err := snapshotState(ctx, strings.ReplaceAll(u, "{session}", sid), filepath.Join(dir.Path, artifact.StateFile)); err != nil {
			rec.Event(timeline.Error, timeline.WithSession(sid), timeline.WithAttr("code", "state_snapshot"), timeline.WithAttr("message", err.Error()))
		}
	} else if len(sc.Tools) > 0 {
		if err := world.writeState(filepath.Join(dir.Path, artifact.StateFile)); err != nil {
			rec.Event(timeline.Error, timeline.WithSession(sid), timeline.WithAttr("code", "state_snapshot"), timeline.WithAttr("message", err.Error()))
		}
	}

	if err := media.WriteWAVFile(dir.MediaPath("output.wav"), obs.outputFormat(), capture.Bytes()); err != nil {
		opts.Logf("save output.wav: %v", err)
	}

	recs := rec.Records()
	res.Oracles = oracle.EvaluateAll(oracles, oracle.Input{Records: recs, MediaDir: filepath.Join(dir.Path, artifact.MediaDir), RunDir: dir.Path, Judge: opts.Judge})
	oracle.Label(sc, res.Oracles)
	res.Outcome = result.Summarize(res.Oracles)
	var infra error
	if stepErr != nil {
		var se stepError
		if errors.As(stepErr, &se) {
			if res.Outcome == result.PASS {
				res.Outcome = result.FAIL
			}
			res.Reason = stepErr.Error()
		} else {
			res.Outcome = result.ERROR
			res.Reason = stepErr.Error()
			infra = stepErr
		}
	}
	res.Duration = time.Since(started)
	res.Metrics = Metrics(res.Oracles, recs)

	if err := dir.WriteResult(res); err != nil && infra == nil {
		infra = err
	}
	if err := dir.WriteMetrics(res.Metrics); err != nil && infra == nil {
		infra = err
	}
	if err := dir.Close(res.Outcome); err != nil && infra == nil {
		infra = err
	}
	if infra != nil && res.Outcome != result.ERROR {
		res.Outcome = result.ERROR
		res.Reason = infra.Error()
	}
	return res, infra
}

func toolDecls(sc *scenario.Scenario) []session.ToolDecl {
	var out []session.ToolDecl
	for _, t := range sc.Tools {
		out = append(out, session.ToolDecl{Name: t.Name, Arguments: t.Arguments, Description: t.Description, Descriptions: t.Descriptions})
	}
	return out
}

// world answers the target's tool calls with the scenario's declared
// results, recording tool.started and tool.completed/failed. Unknown
// tools get an error result: the agent asked for something it was not
// offered.
type world struct {
	rec   *timeline.Recorder
	sess  session.Session
	sid   string
	tools []scenario.Tool

	mu    sync.Mutex
	calls []map[string]any // {name, arguments} of each call answered
}

// writeState writes the calls the world answered as the session's final
// state: {"calls": [{name, arguments}], "counts": {name: n}}, the shape
// the mock target's state_url serves, so state oracles read either.
func (w *world) writeState(path string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	counts := map[string]int{}
	for _, c := range w.calls {
		counts[c["name"].(string)]++
	}
	calls := w.calls
	if calls == nil {
		calls = []map[string]any{}
	}
	b, err := json.MarshalIndent(map[string]any{"calls": calls, "counts": counts}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func (w *world) answer(ctx context.Context, call *stream.ToolCall) {
	res, opts, ok := w.run(ctx, call)
	if !ok {
		return
	}
	if err := w.sess.Send(ctx, res); err != nil {
		w.rec.Event(timeline.ToolFailed, append(opts, timeline.WithAttr("error", "send: "+err.Error()))...)
		return
	}
	w.finish(res, opts)
}

// run executes a call against the scenario's declared tools: it records
// tool.started and the call (for the final state), waits out any delay
// and returns the result. ok is false if ctx ended meanwhile.
func (w *world) run(ctx context.Context, call *stream.ToolCall) (res *stream.ToolResult, opts []timeline.Option, ok bool) {
	var decl *scenario.Tool
	for i := range w.tools {
		if w.tools[i].Name == call.Name {
			decl = &w.tools[i]
		}
	}
	if decl != nil {
		w.mu.Lock()
		w.calls = append(w.calls, map[string]any{"name": call.Name, "arguments": call.Arguments})
		w.mu.Unlock()
	}
	opts = []timeline.Option{timeline.WithSession(w.sid), timeline.WithAttr("name", call.Name), timeline.WithAttr("id", call.ID)}
	w.rec.Event(timeline.ToolStarted, opts...)
	res = &stream.ToolResult{ID: call.ID, Name: call.Name}
	switch {
	case decl == nil:
		res.Error = "unknown tool " + call.Name
	case decl.Error != "":
		res.Error = decl.Error
	default:
		res.Result = decl.Result
		if res.Result == nil {
			res.Result = map[string]any{"status": "ok"}
		}
	}
	if decl != nil && decl.Delay > 0 {
		select {
		case <-time.After(decl.Delay.D()):
		case <-ctx.Done():
			return nil, nil, false
		}
	}
	return res, opts, true
}

// finish records how a call ended.
func (w *world) finish(res *stream.ToolResult, opts []timeline.Option) {
	if res.Error != "" {
		w.rec.Event(timeline.ToolFailed, append(opts, timeline.WithAttr("error", res.Error))...)
		return
	}
	w.rec.Event(timeline.ToolCompleted, opts...)
}

// snapshotState fetches a JSON document from url into path.
func snapshotState(ctx context.Context, url, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := (&http.Client{}).Do(ctx, http.Request{Method: "GET", URL: url})
	if err != nil {
		return err
	}
	var v any
	if err := json.Unmarshal(resp.Body, &v); err != nil {
		return fmt.Errorf("state at %s is not JSON: %w", url, err)
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return os.WriteFile(path, b, 0o644)
}

// faultSpec converts a scenario's faults into the transport-level spec.
func faultSpec(sc *scenario.Scenario) *fault.Spec {
	var spec fault.Spec
	for _, f := range sc.Faults {
		if f.Network != nil {
			spec.Network = &fault.Network{Latency: f.Network.Latency.D(), Jitter: f.Network.Jitter.D(), Seed: f.Network.Seed}
		}
		if f.Client != nil {
			spec.Client = &fault.Client{DisconnectAfter: f.Client.DisconnectAfter.D(), SlowReader: f.Client.SlowReader.D()}
		}
	}
	if spec.IsZero() {
		return nil
	}
	return &spec
}

type executor struct {
	// tailStop stops a noise tail being sent (sendTail).
	tailStop func()
	// bk is the delegation backend, nil when the target has none.
	bk   *backend
	rec  *timeline.Recorder
	sess session.Session
	sid  string
	dir  *artifact.Dir
	opts Options
	obs  *observer
	base string
	nAud int
	// caps are the target's capabilities; the converse step uses them to
	// choose between a reply's audio and text forms.
	caps capability.Set
	// user is the scenario's simulated user, and fired counts its replies.
	user  *scenario.User
	fired map[string]int
	// turnQuiet ends an agent turn when a converse step sets no quiet.
	turnQuiet time.Duration
	// lastInputEnd is when the most recent input step finished; wait_quiet
	// only counts agent audio received after it.
	lastInputEnd time.Time
	// inputIdx is the timeline index at which the most recent input step
	// began; a converse turn's agent text is read from there.
	inputIdx int
	// cursor is the timeline index from which wait_for matches events. It
	// advances to the start of each action step (send_audio, send_text,
	// commit) and past each event a wait_for matched, so a wait_for sees
	// everything the preceding action produced, even synchronously, but
	// never a stale event from an earlier turn.
	cursor int
}

func (e *executor) runSteps(ctx context.Context, sc *scenario.Scenario) error {
	for i, st := range sc.Steps {
		if f := e.obs.fatalError(); f != nil {
			return stepError{fmt.Errorf("steps[%d] (%s): target reported fatal error before step: %v", i, st.Kind, f)}
		}
		e.opts.Logf("  step %d: %s", i, st.Kind)
		var err error
		switch st.Kind {
		case scenario.StepSendAudio:
			e.cursor = e.rec.Len()
			e.inputIdx = e.cursor
			err = e.sendAudio(ctx, st.SendAudio)
			e.lastInputEnd = time.Now()
		case scenario.StepSendText:
			err = e.sendText(ctx, st.SendText.Text)
		case scenario.StepCommit:
			e.cursor = e.rec.Len()
			e.inputIdx = e.cursor
			e.lastInputEnd = time.Now()
			err = e.sess.Send(ctx, &stream.Control{Op: stream.ControlCommit})
			if err != nil {
				err = stepError{err}
			}
		case scenario.StepWaitFor:
			err = e.waitFor(ctx, st.WaitFor)
		case scenario.StepWaitQuiet:
			err = e.waitQuiet(ctx, st.WaitQuiet)
		case scenario.StepConverse:
			err = e.converse(ctx, st.Converse)
		case scenario.StepSleep:
			select {
			case <-time.After(st.Sleep.D()):
			case <-ctx.Done():
				err = ctx.Err()
			}
		default:
			err = fmt.Errorf("unknown step kind %q", st.Kind)
		}
		if err != nil {
			return fmt.Errorf("steps[%d] (%s): %w", i, st.Kind, err)
		}
	}
	return nil
}

// sendText sends one user text item and records user.text.sent.
func (e *executor) sendText(ctx context.Context, text string) error {
	e.cursor = e.rec.Len()
	e.inputIdx = e.cursor
	e.lastInputEnd = time.Now()
	e.rec.Event(timeline.UserTextSent, timeline.WithSession(e.sid), timeline.WithAttr("chars", len(text)), timeline.WithAttr("text", text))
	if err := e.sess.Send(ctx, &stream.Text{Role: stream.RoleUser, Text: text, Final: true}); err != nil {
		return stepError{err}
	}
	return nil
}

// sendAudio streams a fixture, paced at media speed when Realtime is set.
// It records user.audio.started/ended and a scheduler_lag_ms sample per
// frame (design §25).
func (e *executor) sendAudio(ctx context.Context, sa *scenario.SendAudio) error {
	e.stopTail()
	path := sa.File
	fileAttr := sa.File
	if sa.Say != "" {
		if sa.Spoken == "" {
			return fmt.Errorf("send_audio say %q was not spoken before the run", sa.Say)
		}
		path, fileAttr = sa.Spoken, sa.Spoken
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(e.base, path)
	}
	format, pcm, err := media.ReadWAVFile(path)
	if err != nil {
		return fmt.Errorf("fixture %s: %w", path, err)
	}
	var transform media.Transform
	if sa.Transform != nil {
		transform = media.Transform{SampleRate: sa.Transform.SampleRate, Codec: sa.Transform.Codec, SNRDB: sa.Transform.SNRDB, Seed: sa.Transform.Seed, NoiseTail: sa.Transform.NoiseTail.D()}
		if format, pcm, err = transform.Apply(ctx, format, pcm); err != nil {
			return fmt.Errorf("transform %s: %w", transform, err) // infrastructure (e.g. no ffmpeg): ERROR
		}
	}
	e.nAud++
	// Keep the audio as transmitted, degradations included (design §14.4).
	if err := media.WriteWAVFile(e.dir.MediaPath(fmt.Sprintf("input-%d.wav", e.nAud)), format, pcm); err != nil {
		return fmt.Errorf("save input audio: %w", err)
	}

	frameDur := e.opts.Frame
	if sa.Frame > 0 {
		frameDur = sa.Frame.D()
	}
	// A noise tail is sent after user.audio.ended, in the background.
	tail := pcm[len(pcm)-transform.TailBytes(format):]
	pcm = pcm[:len(pcm)-len(tail)]
	frames := media.Frames(format, pcm, frameDur)
	start := time.Now()
	opts := []timeline.Option{timeline.WithSession(e.sid),
		timeline.WithAttr("file", fileAttr), timeline.WithAttr("frames", len(frames)),
		timeline.WithAttr("duration_ms", format.Duration(len(pcm)).Milliseconds()),
		timeline.WithAttr("sample_rate", format.SampleRate)}
	if !transform.IsZero() {
		opts = append(opts, timeline.WithAttr("transform", transform.String()))
	}
	// A speech fixture's reference text (the .txt beside it) says what the
	// user said, for judges and for reading the timeline.
	if ref, err := os.ReadFile(strings.TrimSuffix(path, filepath.Ext(path)) + ".txt"); err == nil {
		opts = append(opts, timeline.WithAttr("text", strings.TrimSpace(string(ref))))
	}
	e.rec.EventAt(start, timeline.UserAudioStarted, opts...)

	for i, fr := range frames {
		if sa.Realtime {
			scheduled := start.Add(time.Duration(i) * frameDur)
			if d := time.Until(scheduled); d > 0 {
				select {
				case <-time.After(d):
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			e.rec.Sample("scheduler_lag_ms", float64(time.Since(scheduled).Microseconds())/1000,
				timeline.WithSession(e.sid), timeline.WithUnit("ms"))
		}
		item := &stream.Audio{
			Codec: stream.CodecPCM16, SampleRate: format.SampleRate, Channels: format.Channels,
			Payload: fr, Duration: format.Duration(len(fr)),
		}
		if err := e.sess.Send(ctx, item); err != nil {
			e.rec.Event(timeline.UserAudioEnded, timeline.WithSession(e.sid), timeline.WithAttr("aborted", true))
			return stepError{fmt.Errorf("send frame %d: %w", i, err)}
		}
	}
	e.rec.Event(timeline.UserAudioEnded, timeline.WithSession(e.sid))
	if len(tail) > 0 && sa.Realtime {
		e.sendTail(ctx, format, media.Frames(format, tail, frameDur), frameDur)
	}
	return nil
}

// sendTail keeps sending a noise tail in real time while later steps
// run. The next audio input or the end of the steps stops it.
func (e *executor) sendTail(ctx context.Context, format media.Format, frames [][]byte, frameDur time.Duration) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	e.tailStop = func() { cancel(); <-done }
	go func() {
		defer close(done)
		start := time.Now()
		for i, fr := range frames {
			select {
			case <-time.After(time.Until(start.Add(time.Duration(i) * frameDur))):
			case <-ctx.Done():
				return
			}
			item := &stream.Audio{Codec: stream.CodecPCM16, SampleRate: format.SampleRate, Channels: format.Channels,
				Payload: fr, Duration: format.Duration(len(fr))}
			if e.sess.Send(ctx, item) != nil {
				return
			}
		}
	}()
}

// stopTail stops a noise tail still being sent, if any.
func (e *executor) stopTail() {
	if e.tailStop != nil {
		e.tailStop()
		e.tailStop = nil
	}
}

// waitFor blocks until Count occurrences of the event are recorded at or
// after the cursor, then moves the cursor past the last one. A timeout is
// a behavioural FAIL, as is a fatal error from the target while waiting
// (there is no point waiting out the clock).
func (e *executor) waitFor(ctx context.Context, w *scenario.WaitFor) error {
	want := w.Count
	if want <= 0 {
		want = 1
	}
	deadline := time.After(w.Timeout.D())
	for {
		// Take the change channel before scanning: an append between the
		// scan and the select would otherwise be missed.
		changed := e.rec.Changed()
		seen := 0
		for i, r := range e.rec.Since(e.cursor) {
			if r.Kind == timeline.KindEvent && r.Name == w.Event {
				seen++
				if seen == want {
					e.cursor += i + 1
					return nil
				}
			}
		}
		if f := e.obs.fatalError(); f != nil {
			return stepError{fmt.Errorf("target reported fatal error while waiting for %s: %v", w.Event, f)}
		}
		select {
		case <-changed:
		case <-e.obs.fatalSeen:
		case <-deadline:
			return stepError{fmt.Errorf("timeout after %s waiting for %s", w.Timeout, w.Event)}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// waitQuiet blocks until the agent has produced audio since the last
// input step and has then been silent for w.Duration: "the agent's reply
// is over". A target that never replies times out (FAIL).
func (e *executor) waitQuiet(ctx context.Context, w *scenario.WaitQuiet) error {
	deadline := time.After(w.Timeout.D())
	for {
		if e.agentQuiet(w.Duration.D()) {
			return nil
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-e.obs.fatalSeen:
			return stepError{fmt.Errorf("target reported fatal error while waiting for quiet: %v", e.obs.fatalError())}
		case <-deadline:
			return stepError{fmt.Errorf("timeout after %s waiting for the agent to reply and then be quiet for %s", w.Timeout, w.Duration)}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// agentQuiet reports whether the agent has spoken since the last input
// and then been quiet for d. With a delegation backend, the agent is not
// done while a delegation is in progress (it is silent, waiting), and the
// quiet counts from the backend's last answer too, which the agent may
// still be about to say: until it starts saying it, or answerSpeakWait
// passes.
func (e *executor) agentQuiet(d time.Duration) bool {
	idle, answered := e.bk.idleSince()
	if !idle || e.bk.unspoken() {
		return false
	}
	last := e.obs.lastAudio()
	if !last.After(e.lastInputEnd) {
		return false
	}
	if answered.After(last) {
		last = answered
	}
	return time.Since(last) >= d
}

// settle waits for agent audio to go quiet, bounded by Opts.Settle.
func (e *executor) settle(ctx context.Context) {
	deadline := time.Now().Add(e.opts.Settle)
	for time.Now().Before(deadline) {
		if !e.obs.audioActive() {
			return
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return
		}
	}
}

// capNames spells capabilities as scenarios name them.
func capNames(cs []capability.Capability) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = string(c)
	}
	return out
}
