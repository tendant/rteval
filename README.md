# rteval

Vendor-agnostic evaluation and stress testing for realtime AI interactions:
ASR, TTS, translation, speech-to-speech, and voice/live agents.

The same scenario runs unchanged against an internal service, a local model,
or an external vendor's service. Vendor protocols live in adapters; scenarios,
timelines, oracles, and results are canonical.

> Scenarios describe behavior. Targets provide capabilities. Adapters
> translate semantics. Transports move data. Sessions carry canonical
> streams. Timelines record reality. Oracles determine correctness.

- Design: [`vendor-agnostic-realtime-ai-eval-design.md`](vendor-agnostic-realtime-ai-eval-design.md)
- Usage: [`docs/usage.md`](docs/usage.md) — walkthrough, writing scenarios, pointing it at your own system
- Writing scenarios: [`docs/scenarios.md`](docs/scenarios.md) — every step, check, event and capability, with examples
- Terminology: [`CONTEXT.md`](CONTEXT.md) — the words used in scenarios, code and reports, and the ones to avoid
- Plan and status: [`docs/implementation-plan.md`](docs/implementation-plan.md)

## Quick start

rteval is one binary: the scenarios, benchmarks, fixtures and an example
targets file are built in, so it runs from any directory.

```bash
go install github.com/tendant/rteval/cmd/rteval@latest   # or, from a clone: make install

rteval init                  # writes targets.yaml and .env.example here
rteval mock &                # free mock agents on :9000, no keys needed
rteval bench voice-agent-smoke --targets mock,mock-live
rteval report runs/bench-*/  # a self-contained HTML report

cp .env.example .env         # add OPENAI_API_KEY and/or ZOOM_API_KEY; read automatically
rteval bench voice-agent-smoke --targets openai-live --paid
rteval list                  # every built-in benchmark and scenario
```

Scenarios can say the user's lines as text (`send_audio: {say: "Book a
table for two."}`): rteval speaks them with [Piper](https://github.com/OHF-Voice/piper1-gpl)
(`pip install piper-tts`; the voice downloads itself) or any TTS target
(`--voice openai-tts`), once, and caches the audio. See
[Spoken text](docs/scenarios.md#spoken-text).

A name such as `voice-agent-full`, `barge-in-basic` or `turn-taking`
means the built-in one unless a file or directory of that name exists:
`rteval init --scenarios` copies them all out to edit or add to. To
test your own agent, add it to `targets.yaml` (the adapters below, or
any agent through the [external adapter](docs/external-adapter.md)).

### From a clone

```bash
make build            # bin/rteval, bin/rteval-testtarget
make mock             # in one terminal: the in-repo mock live agent on :9000

# Just drop a file. A .wav is transcribed or spoken to the agent; a .txt
# beside it is the reference; a .txt alone is synthesised, translated, or said
# (spoken with Piper to an agent that only listens).
bin/rteval run fixtures/transfer-request.wav --target mock-asr
bin/rteval run my-samples/ --target openai-live --paid

bin/rteval targets
bin/rteval run scenarios/golden --target mock              # reference protocol
bin/rteval run scenarios/golden --target mock-live         # GPT-Live-shaped protocol; lifecycle scenario SKIPs
bin/rteval run scenarios/golden --target mock-zoom         # Zoom Voice Agent protocol; full lifecycle and tools
bin/rteval run scenarios/golden/barge-in-basic.yaml --target mock-slow-stop   # exit 1: FAIL
bin/rteval replay runs/<id>                                                    # offline re-evaluation
bin/rteval run scenarios/golden --target mock --repeat 10                      # percentiles across runs
bin/rteval matrix scenarios/golden --targets mock,mock-live,mock-asr           # targets × scenarios tables
bin/rteval load profiles/smoke.yaml --target mock                              # 10 virtual users, 20 s
bin/rteval compare --baseline runs/summary-A.json --candidate runs/summary-B.json   # per-metric deltas, exit 1 on regression

bin/rteval run scenarios/golden --target openai-live --paid   # the real service (OPENAI_API_KEY in .env)
```

Runs are free by default: targets marked `paid: true` in `targets.yaml`
bill per use and are refused without `--paid`. CI only ever touches the
mocks.

Every run writes `runs/<id>/` with `run.json`, `timeline.jsonl`,
`result.json`, `metrics.json` (oracle values, billed usage,
scheduler lag), and `media/`. `--repeat` and `matrix` also write a
`summary-*.json` / `matrix-*.json` with the aggregates.

Exit codes: `0` all PASS (SKIP is fine), `1` a FAIL, `2` an ERROR, `3` usage.

## A scenario

```yaml
version: v1
name: barge-in-basic
requires:
  all: [audio.input, audio.output, agent.realtime, agent.interruption]
steps:
  - send_audio: {file: ../../fixtures/utterance-400ms.wav, realtime: true}
  - wait_for: {event: agent.audio.started, timeout: 3s}
  - sleep: 500ms
  - send_audio: {file: ../../fixtures/utterance-300ms.wav, realtime: true}
oracles:
  - latency: {from: user.audio.started, to: agent.audio.stopped, lt: 300ms, occurrence: latest}
  - count: {event: agent.response.cancelled, eq: 1}
  - no_error
```

A scenario that names an endpoint, model, credential, or vendor event fails
to parse. Targets that lack a required capability yield SKIP, not FAIL.

Conditions are declared on the input, not baked into fixtures:

```yaml
  - send_audio:
      file: ../../fixtures/transfer-request.wav
      transform: {sample_rate: 8000, codec: g711u, snr_db: 10, seed: 1}
```

Resampling uses ffmpeg; G.711 μ-law and seeded white noise are built in.
The artifact keeps the audio as transmitted.

Faults are declared on the scenario and injected below the adapter:

```yaml
faults:
  - network: {latency: 150ms, jitter: 30ms}   # both directions, order preserved
  - client: {disconnect_after: 3s}            # or slow_reader: 50ms
```

Injected latency never stalls the sender, so the generator's own pacing
lag stays honest.

Action agents are judged on what happened, not on what they said:

```yaml
tools:
  - name: calendar.create
    arguments: {date: "2026-09-25", time: "16:00"}   # what a mock agent calls with
    result: {status: ok}                              # what the runner answers
    delay: 4s                                         # optional: a slow tool
oracles:
  - tool_calls: {name: calendar.create, eq: 1, arguments: {date: "2026-09-25"}}
  - state: {pointer: /counts/calendar.create, equals: 1}   # from the target's state_url
```

The runner plays the world: it answers each tool call and records
`tool.started/completed/failed`; a target's `state_url` (with `{session}`)
is snapshotted into the artifact as `state.json` after the run.

## Layout

| Path | Role |
|---|---|
| `core/` | canonical model: capability, scenario, stream, session, timeline, oracle, result, target. Imports nothing below this line (enforced by `core/deps_test.go`). |
| `transport/` | WebSocket (typed frames) and HTTP (request/response). No semantics. |
| `adapter/` | one package per target protocol: `canonical` (reference protocol), `openai-live` (OpenAI GPT-Live WebSocket), `zoom-voice-agent` (Zoom Voice Agent WebSocket), HTTP batch adapters and `external` bridges. |
| `testtarget/` | mock live agent: one behaviour engine (VAD, paced response, cancel-on-speech, fault knobs via query params) behind three wire protocols: `/` (reference), `/live` (GPT-Live), `/zoom` (Zoom Voice Agent). |
| `runner/functional/` | executes steps, records client-observed events, writes artifacts. |
| `runner/load/`, `profiles/` | virtual users with ramp, mix and think time; per-scenario percentiles, session failure rate, generator self-validation (§25). |
| `evaluator/` | Go oracles: `latency`, structural assertions, `wer`/`cer`/`entities`. |
| `artifact/`, `media/` | run directories; PCM/WAV helpers (ffmpeg for anything heavier). |
| `scenarios/golden/` | L1 suite, run hermetically by `go test ./scenarios/`. |

## Real-target results

`results/` holds complete artifacts from runs against real services plus a
findings log (`results/README.md`). First real runs, 2026-09-19: OpenAI
GPT-Live passes `basic-conversation` (response latency ~1.2–1.3 s) and
usually fails `barge-in-basic` because it finishes its sentence before
yielding (255 ms – 2.5 s observed); `gpt-4o-transcribe` passes `basic-asr`
with WER 0. Save new runs with `scripts/save-results.sh`.

## Adapters

| Adapter | Protocol | Capabilities it lacks, and why |
|---|---|---|
| `canonical` | in-repo reference: JSON control + binary PCM, full lifecycle events | `agent.tools` (V4) |
| `openai-live` | OpenAI GPT-Live: all JSON, base64 PCM, transcript deltas, **no** VAD / response / cancel / audio-done events | `text.input`, `observe.vad`, `observe.response` — the protocol has no such events. Scenarios that need them SKIP. |
| `zoom-voice-agent` | Zoom Voice Agent: JSON envelopes, base64 PCM16, server VAD and turn events, response lifecycle, function calls; the client cancels and truncates on barge-in (`client_cancel`) | `text.input` — the docs define no text-message item. |
| `generic-asr-http` | batch speech-to-text over HTTP: multipart `file` + optional `model`, JSON `text` (OpenAI `/audio/transcriptions` shape and most self-hosted recognisers) | everything realtime; `commit` triggers the request |
| `generic-tts-http` | batch text-to-speech over HTTP: JSON `input`/`model`/`voice`, WAV or raw PCM back (OpenAI `/audio/speech` shape) | everything realtime; each `send_text` is one request |
| `generic-text-http` | text in, text out over HTTP: simple JSON or a `body_template` (chat-completions etc.), output at a dotted `response_path` | everything audio; used for translation |

## Oracles

| Kind | Checks |
|---|---|
| `latency` | `from`/`to` events with `first|latest|all|nth` occurrence, `lt`/`lte` threshold |
| `no_error`, `event_exists`, `count`, `event_order` | structural timeline assertions |
| `wer`, `cer` | word / character error rate against `reference` (Levenshtein in Go, simple normalisation) |
| `entities` | every `expect` entity appears in the transcript, compared alphanumerically (`$1,520.35` ≡ `$1520.35`) — catches wrong amounts/IDs that WER forgives |
| `audio` | captured audio decodes; optional bounds on duration, sample rate, channels, RMS (silence), clipping ratio, leading silence |
| `text_match` | output text equals / contains an expectation (normalised or exact); `wer`/`cer`/`entities` accept `event:` to judge translations |
| `tool_calls`, `state` | how many times a tool was requested and with what arguments; the final external state (JSON pointer, subset match, array length) |

For a full-duplex target that streams silence between responses (GPT-Live
does), set `output_vad_threshold` in the target config (or `--output-vad`)
so `agent.audio.started/stopped` are derived from energy rather than frame
presence. `agent.audio.stopped` fires after a 300 ms gap (`silence_gap`),
i.e. at any pause; use the `wait_quiet` step for "the reply is over".
A gap longer than the target's pause between an interrupted reply and the
next merges the two: `benchmarks/voice-agent-latency.yaml` uses 200 ms,
which on GPT-Live separates them without splitting replies at word gaps.

## Testing

```bash
make test-race        # L0 + L1, all hermetic
make fixtures         # regenerate synthetic WAVs (needs ffmpeg)
```

## License

MIT: see [`LICENSE`](LICENSE).
