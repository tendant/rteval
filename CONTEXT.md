# rteval

Tests a voice agent the way a caller experiences it, and compares agents
on the same tests; it also covers ASR, TTS and translation. One vocabulary describes behaviour,
observation and judgement regardless of which service is under test; vendor
words stay inside adapters.

## Language

### What is tested

**Target**:
A configured instance of a system under test: an adapter plus an endpoint
and settings, named in the targets file. The same scenario runs unchanged
against any target that has the required capabilities.
_Avoid_: provider, vendor, system under test, SUT, backend, service

**Vendor**:
The maker of a protocol or service (OpenAI, an internal team). A vendor's
words never appear in scenarios, timelines, oracles or results.
_Avoid_: provider (as a synonym for target)

**Capability**:
A behaviour a target offers or a scenario requires, named neutrally
(`agent.interruption`, `asr.batch`, `observe.vad`). A scenario whose
requirements a target lacks is skipped, never failed.
_Avoid_: feature, support, flag

**Paid target**:
A target that bills per use. Runs are free by default; paid targets need an
explicit opt-in.
_Avoid_: production target, live target (a target that is not a mock is simply a target)

**Mock target**:
The in-repo imitation of a target, sharing one behaviour engine behind
several wire protocols, used to make tests hermetic and to provoke failures
on purpose. Not a reference implementation of a good agent.
_Avoid_: stub, fake, simulator, test server

### How behaviour is described

**Scenario**:
A declarative description of one logical interaction and how to judge it:
required capabilities, steps, oracles. Contains no endpoints, credentials,
model names or vendor events.
_Avoid_: test case, test, script, spec

**Step**:
One action or wait in a scenario: send audio, send text, commit, wait for
an event, wait for quiet, sleep.
_Avoid_: action, instruction, command

**Fixture**:
An audio file a scenario sends, stored in the repo and generated
reproducibly. Speech fixtures come from TTS; tone fixtures exist only for
the mocks.
_Avoid_: sample (reserved for the timeline), clip, recording, input file

**Simulated user**:
The scenario's deterministic stand-in for a person in a conversation: a
first-match table of replies to agent turns that the runner plays in a
converse step, as it plays the world for tools. Not a script and not an
LLM.
_Avoid_: simulator (in a scenario), bot, persona, script

**Reply**:
One entry in the simulated user's table: the phrases an agent turn must
contain, what to say back as text and/or audio, how often it may fire,
and whether it ends the conversation.
_Avoid_: rule, response (that is the agent's), answer

**Agent turn**:
Everything the agent says between one user input and quiet; the unit a
reply answers.
_Avoid_: message, response, utterance (that is the user's)

**Implicit scenario**:
A scenario derived from a dropped fixture and the target's capabilities
when no YAML is given: a `.wav` is transcribed or spoken to the agent, a
`.txt` beside it is the reference, a `.txt` alone is synthesised,
translated or said. Budgets are defaults; write a scenario to own them.
_Avoid_: auto test, quick test, smoke (that is a load profile)

**Transform**:
A degradation declared on a send-audio step and applied at send time:
resampling, a codec round trip, noise at a signal-to-noise ratio. The audio
as transmitted, degradation included, is what the artifact keeps.
_Avoid_: augmentation, preprocessing, filter

**Condition**:
The label under which results are sliced — telephony, noisy, clean —
produced by a transform or a choice of fixture.
_Avoid_: variant, profile (reserved for load), environment

**Golden scenario**:
A scenario in the maintained deterministic set that must pass on the mocks
and gates changes.
_Avoid_: smoke test, regression test, baseline

### How a target is reached

**Adapter**:
The translator between a vendor's wire protocol and the canonical model:
it opens sessions, turns items into vendor messages and back, and records
the events the target reports.
_Avoid_: driver, connector, client, integration, plugin

**Bridge**:
A program outside rteval, in any language, that translates the reference
protocol to a service rteval has no adapter for; the `external` adapter
launches one per session and talks to it over stdio.
_Avoid_: plugin, external adapter (that is rteval's side), sidecar, shim

**Reference protocol**:
The versioned, vendor-neutral wire protocol of the mock target and of
bridges: canonical events, text, tools and PCM16 audio.
_Avoid_: canonical protocol (canonical is the model, not a wire format), rteval API

**Transport**:
The layer that moves bytes or frames (WebSocket, HTTP) and knows nothing
about what they mean.
_Avoid_: protocol (that is the vendor's message format), channel

**Session**:
The open conversation between the runner and a target for the duration of
one run, carrying canonical items in both directions.
_Avoid_: connection, call, conversation, socket

**Item**:
One canonical unit that flows through a session: audio, text, transcript,
translation, tool call, tool result, control, error.
_Avoid_: message, packet, frame (that is a unit of audio), payload

**Canonical**:
Expressed in this vocabulary rather than a vendor's. Canonical events,
items and results are the only things oracles see; vendor detail survives
only as opaque diagnostic metadata.
_Avoid_: normalised, generic, common

### What is observed

**Timeline**:
The append-only record of everything observed during a run: events, spans
and samples on one clock, with media stored alongside.
_Avoid_: log, trace, history, transcript (that is text of speech)

**Event**:
An instantaneous observation with a canonical name and a time.
_Avoid_: signal, notification, hook

**Span**:
An observation with a start and an end, such as one ASR request.
_Avoid_: interval, operation, request

**Sample**:
A time-stamped measurement in the timeline: scheduler lag, usage seconds,
CPU. Not an audio sample.
_Avoid_: metric (that is the digested series), reading, gauge

**Client-observed event**:
An event the runner records from what it sends and receives: session
lifecycle, user audio start and end, text sent, agent audio start and
stop. Available for every target, whatever its protocol exposes.
_Avoid_: runner event, local event

**Target-reported event**:
An event an adapter records because the target announced it: VAD, ASR,
response lifecycle, tools, TTS stages. Gated by the observe capabilities;
absent for targets that do not expose them.
_Avoid_: server event, vendor event, upstream event

**Agent audio stopped**:
The client-observed event that agent audio ceased: an explicit end marker
or a short silence gap, stamped at the last audible frame. It marks any
pause, not the end of a turn.
_Avoid_: response done, playback end, end of speech

**Quiet**:
The scenario-level condition that the agent has replied since the last
input and has then been silent for a stated duration: the end of its turn.
_Avoid_: idle, done, complete, finished

**Media**:
Audio kept with a run — the fixtures as transmitted and the agent audio
as received — correlated with the timeline by offsets rather than embedded
in it.
_Avoid_: recordings, attachments, blobs

### Latencies

**Barge-in latency**:
Time from the start of the user's interrupting audio to the agent's audio
stopping, measured on the client. The headline realtime-agent metric.
_Avoid_: interruption latency, stop latency, cancel latency

**Response latency**:
Time from the end of the user's audio to the first agent audio, measured
on the client; includes the target's end-of-turn detection.
_Avoid_: EOT latency (that is measured from the target's own EOT event),
turnaround, reply time

**Time to first audio**:
Time from a text input being sent to the first agent audio; for a
non-streaming engine this is the whole synthesis time.
_Avoid_: TTFB, first byte, TTFT (that is tokens)

**End-of-turn detection** / **Generation**:
The two parts of a response latency, split at the target's `vad.eot`:
end of the user's turn to the end of turn the reply answered, then that
to the first agent audio. Only where the target reports `vad.eot`.
_Avoid_: think time (that is a virtual user's pause), processing time

**Scheduler lag**:
How late the runner sent an audio frame relative to when realtime pacing
scheduled it. The load generator's own health signal.
_Avoid_: jitter (that is network), drift, skew

### Actions

**Tool**:
An action the agent can ask for by name with arguments. In a scenario, the
runner offers the tools and plays the world: it answers each call with the
declared result and records the execution.
_Avoid_: function, plugin, skill, delegation (a vendor's word for a tool
request without a name)

**World state**:
The external state a target exposes after a run, snapshotted into the
artifact so that "did the action happen, exactly once" is judged from what
changed rather than from what was said.
_Avoid_: backend state, database, side effects, ground truth

### How success is judged

**Oracle**:
A declared way of deciding whether a run succeeded, with parameters and a
verdict: structural, timeline, reference, signal, or later state and
model-based. Deterministic oracles come first.
_Avoid_: check, assertion, validator, evaluator (the Go packages), test

**Judge**:
A model-based oracle: a rubric answered by a judge target the run
chooses, never by a model the scenario names. Versioned by prompt and
model, advisory unless the scenario makes it blocking.
_Avoid_: LLM judge (as the general term), grader, rater

**Judge target**:
The target that answers judge oracles for a run (`--judge`): any adapter
that takes and returns text.
_Avoid_: judge model (the model is the target's configuration), evaluator

**Advisory**:
An oracle result that is reported but does not decide the run's outcome
or exit code; a judge's by default. An advisory FAIL is something to
review, not a failure.
_Avoid_: warning, soft fail, non-blocking (as a noun)

**Reference**:
The expected text an output is compared against, written the way the
target is expected to format it.
_Avoid_: ground truth, gold, expected transcript, label

**Hypothesis**:
The text the target produced, taken from a text-carrying event.
_Avoid_: output, prediction, candidate, transcript (when a translation)

**Entity**:
A value that must survive recognition or translation exactly — amounts,
IDs, names, dates — checked separately from word error rate because a
low WER can still be operationally wrong.
_Avoid_: keyword, slot, token, named entity (too broad)

**Outcome**:
One of PASS, FAIL, SKIP, ERROR for an oracle or a run. SKIP is a missing
capability; ERROR is the harness or infrastructure, never the target's
behaviour.
_Avoid_: status, verdict, result (that is the whole record), state

**Result**:
The complete record of a run's judgement: outcome, reason, every oracle's
verdict and measurements, metrics, artifact location.
_Avoid_: report (that is a rendering), summary, score

**Metric**:
A named series of measurements digested into percentiles, such as
`barge_in_latency_ms` or `usage_audio_seconds`; reported independently,
never combined into a composite score.
_Avoid_: KPI, score, sample, stat

**Usage**:
What a paid target reports it billed for a session, kept as a metric so
every run shows its cost.
_Avoid_: cost (that is money, derived), consumption, spend

### Execution

**Run**:
One execution of one scenario against one target, producing one artifact.
_Avoid_: test run, execution, job, session (that is the connection inside
a run), trial

**Artifact**:
The portable, replayable directory a run writes: identity, timeline,
result, metrics, media. Credentials are redacted from it.
_Avoid_: output, run directory (the location, not the thing), logs, dump

**Replay**:
Re-evaluating a run's oracles from its artifact without contacting the
target.
_Avoid_: rerun (that contacts the target), reprocess, re-score

**Repeat**:
Running the same scenario several times against a target to obtain a
distribution rather than a single verdict.
_Avoid_: iterations, loop, samples

**Matrix**:
The same scenarios run against several targets, reported per metric side
by side. It reports observations; it does not pick a winner. A quick
check, not a measurement to keep (that is a benchmark).
_Avoid_: leaderboard, comparison run, bake-off

**Benchmark**:
A hashed definition of how to measure latency fairly across targets:
scenarios, repeats, warmup, order, seed, measurement settings. Running it
gives medians with intervals and, against the reference target, which
differences are distinguishable. Same benchmark hash, same measurement.
_Avoid_: suite (that is a set of scenarios), leaderboard, perf test

**Reference target**:
The first target of a benchmark run; every other target is compared with
it. A comparison baseline, not a judgement that it is better.
_Avoid_: baseline (that is the earlier run in `compare`), control

**Distinguishable**:
A difference whose 95% bootstrap interval excludes zero and that reaches
the benchmark's minimum effect (default 20 ms). Anything else is
reported as *not distinguishable*, never as "same" or "tied".
_Avoid_: significant, same, tie

**Warmup**:
Sessions a benchmark runs per target before measuring and then discards,
so connection setup and a cold service stay out of the figures.
_Avoid_: priming, burn-in

**Load profile**:
How many virtual users run which scenarios and when: users, ramp-up,
duration, think time, mix. A scenario says what one user does; a profile
says how many do it.
_Avoid_: load test, test plan, traffic model, workload

**Virtual user**:
One concurrent loop in a load run that repeatedly picks a scenario from the
mix, runs it, and thinks. Each pass is one run with its own session.
_Avoid_: worker, thread, client, bot, agent (that is the target)

**Mix**:
The relative weights of scenarios in a load profile.
_Avoid_: distribution, ratio, blend

**Load run**:
One execution of a load profile against one target, summarised by
per-scenario metrics, session failure rate and generator health.
_Avoid_: load test, run (reserved for one scenario), campaign, soak (a
kind of load run, not the general term)

**Generator**:
rteval itself in the role of producing load. It validates its own health
so its saturation is never mistaken for the target's.
_Avoid_: harness (too broad), driver, injector

**Invalid**:
The outcome of a load run whose generator was unhealthy: its measurements
say nothing about the target.
_Avoid_: failed (that is the target's behaviour), aborted, inconclusive
