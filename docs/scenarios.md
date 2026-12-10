# Writing scenarios

A scenario is one YAML file: what the simulated user does, and how to
judge what the agent did. It names no service, so the same file runs
against every target that has the capabilities it asks for. Every test
in this repository is one: `rteval list` shows the built-in ones, and
`rteval init --scenarios` copies them out to read and change.

This is the complete reference. A test (`scenarios/docs_test.go`) fails
when a step, check, event or capability is missing from it.

- [A first scenario](#a-first-scenario)
- [Top-level fields](#top-level-fields)
- [Capabilities](#capabilities)
- [Steps](#steps)
- [Checks (oracles)](#checks-oracles)
- [Events](#events)
- [Spoken text](#spoken-text)
- [A simulated user](#a-simulated-user)
- [Tools](#tools)
- [Faults](#faults)
- [Running and debugging](#running-and-debugging)

## A first scenario

```yaml
version: v1
name: weather-answer
behavior: Answers within 2 s of the user finishing
description: >-
  The user asks about the weather in San Francisco. A good agent starts
  answering within 2 s of the user finishing.
requires:
  all: [audio.input, audio.output, agent.realtime]

steps:
  - send_audio: {say: "What is the weather like in San Francisco today?", realtime: true}
  - wait_for:   {event: agent.audio.started, timeout: 6s}
  - wait_quiet: {duration: 1s, timeout: 30s}                         # the answer is over

oracles:
  - latency:
      label: The agent started answering within 2 s
      from: user.audio.ended
      to: agent.audio.started
      lt: 2s
      metric: response_latency_ms
  - no_error
```

Run it with `rteval run my-scenario.yaml --target mock` (free, after
`rteval mock &`), then against a real target with `--paid`. The user's
line is text: rteval speaks it with Piper on first use (see [Spoken
text](#spoken-text)). To send a recording instead, write
`file: ../fixtures/weather-sf.wav`.

The steps run in order. When they finish, every check is evaluated
against the recording of the session, called the timeline. The scenario
PASSes when every check passes. It FAILs when one fails, SKIPs when the
target lacks a required capability (or a judge has no `--judge`), and
is an ERROR when the run itself went wrong.

Rules the parser enforces:

- Only canonical event names are allowed (`agent.audio.started`, never a
  vendor's `response.audio.delta`).
- The keys `endpoint`, `url`, `api_key`, `apikey`, `token`, `secret`,
  `model`, `voice`, `provider` and `adapter` are refused anywhere in the
  file: they configure a target, and belong in `targets.yaml`.
- Durations are Go-style: `300ms`, `1.5s`, `2m`.

## Top-level fields

| field | required | what it is |
|---|---|---|
| `version` | yes | always `v1` |
| `name` | yes | the scenario's name in reports and on the command line |
| `behavior` | no | the good behaviour in a few words ("Stops within 300 ms when interrupted"); reports and `rteval list` show it |
| `description` | no | what it tests, and what the good and the problem behaviour look like |
| `tags` | no | free-form labels |
| `requires` | yes | the capabilities a target needs ([below](#capabilities)); without them the scenario SKIPs |
| `steps` | yes | what happens, in order ([Steps](#steps)) |
| `oracles` | no | the checks ([Checks](#checks-oracles)) |
| `variant_of` | no | names the task this scenario is one condition of. The `hearing-clean`, `hearing-phone` and `hearing-noisy` scenarios are all `variant_of: hearing-details`, and reports score them together: a check counts only when it held in every variant |
| `instructions` | no | the agent's policy for this scenario ("read the booking back before acting"); adapters that take instructions add them to the target's own |
| `user` | no | the simulated user a `converse` step plays ([A simulated user](#a-simulated-user)) |
| `tools` | no | tools the runner offers and answers ([Tools](#tools)) |
| `faults` | no | network or client faults for the whole session ([Faults](#faults)) |

## Capabilities

`requires` takes `all` (each one needed) and `any` (at least one):

```yaml
requires:
  all: [audio.input, audio.output, agent.realtime, agent.interruption]
  any: [observe.vad, observe.response]
```

| capability | the target… |
|---|---|
| `audio.input` | takes audio |
| `audio.output` | speaks |
| `text.input` | takes text |
| `text.output` | answers in text |
| `asr.batch` | transcribes a whole recording |
| `asr.streaming` | transcribes as audio streams in |
| `tts.batch` | synthesises a whole text |
| `tts.streaming` | synthesises as text streams in |
| `translation.text` | translates text |
| `translation.speech` | translates speech |
| `agent.realtime` | is a live conversational agent |
| `agent.interruption` | can be interrupted while speaking |
| `agent.tools` | calls tools (or delegates to a backend that does) |
| `observe.vad` | reports its voice activity detection (`vad.*` events) |
| `observe.response` | reports its response lifecycle (`agent.response.*` events) |
| `observe.agent_text` | reports what the agent says as text (`agent.text`); a simulated user and a judge need it |
| `transport.http` | is reached over HTTP |
| `transport.websocket` | is reached over a WebSocket |
| `transport.webrtc` | is reached over WebRTC |
| `transport.grpc` | is reached over gRPC |

Require `observe.vad` or `observe.response` before checking `vad.*` or
`agent.response.*` events. Many services report neither, and the
`user.*` and `agent.audio.*` events the runner records itself work
everywhere.

## Steps

Each step is a single-key map (`- wait_for: {...}`), except `commit`,
which is a bare word, and `sleep`, which takes a duration.

### `send_audio`

Streams speech to the target: a WAV fixture, or text that a voice
speaks (see [Spoken text](#spoken-text)). The runner records
`user.audio.started` and `user.audio.ended` around it.

```yaml
- send_audio:
    file: ../fixtures/history-sf.wav   # a recording, relative to the scenario file
    # say: Tell me about the history of San Francisco.   # or text to speak: one of file or say
    realtime: true                     # pace at speaking speed (what a live agent needs)
    frame: 20ms                        # pacing frame size (default 20ms)
    transform:                         # optional: degrade the audio first, in this order
      sample_rate: 8000                # resample (>= 8000 Hz)
      codec: g711u                     # round-trip through a phone codec
      snr_db: 10                       # mix white noise at this signal-to-noise ratio (-20..60)
      seed: 1                          # the noise's seed (default 1)
      noise_tail: 3s                   # keep the noise going after the speech (needs snr_db)
```

Fixtures are 16-bit PCM WAV. `fixtures/Makefile` shows how the built-in
ones are made (Piper TTS, trimmed, 16 kHz). With `noise_tail`,
`user.audio.ended` still marks the end of the speech, not of the noise.

### `send_text`

Sends a text message, for targets that take text.

```yaml
- send_text: {text: "Book a dentist appointment on September 25th at 4 PM."}
```

### `commit`

Tells the target the input is complete: batch targets (an HTTP
transcriber) process on commit. Live agents that detect the end of the
turn themselves ignore it.

```yaml
- commit
```

### `wait_for`

Waits until an event is recorded after this step began. If the timeout
passes first, the scenario FAILs.

```yaml
- wait_for:
    event: agent.audio.started   # a canonical event name
    timeout: 6s                  # required
    count: 2                     # wait for the 2nd occurrence since the step began (default 1)
```

### `wait_quiet`

Waits until the agent has spoken since the last input and then been
silent for `duration`. This is "the agent has finished its turn".
`agent.audio.stopped` is different: it fires at every pause between
sentences.

```yaml
- wait_quiet:
    duration: 1500ms   # required: the silence that ends the turn
    timeout: 30s       # required
```

Pick a duration longer than the agent's pauses between sentences
(GPT-Live pauses up to 700 ms). When the agent delegates to the runner's
backend (GPT-Live with tools), the turn is not over while the backend
works, nor until the agent starts saying the backend's answer (5 s at
most).

### `sleep`

Waits a fixed time: to interrupt 500 ms into an answer, for example.

```yaml
- sleep: 500ms
```

### `converse`

Hands the turns to the scenario's [simulated user](#a-simulated-user).
After each agent turn, the user says the first reply that matches the
agent's words. The conversation ends when:

- a reply with `end: true` is said;
- the `until` event occurs;
- `max_turns` is reached (a FAIL when `until` is set and has not occurred);
- an agent turn matches no reply (a FAIL, with the agent's words in the reason);
- the timeout passes (a FAIL).

```yaml
- converse:
    timeout: 120s            # required: bounds the whole conversation
    max_turns: 4             # agent turns answered (default 10)
    until: tool.completed    # optional: end as soon as this event occurs
    quiet: 1500ms            # optional: the silence that ends an agent turn
```

Without `quiet`, a turn ends after the target's `turn_quiet` (set in
`targets.yaml`; 1.5 s for GPT-Live), so the scenario does not have to know
how long a given agent pauses. The target must report the agent's words:
require `observe.agent_text`.

## Checks (oracles)

Each check is a single-key map (`- latency: {...}`), or a bare word when
it takes no parameters (`- no_error`). Every check also takes `label:`:
its expectation in plain words. `rteval run` prints it in place of the
check's technical name (`-v` shows both), and the HTML report shows it
beside the result.

```yaml
- no_error:
    label: The target reported no errors
```

### Timing

#### `latency`

The time from one event to the next occurrence of another. It FAILs when
the time is over the threshold. A latency with no `to` event is still
reported, as "at least" the time to the end of the recording, so a
benchmark can count an agent that never answered.

```yaml
- latency:
    from: user.audio.started
    to: agent.audio.stopped
    lt: 300ms                   # or lte
    occurrence: latest          # which from-event: first (default) | latest | all | nth
    nth: 2                      # with occurrence: nth
    metric: barge_in_latency_ms # name it in metrics.json and benchmark tables
```

Common pairs:

| measures | from | to |
|---|---|---|
| response latency | `user.audio.ended` | `agent.audio.started` |
| barge-in (how fast the agent stops) | `user.audio.started` (`occurrence: latest`) | `agent.audio.stopped` |
| end-of-turn detection | `user.audio.ended` | `vad.eot` (needs `observe.vad`) |

#### `agent_speech`

How long the agent kept talking in a window after an event. Use it to
check that the agent talks through a backchannel ("uh-huh") or a cough
instead of stopping.

```yaml
- agent_speech:
    after: user.audio.started   # the backchannel
    occurrence: latest          # first (default) | latest | nth
    nth: 2                      # with occurrence: nth
    window: 3s
    gte: 2s                     # PASS when it spoke at least this long
    max_gap: 700ms              # default; a longer silence ends the answer
    metric: talk_after_backchannel_ms
```

Only the answer playing at the event counts: pauses between its sentences
cost only their own length. A new answer started after stopping (replying
to the "uh-huh") is not counted.

### Events

#### `no_error`

PASSes when no `error` event was recorded.

#### `event_exists`

PASSes when the event occurred at least once.

```yaml
- event_exists: {event: asr.final}
```

#### `count`

Counts occurrences of an event, optionally only those with given
attributes, or only within a window.

```yaml
- count: {event: tool.requested, eq: 1}                 # eq | min | max
- count: {event: user.reply, eq: 1, attrs: {id: correct_time}}
- count:
    label: The agent did not talk while the user was speaking
    event: agent.audio.started
    eq: 0
    between: {from: user.audio.started, to: user.audio.ended}
```

`attrs` values are compared as text, so `turn: 2` matches 2 or "2".
`between` counts events after the first `from` and before the first `to`
after it (or the end of the recording).

#### `event_order`

The events occurred in this order (not necessarily one right after
another). A repeated name means a later occurrence.

```yaml
- event_order:
    events: [user.audio.started, agent.audio.started, user.audio.started, agent.audio.stopped]
```

### Text and transcripts

These read the `text` of an event: by default the latest `asr.final`,
or every occurrence joined with `source: concat`. Name another event, such
as `translation.completed` or `agent.text`, with `event:`.

#### `wer` and `cer`

Word or character error rate against a reference. Both texts are
normalised first: case, punctuation, and "p.m." versus "PM".

```yaml
- wer: {reference: "Tell me about the history of San Francisco.", lt: 0.1}   # or lte
- cer: {reference: "...", lte: 0.05, metric: cer_noisy}
```

#### `entities`

Each expected entity (a number, an ID, an amount) appears in the text as
a contiguous run of letters and digits. This catches the case WER misses,
a low error rate with the wrong account number.

```yaml
- entities: {expect: ["$1,520.35", "493817"], max_missing: 0}
```

#### `text_match`

The text equals or contains an expected string. It reads
`translation.completed` by default.

```yaml
- text_match:
    expect: "Wo ist der Bahnhof?"
    mode: normalized        # normalized (default: case and punctuation ignored) | exact | contains
    event: translation.completed
    source: latest          # latest | concat
```

#### `transcript`

Shows the text a target produced in the report. It PASSes when the event
exists; with `optional: true` it never fails.

```yaml
- transcript: {event: agent.text, optional: true}
```

### Audio

#### `audio`

Checks a recorded audio file, by default the agent's `output.wav`. It
always reports duration, sample rate, loudness, clipping and leading
silence; every limit is optional.

```yaml
- audio:
    file: output.wav           # in the run's media directory
    min_duration: 500ms
    max_duration: 20s
    sample_rate: 24000
    channels: 1
    min_rms: 0.01              # not silent
    max_clipping: 0.001        # fraction of samples at full scale
    max_leading_silence: 1s
    silence_threshold: 0.005   # the RMS below which a 20 ms frame is silent
```

### Tools and actions

What the agent said is no proof that it acted, or acted exactly once.
These two checks are.

#### `tool_calls`

Counts the agent's calls to a tool and checks the last call's arguments.

```yaml
- tool_calls:
    name: calendar.create
    eq: 1                                  # or min / max; default min 1
    arguments: {date: "2026-09-25", time: "15:00"}   # must be among the last call's arguments
```

#### `state`

Checks the final state the runner kept as it answered the tools
(`state.json` in the run). Point at a value with a JSON pointer.

```yaml
- state: {pointer: /calls/0/arguments/time, equals: "15:00"}
- state: {pointer: /counts/calendar.create, equals: 1}
- state: {pointer: /calls, length: 1}
- state: {expect: {counts: {calendar.create: 1}}}   # a subset of the whole state
```

### Judgement

#### `judge`

A model reads the conversation (the user's inputs and the agent's words)
and answers a rubric. Use it for what phrase matching cannot see:
whether the answer after an interruption was really about the new topic,
for example.

```yaml
- judge:
    id: followed_interruption     # names the verdict, and its metric judge_<id>
    blocking: true                # default false: advisory, shown but not deciding
    rubric: >
      Pass if the agent's answer after the interruption is about the
      history of New York and does not go on with San Francisco.
```

The scenario does not choose the model: the run does, with
`--judge <target>` (for example `--judge judge-openai`). Without
`--judge`, the check SKIPs, and so does a scenario with a blocking judge.
`rteval replay` reuses a stored verdict when the rubric is unchanged.
Prefer a deterministic check when one can decide.

## Events

The runner records these on every target:

| event | when |
|---|---|
| `session.created` | the session object exists |
| `session.connected` | the connection is open |
| `session.reconnected` | it reconnected |
| `session.closed` | it closed |
| `user.audio.started` | a `send_audio` began (attrs `file`, `text`, `duration_ms`) |
| `user.audio.ended` | it finished |
| `user.text.sent` | a `send_text` was sent |
| `user.reply` | the simulated user chose a reply (attrs `id`, `turn`, `agent_text`) |
| `agent.audio.started` | agent audio began, after at least the target's silence gap |
| `agent.audio.stopped` | agent audio stopped (the last frame received) |
| `tool.started` | the runner began answering a tool call |
| `tool.completed` | it answered |
| `tool.failed` | it answered with the scenario's `error` |
| `delegation.answered` | the runner's backend sent a delegating agent its answer to say |
| `error` | the target or the runner reported an error (attrs `code`, `message`) |

The target's adapter records these when the target reports them:

| event | when |
|---|---|
| `vad.speech.started` | the target heard the user start (`observe.vad`) |
| `vad.speech.ended` | the target heard the user stop |
| `vad.eot` | the target decided the user's turn is over |
| `asr.partial` | a partial transcript (attr `text`) |
| `asr.final` | a final transcript (attr `text`) |
| `translation.started` | a translation began |
| `translation.completed` | a translation is done (attr `text`) |
| `agent.response.started` | the agent began a response (`observe.response`) |
| `agent.response.cancelled` | it cancelled one (it was interrupted) |
| `agent.response.completed` | it finished one |
| `agent.text` | the agent's words as text (attrs `text`, `final`; `observe.agent_text`) |
| `llm.started` | the agent's model began |
| `llm.first_token` | its first token |
| `llm.completed` | it finished |
| `tool.requested` | the agent called a tool (attrs `name`, `id`, `arguments`) |
| `tts.started` | speech synthesis began |
| `tts.first_audio` | its first audio |
| `tts.completed` | it finished |

A run's `timeline.jsonl` lists every event with its time and attributes:
the place to look when writing a check.

## Spoken text

A user line can be text instead of a recording: `send_audio: {say: ...}`
in a step, or `say: ...` in a [simulated user](#a-simulated-user)'s
reply. rteval turns the text into speech before the session starts, so
synthesis takes nothing from the scenario's timing, and caches the
audio, so each line is synthesised once per voice. The audio is 16 kHz
mono with the silence at both ends trimmed, like the committed fixtures,
and the text is recorded as what the user said (`user.audio.started`'s
`text`), which judges read.

The voice is the run's choice, not the scenario's, as the target is:

```bash
rteval run my-scenario.yaml --target zoom-va --paid                      # Piper's LJ Speech voice
rteval run my-scenario.yaml --target zoom-va --paid --voice piper:en_US-amy-medium
rteval run my-scenario.yaml --target zoom-va --paid --voice openai-tts   # a TTS target from targets.yaml
rteval speak "Actually, make that New York instead." -o check.wav         # hear what say: sends
```

- **Piper** (the default, `piper:en_US-ljspeech-high`) is free, runs
  offline, and gives the same audio for the same text every time. It
  needs `pip install piper-tts` (or `RTEVAL_PIPER` set to the program),
  and downloads the voice on first use. Other voices are listed at
  [rhasspy/piper-voices](https://huggingface.co/rhasspy/piper-voices).
- **A TTS target** is any target that takes text and returns audio, such
  as `openai-tts`. A paid one needs `--paid`.
- The cache is in rteval's cache directory (`RTEVAL_CACHE`, else the
  system's), under `speech/`. Changing the voice or the text gives new
  audio, and a benchmark's identity changes with the audio it sends.
- A `.txt` file run on its own is spoken to an agent that takes audio
  but not text.

Recordings still have their place: a fixed file is the same on every
machine, and real callers' audio is what a synthetic voice is not.

## A simulated user

For more than one turn, give the scenario a `user`: a first-match table
of replies to the agent's turns. It is not a script. Which turn each reply
comes on is up to the agent, so the same file can test an agent that
asks for confirmation and one that does not.

```yaml
user:
  replies:
    - id: correct_time                           # names the reply in user.reply events
      when: {agent_says: ["4 pm", "4pm", "16:00"]}   # any phrase, case-insensitive
      say: {audio: ../../fixtures/change-to-3pm.wav, text: "Actually, change the time to 3 PM."}
      max: 1                                     # at most once (default: unlimited)
    - id: confirm
      when: {agent_says: ["correct?", "shall i", "should i"]}
      say: {audio: ../../fixtures/yes-please.wav, text: "Yes, please."}
    - id: thanks
      say: Thanks. That is all.                  # text alone: spoken (see Spoken text)
      end: true                                  # finish the conversation after saying it

steps:
  - send_audio: {file: ../../fixtures/book-dentist.wav, realtime: true}
  - converse: {max_turns: 6, timeout: 120s}

oracles:
  - count: {event: user.reply, eq: 1, attrs: {id: correct_time}}   # the path it took
```

- The agent's text for a turn is matched against each reply's phrases in
  order, and the first match is said. A reply without `when` matches any
  turn and must come last.
- `say` is the text to speak (`say: Yes, please.`), or a map giving a
  recording, the text, or both (`say: {audio: yes.wav, text: "Yes,
  please."}`); `{text: ..., speak: true}` is the same as the plain text.
  The runner sends audio when the target takes audio, otherwise the
  text. A map with only `text` is sent as text, to targets that take it.
  With `end: true`, `say` is optional.
- List the phrases a real agent might use. Agents word things in many
  ways ("4pm", "4 PM", "four o'clock"), and a turn that matches nothing
  FAILs with the agent's words in the reason, which shows what to add.
- Put an ending reply first when a turn that already does the right thing
  should end the conversation.

## Tools

`tools` declares what the runner offers the agent, and how the runner
answers, playing the world. Each call is recorded and kept in the final
state that `state` checks.

```yaml
tools:
  - name: calendar.create
    description: Create a calendar event.
    arguments: {date: "2026-09-25", time: "15:00"}   # an example; mock agents call with it
    descriptions:                                    # what each argument is, as a real schema says
      date: "YYYY-MM-DD"
      time: "24-hour time, HH:MM"
    result: {status: created, id: evt_1}             # returned to the agent
    # error: "calendar unavailable"                  # returned instead, recorded as tool.failed
    # delay: 3s                                      # answer after this long

requires:
  all: [agent.tools]
```

An agent that delegates instead of calling tools (GPT-Live) gets them
through the runner's backend: set `backend_url` on the target. The
backend's calls are scored the same way.

## Faults

Faults are injected below the adapter for the whole session. Each fault
is exactly one of `network` or `client`.

```yaml
faults:
  - network: {latency: 100ms, jitter: 30ms, seed: 1}   # added each way
  - client: {disconnect_after: 5s}                    # drop the connection
  - client: {slow_reader: 50ms}                       # read the agent's frames slowly
```

## Running and debugging

```bash
rteval run my-scenario.yaml --target mock          # free; start `rteval mock &` first
rteval run my-scenario.yaml --target openai-live --paid -v
rteval run my-scenario.yaml --target openai-live --judge judge-openai --paid --repeat 10
rteval report runs/<run>/                          # an HTML report
```

`-v` prints each step and check as it runs. Each run's directory holds
`timeline.jsonl` (every event), `result.json` (every check, with its
measured value and reason), and `media/` (what was sent and received).
To change a check without paying again, edit the scenario and run
`rteval replay runs/<run>/ --scenario my-scenario.yaml`.

To make a scenario part of a benchmark, list it in a benchmark file
(see `benchmarks/voice-agent-full.yaml`), then run it with `rteval bench`.
