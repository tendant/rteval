# Using rteval

A walkthrough of what works today, from the free mocks to your own systems.
Terms are defined in [`CONTEXT.md`](../CONTEXT.md).

## Installed

An installed `rteval` (`go install github.com/tendant/rteval/cmd/rteval@latest`,
or `make install` in a clone) carries the
scenarios, benchmarks, fixtures, load profiles and an example
`targets.yaml`, unpacked on first use to the user cache directory
(`RTEVAL_CACHE` overrides it). Wherever a command takes a path, a name
that does not exist on disk means the built-in: a benchmark or profile
by name (`voice-agent-full`, `smoke`), a scenario by name
(`barge-in-basic`) or folder (`golden`, `turn-taking`), or any
repository path (`scenarios/hearing/hearing-noisy.yaml`). Without a
`targets.yaml` in the working directory the built-in one is used.

```bash
rteval init               # targets.yaml and .env.example; asks what your agent is built on and adds
                          # it as my-agent (--agent KIND --endpoint URL to answer up front;
                          # --scenarios: copy everything)
rteval list               # the built-in benchmarks, scenarios and profiles
rteval mock               # the mock agents, judge and backend on :9000 (as make mock)
```

`rteval` reads `.env` in the working directory at start; variables
already set in the environment win.

## Shortcuts: `make`

`make` alone lists everything. The common cases need no flags; the mock
starts and stops by itself when nothing is listening on :9000:

```bash
make check                 # vet + race tests, before committing
make golden                # the free golden suite against the mock
make run SCENARIOS=scenarios/golden/barge-in-basic.yaml TARGET=mock-live REPEAT=5
make matrix TARGETS=mock,mock-live,mock-slow-stop          # + HTML report
make bench                 # smoke benchmark, mock vs mock-slow, + HTML report
make bench-paid            # billed: GPT-Live latency benchmark, archived to results/, + report
make bench-paid PAID_TARGETS=openai-live,zoom-va   # GPT-Live vs Zoom Voice Agent (needs ZOOM_API_KEY)
make report                # HTML report of the newest result (or IN=path)
```

`PAID=1` allows paid targets in `run`, `matrix` and `bench` and loads API
keys from `.env`; `bench-paid` always does. The sections below show the
underlying `bin/rteval` commands and every flag.

## 0. Just drop a file

No YAML needed for the common case. `rteval run` takes fixtures directly and
derives a scenario from the file and the target's capabilities:

```bash
bin/rteval run order.wav --target openai-transcribe --paid
PASS  order on openai-transcribe: Transcribes the recording
  ok    What it heard: "Transfer $1,520.35 to account 493817."
  ok    Word error rate under 20%: 0.0%     # because order.txt sat next to order.wav
  ok    The numbers and IDs are exact       # $1,520.35 and 493817, from the reference
  ok    The target reported no errors
```

| You drop | Against | You get |
|---|---|---|
| `x.wav` | a recogniser | the transcript; with `x.txt` beside it, WER and entity fidelity |
| `x.wav` | a live agent | response latency, the reply audio, what the agent heard |
| `x.txt` | a TTS engine | time to first audio, audio sanity (duration, silence, clipping) |
| `x.txt` | a translator | the translation, with numbers/IDs checked for fidelity |
| `x.txt` | a text-capable agent | response latency and the reply audio |
| `x.txt` | an agent that only takes audio | the text spoken to it ([Spoken text](scenarios.md#spoken-text)); response latency and the reply audio |

A directory works too: every `.wav`/`.txt` in it becomes a run, and files
the target cannot take are skipped with a note. Default budgets are
generous (3 s to reply, WER < 0.2); when you want your own, write the
scenario — section 4.

## 1. Build and run the free suite

```bash
make build                     # bin/rteval, bin/rteval-testtarget
make mock                      # terminal 1: the mock target on :9000 (all protocols)
bin/rteval targets             # what is configured, and which targets bill
bin/rteval run scenarios/golden --target mock
```

```
PASS  barge-in-basic on mock: Stops within 300 ms when interrupted
  ok    The agent stopped talking within 300 ms of the interruption starting: 98 ms
  ...
SKIP  basic-asr on mock: Transcribes an amount and an account number
      the target does not offer asr.batch
...
11 test(s): 7 PASS, 0 FAIL, 4 SKIP, 0 ERROR
SKIP: the agent lacks something the test needs (not a failure).
```

Conversation scenarios live in `scenarios/golden/dialog/` and need a
confirm-first agent; the mock plays one as `mock-dialog`:

```bash
bin/rteval run scenarios/golden/dialog --target mock-dialog -v
bin/rteval run scenarios/golden/dialog --target mock-dialog-ignores  # FAILs: correction ignored
```

A `user:` block in a scenario is a first-match table of replies to what
the agent says; the `converse` step plays it turn by turn (design §8).

Judge oracles (`judge: {id, rubric}`) are answered only when a run names
a judge target (`--judge` on run, matrix, bench and replay), and are
advisory: they are printed and counted for review but never fail the
run (design §16). With `blocking: true` the verdict decides the
outcome, and without a judge the scenario SKIPs rather than PASSes
(`interruption-topic`).

```bash
bin/rteval run scenarios/golden/dialog --target mock-dialog --judge mock-judge
bin/rteval replay runs/<id>                               # reuses the stored verdict, offline
bin/rteval replay runs/<id> --judge judge-openai --paid   # re-asks a real judge
```

SKIP means the target lacks a capability the scenario requires, or a
blocking judge had no judge to ask; it never fails a run. Exit codes: 0 all PASS, 1 a FAIL, 2 an ERROR (harness or
infrastructure), 3 usage.

## 2. Read a run

Every run is a directory you can hand to someone:

```
runs/<id>/
├── run.json        scenario, target (secrets redacted), t0, versions
├── timeline.jsonl  every event/span/sample, one JSON per line
├── result.json     outcome, each oracle's verdict and measurements
├── metrics.json    p50/p95/p99 per metric, billed usage, scheduler lag
├── state.json      the target's world state after the run (when it has one)
└── media/          input-N.wav as transmitted, output.wav as received
```

`bin/rteval replay runs/<id>` re-judges it offline — no target needed — so
a failure found in CI can be examined anywhere. To tune thresholds or add
oracles (a judge, say) against old artifacts, replay with the scenario as
it is now: `bin/rteval replay runs/<id> --scenario <file>`. It must be the
same scenario by name; it warns if the steps changed since the run.

Read the timeline directly when a verdict surprises you:

```bash
grep '"event"' runs/<id>/timeline.jsonl | jq -r '"\(.t_ns/1e6 | floor)ms \(.name)"'
```

## 3. Compare targets, repeat runs, load

```bash
bin/rteval matrix scenarios/golden --targets mock,mock-live,mock-slow-stop   # one table per metric
bin/rteval run scenarios/golden/barge-in-basic.yaml --target mock --repeat 10 # percentiles
bin/rteval load profiles/smoke.yaml --target mock --users 20 --duration 30s  # virtual users
bin/rteval compare --baseline runs/summary-A.json --candidate runs/summary-B.json
```

`matrix` reports observations per metric and picks no winner. `load`
marks its own run INVALID if the generator's audio pacing lagged, so a
saturated generator is never mistaken for a slow target. `compare` exits 1
when a p95 moves the wrong way by more than the tolerance (10% default).

### Benchmark latency across targets

`matrix` is a quick check. For figures you can repeat next month or put
side by side, run a benchmark file:

```bash
bin/rteval bench benchmarks/smoke.yaml --targets mock,mock-slow,toy-agent
bin/rteval bench benchmarks/voice-agent-smoke.yaml --targets zoom-va --paid      # one session per scenario
bin/rteval bench benchmarks/voice-agent-latency.yaml --targets openai-live,zoom-va --paid
```

The file fixes the scenarios, repeats, warmup sessions, the order
(interleaved across targets by default) and the measurement settings
(`measure: output_vad`), and its hash covers every scenario and fixture.
The report gives each target's median with a 95% interval, splits
response latency into end-of-turn detection and generation where the
target reports `vad.eot`, and compares each target with the first:

```text
  response_latency_ms  mock          4     414.2  [413.5, 415.3]          415.3
  response_latency_ms  mock-slow     4     663.6  [663.1, 663.7]          663.7
                                  vs mock: +249ms [+248, +250] slower
  eot_detection_ms     mock-slow     4     241.5  [240.8, 241.8]          241.8
                                  vs mock: 0ms [-1, 0] not distinguishable
```

A difference is called only when its interval excludes zero and it is at
least `min_effect` (20 ms by default). Everything lands in
`runs/bench-<name>-<time>/` with `bench.json`; `compare` accepts two of
those and warns when the benchmark, the measurement settings or the
client machine changed between them. To keep a paid benchmark for later
analysis, archive it with `scripts/save-results.sh runs/bench-<name>-<time>`
(see `results/README.md`).

### An HTML report to share

```bash
bin/rteval report runs/bench-smoke-<time>            # -> runs/bench-smoke-<time>/report.html
bin/rteval report runs/matrix-<time>.json            # -> runs/matrix-<time>.html
bin/rteval report results/2026-11-02/benchmarks/bench-x --out latency.html
```

One self-contained page (inline CSS and SVG; no scripts, no external
resources, light and dark), so it can be archived, attached or opened
offline. A benchmark shows its identity, settings, client and targets,
outcomes, and per metric a strip chart of every session with the
median's interval, plus the table of medians, differences and verdicts.
A summary, matrix, load result or run directory shows outcomes and
p50/p95/min/max per metric.

## 4. Write a scenario (no code)

```yaml
version: v1
name: my-first
requires:
  all: [audio.input, audio.output, agent.realtime]
steps:
  - send_audio: {say: "What is the weather like in San Francisco today?", realtime: true}
  - wait_for:   {event: agent.audio.started, timeout: 6s}
  - wait_quiet: {duration: 1s, timeout: 30s}                          # the reply is over
oracles:
  - latency: {from: user.audio.ended, to: agent.audio.started, lt: 1s, metric: response_latency_ms}
  - audio:   {min_duration: 500ms, min_rms: 0.01}
  - no_error
```

The user's line is text, spoken by Piper on first use and cached
(`--voice` picks another voice or a TTS target); `file:` sends a
recording instead. Steps run in order; the checks (oracles) then judge
the recording.
Everything a scenario can say (every step, check, event and capability,
a simulated user for multi-turn conversations, tools, audio degradation,
faults and the model judge) is in [`docs/scenarios.md`](scenarios.md).

## 5. Point it at your own system

Targets live in `targets.yaml`; credentials come from the environment.

**Batch ASR, TTS or text/translation over HTTP** — usually no code:

```yaml
  my-asr:
    adapter: generic-asr-http          # multipart file (+ model), JSON text
    endpoint: http://asr.internal/v1/transcribe
    config: {text_field: result.text, form.language: en}

  my-tts:
    adapter: generic-tts-http          # JSON input/model/voice, WAV or PCM back
    endpoint: http://tts.internal/speak
    config: {response: pcm, sample_rate: "24000", body.speaker: "anna"}

  my-llm-translate:
    adapter: generic-text-http         # any JSON shape via a body template
    endpoint: http://llm.internal/v1/chat/completions
    config:
      body_template: '{"model":"x","messages":[{"role":"user","content":{{text}}}]}'
      response_path: choices.0.message.content
```

**A realtime agent** — one of six routes:

1. It is a Pipecat bot served over a WebSocket with `ProtobufFrameSerializer`:
   use `adapter: pipecat` (the `my-pipecat-bot` entry in `targets.yaml`).
   Audio goes both ways as Pipecat frames, and the adapter streams silence
   between the user's lines as a microphone would, so the bot's VAD ends
   turns as it does on a call. With `rtvi: "true"` it also reads the bot's
   RTVI events (user speaking, transcripts, `bot-output`). Validated against
   a Pipecat 1.18 bot (Silero VAD, RTVI): handshake, VAD events, audio,
   barge-in; `bot-output` text only against the mock so far.
2. It is a LiveKit agent (LiveKit Agents, Python or Node): use the
   `my-livekit-agent` entry, which runs `bridges/livekit_bridge.py` (written
   by `rteval init`; `uv` installs its two packages). Per session the bridge
   joins a new room as the caller; LiveKit dispatches the agent by name
   (`LIVEKIT_AGENT_NAME`) or, for an agent without one, automatically. It
   streams silence between the user's lines, records the agent's audio,
   reads what the agent says and heard from `lk.transcription`, and the
   agent starting to think from `lk.agent.state`. The defaults fit
   `livekit-server --dev`. Validated against livekit-server 1.9 and a
   LiveKit Agents 1.9 `AgentSession`. Note that LiveKit Agents 1.9 ignores
   interruptions for the first 3 s of the agent's first reply
   (`aec_warmup_duration`), so `barge-in-basic` fails on default settings:
   a caller cannot cut that reply short.
3. It speaks GPT-Live's or Zoom Voice Agent's protocol: use `adapter: openai-live`
   or `adapter: zoom-voice-agent` with your endpoint.
4. It can speak the reference protocol (`adapter/canonical/wire`: JSON
   control + binary PCM over a WebSocket, ~10 message types): use
   `adapter: canonical`. This is the smallest thing a service can implement
   to be fully observable (VAD, response lifecycle, tools).
5. **Write a bridge in any language**: a program that speaks the same
   protocol as JSON lines on stdin/stdout and calls your service however
   it likes. rteval launches it per session (`docs/external-adapter.md`;
   `bridges/toy_agent_bridge.py` is a working example in standard
   library Python):

   ```yaml
     my-agent:
       adapter: external
       command: ["python3", "bridges/my_agent.py"]
       capabilities: [audio.input, audio.output, agent.realtime, agent.interruption]
       config: {api_key: "${MY_AGENT_KEY}"}
   ```

   ```bash
   bin/rteval conform --target my-agent     # protocol checks, then run the goldens
   ```
6. Write a Go adapter. `adapter/canonical` is the template: dial,
   handshake, items ↔ messages, record the events the target reports.
   Register it in `cmd/rteval/commands.go`.

Declare only the capabilities a target truly has; scenarios that need more
will SKIP rather than lie.

Then:

```bash
bin/rteval run scenarios/golden --target my-agent          # see what SKIPs; that is the capability gap
bin/rteval targets                                          # confirm capabilities
```

Per-target knobs the runner honours in `config:`: `output_vad_threshold`
(for services that stream silence), `silence_gap`, `turn_quiet` (the
silence that ends an agent turn in a conversation), `state_url` (with
`{session}`) for the state oracle.

## 6. Paid targets

Runs are free by default. A target marked `paid: true` is refused unless
you pass `--paid`, and nothing in CI can reach one:

```bash
set -a; . ./.env; set +a                                    # OPENAI_API_KEY, ZOOM_API_KEY
bin/rteval run scenarios/golden --target openai-live --paid
bin/rteval run scenarios/golden --target zoom-va --paid     # Zoom Voice Agent
scripts/save-results.sh                                     # archive into results/<date>/
```

Every real run reports `billed audio: N s`; today's whole validation cost
well under a dollar. `results/README.md` holds the findings so far
(GPT-Live's barge-in behaviour, the ASR noise cliff, TTS leading silence).

## 7. In CI

### Gate your agent's releases

`rteval gate` runs a benchmark against one agent and compares it with a
baseline run of the same benchmark. It exits 1 when the agent got worse
beyond noise:

- a latency is slower when its median rose by more than `--tolerance`
  (10%) and the benchmark's `min_effect` (20 ms), and the rise's 95%
  interval excludes 0;
- a test passes less often when Fisher's exact test puts the drop below
  5% chance: 10/10 then 7/10 can be luck (p = 0.11), 10/10 then 4/10 is
  not.

A FAIL the baseline had as well does not block (`--strict` makes any
FAIL block). Exit 2 means sessions ended in ERROR, so the measurement
cannot be trusted. With fewer than 3 sessions per test, latencies are
shown but not gated, so use a benchmark with repeats: `voice-agent-latency`
runs each test 10 times.

```bash
rteval gate voice-agent-latency --target my-agent                       # first run: no baseline
rteval gate voice-agent-latency --target my-agent --baseline rteval-gate --out candidate
```

The gate writes `bench.json`, `gate.json` (the verdicts, and the commit
measured: `--commit`, default `$GITHUB_SHA`) and `summary.md` to `--out`
(default `rteval-gate/`). That directory is the next run's baseline. In
GitHub Actions the summary is also appended to the job's page.

`rteval gate --workflow` writes `.github/workflows/rteval-gate.yml` to your
agent's repository. It installs the rteval release that wrote it (a
build from a clone writes `@main`; change the version there to upgrade,
since a new release can measure differently), starts your agent (edit
that step), fetches main's latest successful gate output as the baseline,
gates the pull request, and keeps each run on main as the next baseline.
`--start "uv run bot.py > agent.log 2>&1 &"` fills in the start step.
To accept a slowdown on purpose, merge anyway: the run on main after the
merge becomes the baseline. `--wait 120s` waits for the
agent's port to open before measuring.

The baseline comes from an earlier run, on another GitHub-hosted machine,
and for a hosted model at another time of day. Read a small slowdown with
that in mind: rerun the job before chasing it, or gate paired.

#### Paired: main's agent next to the pull request's

`--against NAME` runs a second target, main's version of the agent, in
the same benchmark: the two take turns, session by session, so both see
the same machine, network and time of day. The gate then compares the
target with it in place of an earlier run:

```bash
uv run bot.py 8765 &                  # the pull request's agent: my-agent
(cd main-checkout && uv run bot.py 8766 &)   # main's: my-agent-main, a copy of my-agent on port 8766
rteval gate voice-agent-latency --target my-agent --against my-agent-main
```

`rteval gate --workflow --paired` writes a workflow that checks out main
next to the pull request, starts both (edit that step), and gates. It
needs no stored baseline, so there is nothing to record on main first.
It runs twice the sessions, and calls a hosted model twice as often.
Your agent has to take its port as a setting, and targets.yaml needs the
second entry.

### rteval's own CI

`.github/workflows/ci.yml` vets, runs `go test -race ./...` (unit,
protocol, boundary and the golden suite against the mocks), then the CLI
smoke, which includes the gate passing an unchanged mock and blocking a
slower one. Run paid targets on a schedule and `compare` against the last
archived summary.

## What it does not do yet

Reconnect handling, packet loss (needs WebRTC), server-side CPU/GPU
samples, LLM-driven users, production traffic import. See
`docs/implementation-plan.md`.
