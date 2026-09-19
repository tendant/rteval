# rteval

Vendor-agnostic evaluation and stress testing for realtime AI interactions:
ASR, TTS, translation, speech-to-speech, and voice/live agents.

The same scenario runs unchanged against an internal service, a local model,
or an external provider. Vendor protocols live in adapters; scenarios,
timelines, oracles, and results are canonical.

> Scenarios describe behavior. Targets provide capabilities. Adapters
> translate semantics. Transports move data. Sessions carry canonical
> streams. Timelines record reality. Oracles determine correctness.

- Design: [`vendor-agnostic-realtime-ai-eval-design.md`](vendor-agnostic-realtime-ai-eval-design.md)
- Plan and status: [`docs/implementation-plan.md`](docs/implementation-plan.md)

## Quick start

```bash
make build            # bin/rteval, bin/rteval-testtarget
make mock             # in one terminal: the in-repo mock live agent on :9000

bin/rteval targets
bin/rteval run scenarios/golden --target mock
bin/rteval run scenarios/golden/barge-in-basic.yaml --target mock-slow-stop   # exit 1: FAIL
bin/rteval replay runs/<id>                                                    # offline re-evaluation
```

Every run writes `runs/<id>/` with `run.json`, `timeline.jsonl`,
`result.json`, `metrics.json`, and `media/`.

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

## Layout

| Path | Role |
|---|---|
| `core/` | canonical model: capability, scenario, stream, session, timeline, oracle, result, target. Imports nothing below this line (enforced by `core/deps_test.go`). |
| `transport/` | WebSocket (HTTP later). Moves typed frames; no semantics. |
| `adapter/` | one package per target protocol; `canonical` speaks the reference protocol. |
| `testtarget/` | mock live agent: VAD, paced response, cancel-on-speech, fault knobs via query params. |
| `runner/functional/` | executes steps, records client-observed events, writes artifacts. |
| `evaluator/` | Go oracles: `latency`, `no_error`, `event_exists`, `count`, `event_order`. |
| `artifact/`, `media/` | run directories; PCM/WAV helpers (ffmpeg for anything heavier). |
| `scenarios/golden/` | L1 suite, run hermetically by `go test ./scenarios/`. |

## Testing

```bash
make test-race        # L0 + L1, all hermetic
make fixtures         # regenerate synthetic WAVs (needs ffmpeg)
```
