# Vendor-Agnostic Realtime AI Evaluation & Stress Testing System

**Status:** Approved for implementation (review resolutions folded in 2026-09-19)\
**Primary implementation:** Go\
**Specialized evaluators:** Python\
**Initial scope:** ASR, TTS, translation, speech-to-speech, voice/live
agents, tool-enabled agents\
**Core constraint:** Vendor-neutral scenarios, observations, evaluation,
and results

------------------------------------------------------------------------

## 1. Executive Summary

Build a deterministic, replayable evaluation and load-testing framework
for realtime AI interactions.

The framework must test internal services, local models, and external
providers using the **same scenarios and evaluators**. Vendor-specific
wire protocols are isolated behind adapters.

The architecture is centered on six concepts:

1.  **Scenario** --- what behavior should occur?
2.  **Session** --- where does the interaction execute?
3.  **Stream** --- what media/data flows?
4.  **Timeline** --- what actually happened and when?
5.  **Oracle** --- how is success determined?
6.  **Load Profile** --- how many sessions and with what traffic
    behavior?

The most important separation is:

> **Scenarios describe behavior. Adapters describe targets. Transports
> describe communication. Timelines describe observations.
> Oracles/evaluators determine outcomes.**

No vendor-specific concept belongs in the core scenario, timeline,
oracle, or result model, except as opaque diagnostic metadata.

------------------------------------------------------------------------

## 2. Goals

The system should answer independently:

### Correctness

-   Did ASR produce the expected transcript?
-   Was translation semantically correct?
-   Did the agent call the correct tool?
-   Did the final external state match the requested state?
-   Did cancellation prevent duplicate/stale actions?

### Realtime experience

-   End-of-turn latency
-   Time to first audio
-   Barge-in latency
-   Premature/late end-of-turn behavior
-   Streaming stability
-   Conversational responsiveness

### Quality

-   WER/CER
-   Entity fidelity
-   Translation quality
-   TTS intelligibility
-   Audio quality
-   Voice consistency/prosody where applicable

### Reliability

-   Session failures
-   Reconnect behavior
-   Cancellation propagation
-   Graceful overload
-   Resource leaks
-   Long-session correctness

### Capacity

-   Concurrent connected sessions
-   Simultaneous speaking/listening/generation
-   Saturation point
-   Stress behavior
-   Soak stability

### Efficiency

-   CPU/GPU usage
-   GPU-seconds/audio-minute
-   Provider cost
-   Cost/session
-   Cost/successful task

------------------------------------------------------------------------

## 3. Non-Goals

V1 should **not** become:

-   a workflow engine;
-   a general observability backend;
-   a metrics database;
-   a distributed job scheduler;
-   a React dashboard product;
-   an LLM-agent simulation platform;
-   an LLM judge platform;
-   a provider SDK abstraction for application developers;
-   a single composite "AI quality score."

Keep the first implementation narrow and trustworthy.

------------------------------------------------------------------------

## 4. Architectural Principles

### 4.1 Vendor neutrality is structural

A scenario must not know whether the target is an internal service,
local model, or external provider.

Bad:

``` yaml
wait_for:
  event: response.audio.delta
```

Good:

``` yaml
wait_for:
  event: agent.audio.started
```

The target adapter translates provider-specific behavior into canonical
observations.

### 4.2 Do not normalize to the lowest common denominator

Targets expose capabilities. Scenarios declare required capabilities.

Unsupported scenarios are **SKIP**, not failure.

This allows richer targets to exercise richer tests without polluting
the core model.

### 4.3 The session timeline is the canonical observation model

Realtime systems are not merely sequences of events.

The timeline contains:

-   **spans** --- operations with duration;
-   **events** --- instantaneous observations;
-   **samples** --- time-series measurements;
-   **media** --- audio and future realtime media.

### 4.4 Transport and semantics are separate

HTTP, WebSocket, WebRTC, and gRPC describe communication.

ASR, TTS, agent response, tool invocation, interruption, and translation
describe semantics.

Do not combine these layers.

### 4.5 Correctness and experience remain separate

Do not collapse WER, latency, naturalness, task success, cost, and
reliability into one score.

### 4.6 Deterministic evaluation comes first

Prefer:

1.  exact/structural assertions;
2.  timeline assertions;
3.  final-state assertions;
4.  reference metrics;
5.  signal metrics;
6.  semantic/model judges;
7.  human review.

An LLM judge should not be the foundation of CI correctness.

------------------------------------------------------------------------

## 5. High-Level Architecture

``` text
                              Scenario
                                 |
                       required capabilities
                                 |
                                 v
                         +---------------+
Load Profile ---------->|    Runner     |<---------- Clock
                         +-------+-------+
                                 |
                           Target Config
                                 |
                                 v
                         Target Adapter
                    canonical <-> target
                                 |
                                 v
                            Transport
                   HTTP / WS / WebRTC / gRPC
                                 |
                                 v
                         System Under Test
                                 |
                                 v
                         Target Adapter
                                 |
                                 v
                        Canonical Session
                                 |
                                 v
                         Session Timeline
                 +---------------+---------------+
                 |               |               |
               Spans           Events         Samples
                 |               |               |
                 +---------------+---------------+
                                 |
                               Media
                                 |
                                 v
                       Oracles / Evaluators
                 +---------------+---------------+
                 |               |               |
            Correctness       Quality        Operational
                 |               |               |
                 +---------------+---------------+
                                 |
                                 v
                    Results / Artifacts / Report
```

------------------------------------------------------------------------

## 6. Dependency Boundaries

Recommended package dependency direction:

``` text
                    core
             ^       ^       ^
             |       |       |
          adapter  runner  evaluator
             ^
             |
         transport
```

The core must never import:

-   a vendor adapter;
-   a provider SDK;
-   a transport implementation;
-   a specialized Python evaluator.

This is worth enforcing in code review and package layout.

------------------------------------------------------------------------

## 7. Core Capability Model

Capabilities describe behavior, not brands.

Initial capability vocabulary:

``` text
audio.input
audio.output

text.input
text.output

asr.batch
asr.streaming

tts.batch
tts.streaming

translation.text
translation.speech

agent.realtime
agent.interruption
agent.tools

observe.vad          target reports vad.* events
observe.response     target reports agent.response.* events
observe.agent_text   target reports what the agent says (agent.text)

transport.http
transport.websocket
transport.webrtc
transport.grpc
```

Example scenario:

``` yaml
version: v1
name: barge-in-basic

requires:
  all:
    - audio.input
    - audio.output
    - agent.realtime
    - agent.interruption
```

Before execution:

``` text
scenario requirements
          |
          v
target capabilities
          |
      +---+---+
      |       |
    RUN      SKIP
```

A missing capability is not automatically a target failure.

------------------------------------------------------------------------

## 8. Scenario Model

A scenario describes one logical interaction.

It must not contain:

-   endpoint URLs;
-   API keys;
-   provider model names;
-   vendor event names;
-   vendor request payloads.

Example:

``` yaml
version: v1

name: barge-in-basic
tags: [agent, streaming, barge-in]

requires:
  all:
    - audio.input
    - audio.output
    - agent.realtime
    - agent.interruption

steps:
  - send_audio:
      file: fixtures/weather-sf.wav
      realtime: true

  - wait_for:
      event: agent.audio.started
      timeout: 2s

  - sleep: 500ms

  - send_audio:
      file: fixtures/actually-new-york.wav
      realtime: true

oracles:
  - latency:
      from: user.audio.started
      to: agent.audio.stopped
      lt: 300ms
      occurrence: latest

  - no_error
```

### Step semantics

-   `wait_for` matches timeline events at or after a **cursor** that
    advances to the start of each action step (`send_audio`, `send_text`,
    `commit`) and past each event a `wait_for` matched. A `wait_for`
    therefore sees everything the preceding action produced, even when a
    batch target produced it synchronously during the action, but a stale
    `agent.audio.started` from an earlier turn never satisfies it.
-   `wait_for` supports `count: N` (default 1) for "the Nth occurrence
    since the cursor".
-   `commit` tells the target the current input is complete. Batch
    targets process on commit; realtime targets with server VAD may treat
    it as an early end-of-turn or ignore it.
-   `wait_quiet: {duration, timeout}` blocks until the agent has produced
    audio since the last input step and has then been silent for
    `duration`: the end of the agent's reply. A target that never replies
    times out.
-   `send_audio` with `realtime: true` paces frames on the runner clock
    and records per-frame scheduler lag (see §25).

-   `converse: {max_turns, until, timeout, quiet}` hands the turns to
    the scenario's simulated user (below).

### Simulated user

A scenario may declare a deterministic simulated user: a first-match
table of replies to agent turns. The runner plays the user exactly as it
plays the world for tools.

``` yaml
user:
  replies:                         # first match wins, in order
    - id: correct_time
      when: {agent_says: ["16:00", "4 pm"]}
      say:  {text: "Actually, change time to 15:00.", audio: fix-time.wav}
      max: 1                       # fire at most once
    - id: confirm
      when: {agent_says: ["shall i", "is that right"]}
      say:  {text: "Yes, please."}
    - id: bye
      end: true                    # no `when`: matches anything; must be last

steps:
  - send_audio: {file: book-thursday-4pm.wav, realtime: true}
  - converse: {max_turns: 6, until: tool.completed, timeout: 60s}
```

Semantics:

-   An agent turn ends when agent audio has been quiet after the last
    input (as `wait_quiet`) for the target's `turn_quiet` (default 1 s).
    How long an agent pauses between sentences is a property of the
    target (GPT-Live pauses up to 700 ms), so the scenario normally
    leaves it out; an explicit `quiet` on the step overrides it. The turn's text is the `agent.text`
    recorded since that input, joined; phrases match case-insensitively
    as substrings with whitespace collapsed.
-   The first reply whose `when` matches and whose `max` is not reached
    fires: `user.reply {id, turn, agent_text}` is recorded and `say` is
    sent, as audio (realtime) when the target has `audio.input` and the
    reply has a fixture, otherwise as text when it has `text.input`.
-   `converse` ends cleanly on an `end` reply, as soon as `until` occurs,
    or after `max_turns` (default 10) when no `until` is set. An agent turn
    that no reply matches is a FAIL that names the agent's text; reaching
    `max_turns` without `until`, or the timeout, is a FAIL.
-   Scenarios with a `user` block require `observe.agent_text`; targets
    without it SKIP. Transcribing agent audio for such targets, and replies
    that interrupt mid-turn, are deferred.

This is a lookup table, not control flow: the DSL rule below still holds.
Behaviour that needs more than first-match belongs in simulator code.

### DSL rule

Keep YAML declarative.

Do not add general:

``` text
if
else
for
while
arbitrary scripting
```

Complex user behavior belongs in simulator code/plugins.

------------------------------------------------------------------------

## 9. Target Configuration

Targets are independent of scenarios.

Example:

``` yaml
targets:

  staging:
    adapter: internal-realtime
    transport: websocket
    endpoint: ${STAGING_ENDPOINT}

  external-a:
    adapter: provider-a
    transport: websocket
    endpoint: ${PROVIDER_A_ENDPOINT}
    config:
      model: ${PROVIDER_A_MODEL}
      voice: ${PROVIDER_A_VOICE}

  local-asr:
    adapter: generic-asr-http
    transport: http
    endpoint: http://localhost:8080
```

Usage:

``` bash
rteval run scenarios/barge-in.yaml --target staging
```

or:

``` bash
rteval run scenarios/barge-in.yaml --target external-a
```

Same scenario; different target.

Credentials stay in environment variables or secret management, never in
scenarios.

------------------------------------------------------------------------

## 10. Transport Layer

Transport owns connectivity and raw data movement.

Initial transports:

``` text
HTTP
WebSocket
```

Later:

``` text
gRPC
WebRTC
```

Conceptually:

``` go
type Transport interface {
    Connect(ctx context.Context) error
    Send(ctx context.Context, payload []byte) error
    Receive() <-chan []byte
    Close() error
}
```

Transport does **not** know what `agent.audio.started` means.

### Resolution: no single Transport interface

Realtime WebSocket protocols mix text frames (JSON control) and binary
frames (audio). A `[]byte` channel loses that distinction, and HTTP
(request/response) does not fit `Connect/Send/Receive` at all.

-   `transport/websocket` exposes typed frames
    (`Frame{Type: Text|Binary, Data []byte}`).
-   `transport/http` exposes a small request/response client.
-   Adapters depend on the concrete transport package they need. There
    is no shared `Transport` interface in `core`.

------------------------------------------------------------------------

## 11. Target Adapter Layer

Adapters translate between canonical framework semantics and
target-specific protocols.

Conceptually:

``` go
type Adapter interface {
    Capabilities(ctx context.Context) (CapabilitySet, error)
    Open(ctx context.Context, cfg TargetConfig) (Session, error)
}
```

The adapter handles:

-   request/response translation;
-   target event translation;
-   codec negotiation;
-   target-specific lifecycle;
-   target-specific tool format;
-   model/voice configuration;
-   authentication wiring.

The adapter emits canonical stream items and timeline observations.

### Resolution: static capabilities and observation ownership

-   Adapters declare capabilities **statically** (`Capabilities()` with
    no connection). Runtime refinement is optional. This lets `matrix`
    and `--dry-run` decide RUN/SKIP without connecting.
-   The runner injects a `timeline.Recorder` into `Open()`. The adapter
    records only **target-reported** events; the runner records
    **client-observed** events. See §14.2 for the split.
-   A target may declare capabilities itself (`capabilities:` in the
    targets file) when its adapter cannot know them: the `external`
    adapter offers whatever its bridge does. Still static, still decided
    before connecting.

### External adapters (bridges)

`adapter: external` launches a **bridge** per session: a program in any
language that speaks the reference protocol (version 1) over JSON lines on
stdin/stdout and translates it to a service rteval has no Go adapter for.
The full specification is `docs/external-adapter.md`. In short:

-   `session.start` carries `protocol: 1`, the audio format, the target's
    config and the scenario's tools; `session.started` must echo the
    version and may list capabilities, which must cover the declared ones.
-   Audio is base64 PCM16 in `audio` messages; events use canonical names
    only; `agent.text` carries what the agent says; stderr becomes
    `bridge.log` in the artifact.
-   rteval stamps arrivals on its own clock and applies scenario faults to
    the stdio link, so bridges need no timing or fault code.
-   `rteval conform --target NAME` checks the handshake, capabilities,
    tolerance of unknown messages, a reply, canonical names and a clean
    exit; the goldens are the acceptance test. The example bridge
    (`python/examples/toy_agent_bridge.py`, standard library only) passes
    them in CI.

A bridge running as a service speaks the same messages over a WebSocket
with `adapter: canonical`.

### Important rule

Do not create giant transport-specific provider abstractions such as:

``` text
ProviderXWebSocketEverything
```

Keep transport and target semantics independently testable.

------------------------------------------------------------------------

## 12. Canonical Session and Stream Model

Conceptually:

``` go
type Session interface {
    Send(ctx context.Context, item StreamItem) error
    Receive() <-chan StreamItem
    Close() error
}
```

Canonical stream item families:

``` text
Audio
Text
Transcript
Translation
ToolCall
ToolResult
Control
Error
```

Examples:

``` text
Audio
- codec
- sample rate
- channels
- payload
- timing

Transcript
- partial/final
- text
- language

Control
- start
- commit
- cancel
- close
```

Keep the canonical model intentionally small.

Do not copy every provider feature into the core.

------------------------------------------------------------------------

## 13. Vendor-Specific Diagnostic Metadata

Vendor neutrality must not make debugging impossible.

Canonical records may preserve opaque adapter metadata:

``` json
{
  "kind": "event",
  "name": "agent.response.completed",
  "session_id": "s-123",
  "attributes": {
    "model_alias": "realtime-default"
  },
  "adapter": {
    "raw_event_type": "provider_specific_event",
    "raw_event_id": "evt_123"
  }
}
```

Rules:

-   core evaluators ignore `adapter`;
-   reports may display it for debugging;
-   adapter metadata must not determine generic pass/fail logic.

------------------------------------------------------------------------

## 14. Timeline Model

### 14.1 Spans

Examples:

``` text
session
interaction
vad
asr
translation
llm
tool
tts
```

Example:

``` json
{
  "kind": "span",
  "name": "tts",
  "session_id": "s-123",
  "interaction_id": "i-17",
  "span_id": "sp-9",
  "start_mono_ns": 1002300,
  "end_mono_ns": 1582300
}
```

### 14.2 Canonical events

Initial stable vocabulary:

``` text
session.created
session.connected
session.reconnected
session.closed

user.audio.started
user.audio.ended
user.text.sent
user.reply

vad.speech.started
vad.speech.ended
vad.eot

asr.partial
asr.final

translation.started
translation.completed

agent.response.started
agent.response.cancelled
agent.response.completed
agent.text

llm.started
llm.first_token
llm.completed

tool.requested
tool.started
tool.completed
tool.failed

tts.started
tts.first_audio
tts.completed

agent.audio.started
agent.audio.stopped

error
```

Not every target must emit every event.

#### Event ownership

Exactly one party records each event name, so adapters and the runner
never double-emit:

  Recorded by   Events
  ------------- ---------------------------------------------------------
  Runner        `session.*`, `user.*` (including `user.reply`),
                `agent.audio.started/stopped`,
                `tool.started/completed/failed`
  Adapter       `vad.*`, `asr.*`, `translation.*`, `agent.response.*`,
                `agent.text`, `llm.*`, `tool.requested`, `tts.*`, `error`

#### Definition of `agent.audio.started` / `agent.audio.stopped`

Both are **client observations** derived from received audio items on
the runner clock:

-   `agent.audio.started`: first agent audio item received since the
    session started or since the previous `agent.audio.stopped`.
-   `agent.audio.stopped`: recorded when either (a) an explicit
    end-of-audio control item arrives, or (b) no agent audio item has
    arrived for `silence_gap` (default 300 ms) after the last one. The
    timestamp is that of the **last received audio item**, not the
    detection time, so latency metrics do not depend on the gap.
-   The gap is deliberately short: the event means "audio stopped
    flowing", which is what barge-in latency needs. A real agent pauses
    between sentences, so one reply may yield several started/stopped
    pairs. Turn-level "the agent has finished" is expressed by the
    scenario with `wait_quiet: {duration: 1s, timeout: 30s}`.
-   Targets that stream silence continuously (full-duplex services)
    need an energy gate: with `output_vad_threshold` set, frames below
    that RMS level do not count as audio for these two events.

Barge-in latency is therefore
`agent.audio.stopped − user.audio.started` for the interrupting
utterance, measured entirely on the runner clock.

### 14.3 Samples

Examples:

-   CPU/RSS;
-   GPU utilization/VRAM;
-   queue depth;
-   active sessions;
-   RTT/jitter;
-   bandwidth;
-   sockets/file descriptors;
-   load-generator scheduler lag.

### 14.4 Media

Store media separately and correlate it with timeline offsets.

Typical artifacts:

-   original fixture;
-   actual transmitted audio when relevant;
-   output audio;
-   optional intermediate decoded audio.

------------------------------------------------------------------------

## 15. Time Semantics

Record both:

-   wall-clock time for correlation;
-   monotonic time for local latency.

Concretely, every timeline record carries:

``` text
t_ns    nanoseconds since the run's t0 (runner monotonic clock)
wall    RFC3339Nano wall time (correlation only)
```

`t0` is recorded once in `run.json`. Target-side timestamps, if a
provider reports them, are preserved only under `adapter` metadata and
are never used by core oracles.

Do not subtract arbitrary wall clocks across machines and call the
result latency.

Prefer trace/span correlation for distributed operations.

Examples:

``` text
TTS TTFA =
tts.first_audio - tts.started

LLM TTFT =
llm.first_token - llm.started

EOT latency =
agent.audio.started - vad.eot
```

Support eventually:

``` text
RealClock
VirtualClock
```

`VirtualClock` is for deterministic state-machine tests.

`RealClock` is mandatory for genuine realtime/load measurements.

------------------------------------------------------------------------

## 16. Oracle Model

An oracle answers:

> How do we know this scenario succeeded?

### Structural oracle

-   schema valid;
-   output exists;
-   audio decodes;
-   no error.

### Timeline oracle

-   event exists;
-   event ordering;
-   latency threshold;
-   cancellation behavior;
-   no stale audio after interruption.

#### Latency oracle matching semantics

``` yaml
latency:
  from: user.audio.started
  to: agent.audio.stopped
  lt: 300ms
  occurrence: latest   # first | latest | all | nth: N
```

1.  Select the `from` occurrence(s) per `occurrence` (default `first`).
2.  For each selected `from`, the matching `to` is the **first** `to`
    event recorded after it.
3.  `all` asserts every pair; a missing `to` for any selected `from` is
    a FAIL with reason `missing_to_event`.
4.  Optional `interaction_id: same` restricts the pair to the same
    interaction.

### State oracle

For action agents, inspect final world state whenever possible.

Example:

``` yaml
expected_state:
  calendar:
    date: 2026-09-25
    time: "16:00"
    matching_events: 1
```

State validation is preferable to judging whether the agent *said* it
succeeded.

### Reference oracle

-   WER;
-   CER;
-   translation references;
-   entity fidelity.

### Signal/audio oracle

-   valid format;
-   clipping;
-   corruption;
-   intelligibility;
-   speaker similarity;
-   duration/rate constraints.

### Semantic/model oracle

Use when deterministic state/reference evaluation is insufficient.

Model judges must be versioned and should not initially be the only
blocking correctness gate.

``` yaml
oracles:
  - judge:
      id: switched_city            # verdict metric: judge_switched_city (1/0)
      rubric: >
        After the user's correction, the agent talks about New York and
        does not carry on about San Francisco.
      blocking: false              # default: advisory
```

-   **The judge is a target.** The run chooses it with `--judge NAME`,
    a target in the targets file (typically `generic-text-http` against
    a chat endpoint, `temperature: 0`). Scenarios name no model. A paid
    judge needs `--paid`, like any paid target. The adapter must take
    and return text.
-   **What it reads** is the run's conversation from the timeline: each
    user input (the text sent, or a speech fixture's reference `.txt`,
    recorded as `text` on `user.audio.started`; otherwise `[audio]`)
    and the joined `agent.text` that follows it. The prompt is fixed and
    versioned in code (`judge-v1`). It asks for
    `{"verdict": "pass"|"fail", "score": 0..1, "reason": ...}`. An
    answer without that object is an ERROR for the oracle.
-   **Advisory by default.** Advisory oracle results are recorded and
    printed (`(advisory)`, counted as "advisory FAIL/ERROR to review" in
    the summary) but never change the scenario's outcome or exit code.
    `blocking: true` makes the verdict count; the goldens use none.
-   **Without `--judge`** a judge oracle SKIPs, so CI and the goldens stay
    free and deterministic.
-   **Replay is offline.** `replay` reuses the verdict stored in the
    artifact's `result.json` when its prompt hash matches. `replay --judge
    NAME` asks again: the way to check a new judge or prompt against old
    runs. `replay --scenario FILE` judges an old run with that scenario's
    current oracles (same scenario name; a warning if its steps changed),
    so a judge can be added after the fact.
-   **Identity.** Each verdict records the judge target, its model, the
    prompt version and `prompt_sha` (template plus rubric). Aggregates
    keep it per judge oracle, and `compare` warns when baseline and
    candidate were judged differently. Judge metrics are compared on
    their mean (the pass rate), not p95.

Deferred: majority over several judge samples, judging audio rather than
text, and human review.

### Human oracle

Preserve artifacts for later review of naturalness, awkward pauses,
emotion, interruption behavior, and conversation flow.

------------------------------------------------------------------------

## 17. Evaluation by Feature

### ASR

Measure:

-   WER;
-   CER;
-   entity error rate;
-   partial latency;
-   final latency;
-   transcript revisions/stability;
-   realtime factor.

Slice by:

-   language;
-   accent;
-   noise;
-   device;
-   codec;
-   sample rate;
-   speech speed;
-   code-switching;
-   overlapping speakers.

### TTS

Functional:

-   decodable;
-   expected codec/sample rate;
-   duration;
-   no corruption/clipping.

Realtime:

-   TTFA;
-   chunk gaps;
-   realtime factor.

Quality:

-   round-trip ASR intelligibility;
-   pronunciation;
-   speaker consistency;
-   prosody/naturalness.

### Translation

Measure:

-   semantic correctness;
-   reference metrics where useful;
-   latency;
-   streaming stability.

Explicitly test:

-   numbers;
-   currency;
-   names;
-   dates/times;
-   negation;
-   terminology;
-   code-switching.

### Voice/live agent

Measure:

-   EOT to first agent audio;
-   interruption detection;
-   agent stop latency;
-   false interruption;
-   premature EOT;
-   late EOT;
-   task success;
-   tool correctness;
-   duplicate action rate;
-   session failure rate;
-   long-session state correctness.

------------------------------------------------------------------------

## 18. Entity Fidelity

WER can be low while the result is operationally wrong.

Track separately:

``` text
names
phone numbers
addresses
emails
dates/times
currency
account/order IDs
URLs
domain-specific terms
```

Example:

``` text
Reference: Transfer $1,520.35 to account 493817.
Output:    Transfer $1,250.35 to account 493817.
```

This deserves a dedicated failure signal.

------------------------------------------------------------------------

## 19. Tool Abstraction

Tool evaluation must also be vendor-neutral.

Canonical tool observation:

``` json
{
  "name": "calendar.create",
  "arguments": {
    "date": "2026-09-25",
    "time": "16:00"
  }
}
```

Adapters translate between the canonical representation and:

-   provider function calling;
-   MCP;
-   REST;
-   gRPC;
-   internal RPC.

Canonical timeline:

``` text
tool.requested
tool.started
tool.completed
tool.failed
```

Useful assertions:

``` text
count(calendar.create) == 1
```

and final-state validation.

A timeout must not cause blind retries of non-idempotent actions whose
first execution may have succeeded.

------------------------------------------------------------------------

## 20. Turn-Taking and Full Duplex

Do not make `turn_id` mandatory.

Realtime conversations can overlap:

``` text
time ---------------------------------------------------->

User      ###########              #######
Agent              #################
                              ^
                          interruption
```

Prefer:

``` text
session_id
interaction_id
span_id
parent_span_id
```

`turn_id` may be derived or optional.

Golden cases should cover:

-   normal turns;
-   short/long utterances;
-   hesitation;
-   long pauses;
-   interruption;
-   simultaneous speech;
-   background speaker;
-   false VAD;
-   echo/self-listening;
-   whisper/shout;
-   rapid speech.

------------------------------------------------------------------------

## 21. Audio Strategy

Normalize ordinary fixtures internally to predictable PCM where useful,
while retaining original encoded fixtures for codec tests.

Typical baseline:

``` text
PCM16
mono
16 / 24 / 48 kHz
```

For a 16 kHz PCM16 mono realtime stream:

``` text
32,000 bytes/sec
20 ms frame = 640 bytes
```

The Go runner can pace frames directly.

Use an external media tool such as FFmpeg only for operations such as:

-   resampling;
-   codec conversion;
-   channel conversion;
-   controlled noise mixing;
-   inspection.

Do not build a custom DSP stack.

------------------------------------------------------------------------

## 22. Functional Runner vs Load Runner

Share:

-   scenario model;
-   target adapters;
-   session abstraction;
-   timeline schema;
-   evaluator definitions.

Do not require identical execution engines.

### Functional runner

Optimize for:

-   determinism;
-   complete artifacts;
-   exact assertions;
-   debugging.

### Load runner

Optimize for:

-   thousands of sessions;
-   low overhead;
-   aggregate metrics;
-   sampling.

------------------------------------------------------------------------

## 23. Load Profiles

Scenario:

``` text
what one user does
```

Load profile:

``` text
how many users do it and when
```

Example:

``` yaml
name: production-peak

users: 500
ramp_up: 5m
duration: 30m

mix:
  appointment-agent: 40%
  simple-question: 30%
  translation: 20%
  long-session: 10%
```

Later support distributions for:

-   utterance duration;
-   think/listen time;
-   arrival rate;
-   interruption probability.

------------------------------------------------------------------------

## 24. Realistic Capacity Model

Connected sessions alone are insufficient.

Track simultaneous states:

``` text
connected        1000
user speaking     120
agent speaking    160
ASR active        120
LLM active         80
TTS active        160
tool waiting       30
idle              610
```

This is much more meaningful for realtime AI capacity planning.

------------------------------------------------------------------------

## 25. Validate the Load Generator

The generator can become the bottleneck before the target.

Track generator:

-   CPU;
-   RAM;
-   network;
-   sockets;
-   event-loop/scheduler lag;
-   expected vs actual audio-send timestamps.

Example:

``` text
scheduled audio frame: 10.020 s
actual send:           10.183 s

scheduler lag:          163 ms
```

If scheduler lag exceeds a configured threshold, flag the test as
potentially invalid.

------------------------------------------------------------------------

## 26. Fault Injection

Composable fault categories:

``` text
NetworkFault
- latency
- jitter
- packet loss
- bandwidth
- disconnect

ServiceFault
- delay
- timeout
- error
- malformed response

ClientFault
- slow reader
- disconnect
- stop sending

ResourceFault
- CPU pressure
- GPU pressure
- memory pressure
```

Example:

``` yaml
faults:
  - network:
      latency: 200ms
      jitter: 50ms
      loss: 2%

  - service:
      target: tts
      delay: 500ms
```

Resolution: network and client faults are injected by the runner below
the adapter (the transports read a fault spec from the session context),
so every adapter gets them for free and the target cannot tell. Injected
latency is applied asynchronously so the generator's own pacing is not
disturbed. Service faults cannot be injected into a real target
portably; the mocks expose them as configuration.

Verify:

-   bounded queues;
-   backpressure;
-   cancellation;
-   resource cleanup;
-   retry correctness;
-   reconnect behavior.

------------------------------------------------------------------------

## 27. Network and Device Profiles

Network tests:

-   low/high latency;
-   jitter;
-   packet loss;
-   constrained bandwidth;
-   disconnect/reconnect;
-   network transitions.

Audio/device tests:

-   laptop mic;
-   headset;
-   speakerphone;
-   Bluetooth;
-   PSTN/8 kHz;
-   PCM;
-   Opus;
-   G.711;
-   echo;
-   reverberation;
-   traffic/office/TV/music noise.

Include changing conditions within one session.

------------------------------------------------------------------------

## 28. Load, Stress, and Soak

### Load

Expected production traffic against latency/reliability targets.

### Stress

Ramp until:

1.  comfortable region;
2.  saturation;
3.  controlled degradation/failure.

Desired overload behavior:

``` text
bounded queue
backpressure
429/503 or explicit rejection
resource recovery
```

Undesired:

``` text
OOM
process crash
unbounded queues
cascading timeout
stuck sessions
```

### Soak

Run realistic traffic for 8--24+ hours.

Watch:

-   RSS;
-   VRAM;
-   goroutines/threads;
-   FDs;
-   sockets;
-   queues;
-   session objects;
-   media buffers;
-   latency trends;
-   errors.

------------------------------------------------------------------------

## 29. Sampling

Do not capture every media frame under large load.

Suggested policy:

``` text
Functional:
100% timeline
100% traces
100% relevant media

Load:
100% aggregate metrics
sample detailed timelines
small media sample

Stress:
100% errors
100% aggregate metrics
sample successful sessions
```

Prefer retaining complete artifacts for failed/anomalous sessions.

------------------------------------------------------------------------

## 30. Record and Replay

Record/replay is foundational.

Example:

``` text
runs/
└── 01KXYZ.../
    ├── run.json
    ├── timeline.jsonl
    ├── metrics.json
    ├── media/
    │   ├── input.wav
    │   └── output.opus
    ├── traces.json
    └── report.html
```

Workflow:

``` text
failure
   |
sanitize if required
   |
portable artifact
   |
replay/debug
   |
golden regression scenario
```

JSONL is recommended for V1 timeline storage because it is inspectable,
streamable, and preserves partial output after crashes.

Parquet can be added later as an export/analysis format.

No database is required initially.

------------------------------------------------------------------------

## 31. Observability

Use OpenTelemetry for correlation with the system under test, but do not
make OTel the canonical test representation.

``` text
Evaluation Timeline            Production Traces
        |                             |
        +---------- correlation ------+
```

Preserve identifiers such as:

``` text
trace_id
span_id
request_id
```

The evaluation framework generates and consumes telemetry; it does not
become the production telemetry backend.

------------------------------------------------------------------------

## 32. Metrics

Canonical metrics should be provider-neutral.

Examples:

``` text
eot_latency_ms
tts_ttfa_ms
asr_final_latency_ms
barge_in_latency_ms
session_duration_ms
scheduler_lag_ms
session_failure_rate
entity_error_rate
```

At completion:

``` json
{
  "eot_latency_ms": {
    "p50": 312,
    "p95": 583,
    "p99": 811
  }
}
```

Prometheus export can be available for long-running tests, but
Prometheus must not be required to execute a test.

------------------------------------------------------------------------

## 33. Go/Python Technology Stack

### Go owns execution and measurement

Use Go for:

-   CLI;
-   scenario parsing;
-   functional runner;
-   load runner;
-   transports;
-   adapters;
-   audio pacing;
-   cancellation;
-   fault injection;
-   timeline recording;
-   deterministic assertions;
-   metrics aggregation;
-   artifact generation.

Why:

-   excellent concurrency;
-   strong networking ecosystem;
-   efficient long-lived sessions;
-   single deployable binary;
-   suitable for HTTP/WS/gRPC/WebRTC;
-   easy resource profiling.

### Python owns specialized ML/quality evaluation

Use Python for:

-   WER/CER libraries if preferable;
-   translation metrics;
-   audio ML metrics;
-   speaker similarity;
-   model-based evaluation;
-   specialized scientific tooling.

Do not embed Python in Go.

Initial integration:

``` text
Go runner
   |
   +---- subprocess ----> Python evaluator
   |
   <---- structured JSON result
```

Only introduce a long-running evaluator service if throughput later
justifies it.

Subprocess protocol (versioned):

``` text
stdin : {"protocol": 1, "evaluator": "asr.wer", "input": {...}}
stdout: {"protocol": 1, "evaluator": "asr.wer", "version": "0.3.0",
         "result": {...}} | {"protocol": 1, "error": "..."}
```

The evaluator's own `version` is copied into the run's execution
identity (§37).

WER/CER/entity fidelity are implemented in Go (Levenshtein is trivial);
Python is reserved for metrics that genuinely need the ML ecosystem.
Model judges are not Python evaluators: a judge is one HTTP call to a
model, made through a judge target (§16), so endpoints, keys, paid
gating and redaction reuse the target machinery.

------------------------------------------------------------------------

## 34. Recommended Transport Libraries

### HTTP

Go standard `net/http`.

### WebSocket

Use a modern context-friendly Go WebSocket library.

### gRPC

Use standard Go gRPC tooling when required.

### WebRTC

Use Pion when WebRTC support is added.

WebRTC should not block V0.

Suggested transport sequence:

``` text
V0: WebSocket
V1: HTTP + WebSocket
V2: gRPC as needed
V3: WebRTC
```

------------------------------------------------------------------------

## 35. Adapter Extensibility

Initially compile adapters into the binary.

Later, if external/private adapters are needed, support an external
adapter process with a stable protocol.

Avoid Go `.so` plugin loading as the primary extension mechanism because
deployment and version compatibility are unnecessarily difficult.

Model (implemented, §11 "External adapters"):

``` text
rteval
  |
  +-- built-in adapters
  |
  +-- external adapter process (a bridge, one per session)
          |
       stdio, JSON lines
```

------------------------------------------------------------------------

## 36. Matrix Testing

Vendor neutrality should make comparison natural.

Example:

``` bash
rteval matrix scenarios/realtime/ \
  --targets staging,external-a,external-b
```

Result semantics:

``` text
PASS
FAIL
SKIP (unsupported capability)
ERROR (test infrastructure/target execution failure)
```

CLI exit codes for CI:

``` text
0  all executed scenarios PASS (SKIP does not fail the run)
1  at least one FAIL
2  at least one ERROR (infrastructure), regardless of FAIL
3  usage / configuration error
```

Report metrics independently.

Example:

  Target       EOT p95   Barge-in p95   Task success
  ---------- --------- -------------- --------------
  Target A      620 ms         185 ms          97.2%
  Target B      580 ms         210 ms          97.8%
  Target C      710 ms         170 ms          96.9%

The framework reports observations; it does not need to produce an
overall winner.

### 36.1 Benchmarks: repeatable, comparable latency

A matrix answers "does each target pass"; a **benchmark** answers "how
fast is each target, and is the difference real". Latency is measured on
the client clock from canonical events, so it is already vendor-neutral.
What makes figures hard to repeat or compare is everything around that
measurement, and a benchmark file pins it down:

``` yaml
version: v1
name: voice-agent-latency
scenarios: [../scenarios/golden/basic-conversation.yaml, ../scenarios/golden/barge-in-basic.yaml]
repeat: 10          # measured sessions per scenario per target
warmup: 1           # per target, run first and discarded (DNS, TLS, cold service)
order: interleaved  # each round runs every target once, seeded shuffle; or sequential
seed: 7             # the interleaving and the bootstrap are repeatable
min_effect: 20ms    # smaller median differences are "not distinguishable"
measure:
  output_vad: 0.01  # one agent-audio silence threshold for every target
  # silence_gap: 300ms
```

``` bash
rteval bench benchmarks/voice-agent-latency.yaml --targets a,b,c [--paid]
```

- **Identity.** The benchmark's sha256 covers the benchmark file, every
  scenario file and every fixture they send (content only, not paths).
  `bench.json` records it with the rteval version, the client host and
  platform, the time window, the run order, and each target's
  redacted configuration.
- **Order.** Running all of target A and then all of B turns drift
  (network, service load, time of day) into a difference between
  targets. Interleaving spreads it evenly.
- **Measurement settings.** `measure:` overrides the target's own
  `output_vad_threshold` and `silence_gap`, because they decide when
  `agent.audio.started/stopped` are recorded. Where they still differ
  across targets, the report says so.
- **Breakdown.** Response latency includes the target's end-of-turn
  detection, which is a setting, not speed. For the first user turn the
  bench derives, from the timeline: `eot_detection_ms` (user turn end →
  the `vad.eot` the reply answered), `generation_ms` (that `vad.eot` →
  first agent audio), `first_text_ms` (→ first `agent.text`) and
  `connect_ms` (`session.created` → `session.connected`). Targets that do
  not report `vad.eot` get no split; nothing is estimated. A negative
  `eot_detection_ms` means the target decided end of turn during the
  fixture's trailing silence.
- **Network.** Before the sessions, a TCP connect probe samples each
  endpoint (5 connects): the network share of every figure. External
  bridges have no endpoint and get none.
- **Statistics.** Per metric and target: n, median with a 95% percentile
  bootstrap interval, p95, min and max. Every target is compared with
  the first one listed (the reference): the median difference with its
  bootstrap interval, and a verdict, *faster*/*slower* only when the
  interval excludes 0 **and** the difference is at least `min_effect`,
  otherwise *not distinguishable* (*too few runs* under 3 per side). At
  n=10, p95 is close to the maximum; it is reported, not tested.
- **Validity.** ERROR sessions are excluded from the figures, and a
  session whose generator pacing lag p95 exceeds 50 ms (§25) marks the
  benchmark suspect; either gives exit code 2. FAIL outcomes do not:
  a barge-in that misses its budget is still a valid measurement.
- **Over time.** `bench.json` keeps the raw values. `compare` on two
  benchmark runs tests medians (a change must exceed the tolerance and
  be distinguishable), and warns when the benchmark hash, a target's
  measurement settings or the client host differ.

Not covered: shaping the network identically for every target (needs
WebRTC or an external shaper, V5), server-side timing.

------------------------------------------------------------------------

## 37. Baselines and Regression

Record execution identity:

``` text
target adapter version
target configuration hash
gateway revision
ASR model/version
translation model/version
LLM model/version
TTS model/version
VAD version
prompt hash
tool schema version
scenario version
evaluator version
```

Compare baseline vs candidate across independent metrics:

``` text
WER
CER
entity error rate
EOT p50/p95/p99
TTS TTFA
barge-in latency
task success
tool failures
session failures
cost
CPU/GPU
```

------------------------------------------------------------------------

## 38. Cost

Capture:

-   provider/API cost;
-   token usage;
-   audio duration;
-   GPU-seconds;
-   CPU-seconds where useful.

Report:

``` text
cost/minute
cost/interaction
cost/session
cost/successful-task
```

Cost per successful task is particularly useful because cheap but
unreliable configurations should not look artificially attractive.

------------------------------------------------------------------------

## 39. Security and Adversarial Scenarios

Include:

-   background audio instructions;
-   replayed/recorded speech;
-   ASR prompt injection;
-   tool-output injection;
-   translated injection;
-   confirmation bypass attempts;
-   cross-user resource access;
-   expired/revoked authorization;
-   reconnect with invalid identity.

Maintain provenance between:

``` text
system
user
tool
external content
```

throughout the timeline.

------------------------------------------------------------------------

## 40. Golden Scenarios

Start with approximately 30--50 high-value deterministic scenarios.

Core set:

``` text
basic-asr
basic-tts
basic-translation
basic-conversation
barge-in
long-pause
premature-eot
late-eot
tool-success
tool-timeout
duplicate-prevention
reconnect
language-switch
code-switching
echo
background-speaker
long-session
```

Golden scenarios matter more initially than a massive corpus.

------------------------------------------------------------------------

## 41. Test Tiers

  Tier     Typical runtime Purpose
  ------ ----------------- -----------------------------------
  L0               \<1 min unit/protocol/schema
  L1               \<5 min golden deterministic scenarios
  L2            10--30 min speech/translation quality corpus
  L3            30--60 min load/capacity
  L4                 hours stress/soak/chaos
  L5             scheduled target/model/provider matrix

PR gating should rely primarily on deterministic L0/L1 tests.

------------------------------------------------------------------------

## 42. CLI

Core commands:

``` bash
rteval run scenario.yaml --target staging
```

``` bash
rteval eval scenarios/asr/ --target local-asr
```

``` bash
rteval load scenarios/live-agent.yaml \
  --target staging \
  --users 500 \
  --duration 30m
```

``` bash
rteval matrix scenarios/realtime/ \
  --targets staging,external-a,external-b
```

``` bash
rteval bench benchmarks/voice-agent-latency.yaml \
  --targets external-a,external-b
```

``` bash
rteval compare \
  --baseline run-a \
  --candidate run-b
```

``` bash
rteval replay runs/01KXYZ...
```

``` bash
rteval run scenarios/golden/dialog --target staging --judge judge-openai --paid
rteval replay runs/01KXYZ... --judge judge-openai --paid   # re-judge an old run
rteval replay runs/01KXYZ... --scenario scenario.yaml      # with today's oracles
```

``` bash
rteval report runs/bench-voice-agent-latency-...   # self-contained HTML page
```

The CLI should print useful immediate results and always produce
machine-readable artifacts; `report` renders any of them (benchmark,
summary, matrix, load, run) as one offline HTML page for people.

------------------------------------------------------------------------

## 43. Repository Structure

Recommended Go-first layout:

``` text
rteval/                       module github.com/tendant/rteval
├── cmd/
│   └── rteval/
│
├── core/                     no imports outside core + stdlib + yaml
│   ├── scenario/
│   ├── capability/
│   ├── session/
│   ├── stream/
│   ├── timeline/
│   ├── oracle/
│   └── result/
│
├── transport/
│   ├── http/
│   └── websocket/
│
├── adapter/
│   ├── canonical/            speaks the in-repo reference protocol
│   └── <provider>/           one directory per real target
│
├── testtarget/               in-repo mock live-agent server (§44)
│
├── runner/
│   ├── functional/
│   └── load/
│
├── evaluator/                Go evaluators
│   ├── assertion/
│   ├── latency/
│   ├── state/
│   ├── asr/
│   ├── translation/
│   └── audio/
│
├── python/                   Python evaluators (subprocess, §33)
│
├── fault/
├── artifact/
├── scenarios/
│   └── golden/
├── fixtures/                 generated by ffmpeg, see fixtures/Makefile
└── docs/
```

The §6 dependency direction is enforced by an L0 test
(`core/deps_test.go`) that inspects `go list -deps` and fails if `core`
transitively imports `adapter`, `transport`, `runner`, or `evaluator`.

Add gRPC, WebRTC, external adapters, simulators, and advanced evaluators
only as required.

------------------------------------------------------------------------

## 44. Implementation Plan

### V0 --- Prove the architecture

Build:

``` text
YAML Scenario
   ->
Capability Check
   ->
Functional Runner
   ->
WebSocket Transport
   ->
One Target Adapter
   ->
Canonical Session
   ->
Timeline Recorder
   ->
Deterministic Oracle
   ->
JSONL Artifact
```

Use one real live-agent barge-in scenario.

#### Resolution: the V0 target is an in-repo mock

V0 ships `testtarget/`, a Go WebSocket server that simulates a live
agent: server-side VAD on incoming PCM, paced agent audio output,
cancel-on-speech, and configurable latencies and fault knobs. It speaks
the "canonical" reference protocol consumed by `adapter/canonical`.

Rationale:

-   L0/L1 are hermetic and CI-able with no credentials;
-   oracle failures can be provoked deterministically (raise the mock's
    stop latency and the barge-in oracle must FAIL);
-   one adapter cannot prove vendor neutrality; the mock plus one real
    adapter (V0 step M6) can.

Scheduler-lag **measurement** (§25) is included in V0 because audio
pacing is the first thing that breaks; thresholds/invalidation stay in
V2.

The second (real) adapter is OpenAI's GPT-Live WebSocket API. It reports
no VAD or response-lifecycle events, which is exactly why it was chosen:
it proves that barge-in and turn latency can be measured from
client-observed events alone. Two introspection capabilities,
`observe.vad` and `observe.response`, gate scenarios that assert on
target-reported lifecycle events (see §7).

V0 acceptance:

1.  load scenario;
2.  load target independently;
3.  capability-check target;
4.  open WebSocket session;
5.  replay deterministic audio at realtime speed;
6.  receive realtime output;
7.  capture input/output media;
8.  create canonical timeline;
9.  measure interruption latency;
10. assert cancellation behavior;
11. save portable artifact;
12. replay/debug the artifact;
13. run the same scenario unchanged against a second (real) adapter.

Crucially, the scenario must contain **no target/vendor-specific
fields**.

### V1 --- Speech evaluation

Add:

-   HTTP transport;
-   ASR WER/CER;
-   entity fidelity;
-   TTS validation;
-   translation evaluation;
-   TTFA/EOT metrics;
-   media transformations.

### V2 --- Load

Add:

-   dedicated load runner;
-   virtual sessions;
-   ramp profiles;
-   scenario mixes;
-   aggregate percentiles;
-   server metrics;
-   generator scheduler-lag validation.

### V3 --- Faults

Add:

-   latency/jitter/loss;
-   slow readers;
-   disconnect/reconnect;
-   target service delay/failure;
-   cancellation propagation;
-   overload/backpressure tests.

### V4 --- Agent evaluation

Add:

-   richer state oracles;
-   tool assertions;
-   multi-turn corrections;
-   deterministic user simulators;
-   optional semantic/model judges.

### V5 --- Replay and advanced ecosystem

Add:

-   sanitized production import;
-   automatic regression promotion;
-   external adapter protocol;
-   WebRTC;
-   LLM-driven user simulation;
-   human review UI;
-   large target/model matrices.

------------------------------------------------------------------------

## 45. Final Review

The design is ready to implement if the team preserves a few hard
boundaries.

### Most important decisions

**1. Vendor neutrality belongs in the core model.**\
No provider-specific event, model, request format, or SDK type should
leak into scenarios, timelines, or generic evaluators.

**2. The timeline, not the provider response, is the canonical
observation.**\
This allows the same evaluator to work across internal and external
targets.

**3. Capability negotiation avoids lowest-common-denominator design.**\
Targets can differ significantly while scenarios remain portable.

**4. Adapters translate semantics; transports move data.**\
Do not merge these responsibilities.

**5. Final-state oracles are critical for action agents.**\
A correct spoken response is not proof that the correct action occurred
exactly once.

**6. Go should own realtime execution. Python should own specialized ML
evaluation.**\
This keeps the realtime path efficient without giving up the mature
ML/audio ecosystem.

**7. Record/replay is part of the foundation.**\
A failed realtime interaction that cannot be reproduced is far harder to
fix.

**8. Build deterministic testing before simulation.**\
LLM users and LLM judges can be added later without becoming the
foundation of correctness.

**9. Validate the load generator itself.**\
Otherwise generator saturation can be mistaken for target saturation.

**10. Do not overbuild V0.**\
One portable barge-in scenario running against one adapter, producing a
canonical replayable timeline and deterministic assertions, is enough to
validate the architecture.

### Final architecture rule

> **Scenarios describe behavior. Targets provide capabilities. Adapters
> translate semantics. Transports move data. Sessions carry canonical
> streams. Timelines record reality. Oracles determine correctness. Load
> profiles determine scale.**

If those boundaries remain intact, the framework can grow from ASR/TTS
testing into a general realtime AI interaction evaluation system without
becoming tied to any provider or protocol.
