# How rteval is built

The pieces behind the voice agent tests, for anyone adding an adapter, a
check or a protocol. Terms are defined in [`CONTEXT.md`](../CONTEXT.md);
the full design is
[`vendor-agnostic-realtime-ai-eval-design.md`](../vendor-agnostic-realtime-ai-eval-design.md).

> Scenarios describe behavior. Targets provide capabilities. Adapters
> translate semantics. Transports move data. Sessions carry canonical
> streams. Timelines record reality. Oracles determine correctness.

The same scenario runs unchanged against an internal service, a local
model or a vendor's service. Vendor protocols live in adapters. Scenarios,
timelines, checks and results use one neutral vocabulary. A scenario that
names an endpoint, model, credential or vendor event fails to parse. A
target that lacks a capability a scenario requires gets SKIP, not FAIL.

## Layout

| Path | Role |
|---|---|
| `core/` | canonical model: capability, scenario, stream, session, timeline, oracle, result, target. Imports nothing below this line (enforced by `core/deps_test.go`). |
| `transport/` | WebSocket (typed frames) and HTTP (request/response). No semantics. |
| `adapter/` | one package per target protocol: `canonical` (reference protocol), `openai-live` (OpenAI GPT-Live WebSocket), `zoom-voice-agent` (Zoom Voice Agent WebSocket), HTTP batch adapters and `external` bridges. |
| `testtarget/` | mock live agent: one behaviour engine (VAD, paced response, cancel-on-speech, fault knobs via query params) behind three wire protocols: `/` (reference), `/live` (GPT-Live), `/zoom` (Zoom Voice Agent). |
| `runner/functional/` | executes steps, records client-observed events, writes artifacts. |
| `runner/load/`, `profiles/` | virtual users with ramp, mix and think time; per-scenario percentiles, session failure rate, generator self-validation (§25). |
| `evaluator/` | Go checks: `latency`, structural assertions, `wer`/`cer`/`entities`. |
| `artifact/`, `media/` | run directories; PCM/WAV helpers (ffmpeg for anything heavier). |
| `scenarios/golden/` | L1 suite, run hermetically by `go test ./scenarios/`. |

## Adapters

| Adapter | Protocol | Capabilities it lacks, and why |
|---|---|---|
| `canonical` | in-repo reference: JSON control + binary PCM, full lifecycle events | — |
| `openai-live` | OpenAI GPT-Live: all JSON, base64 PCM, transcript deltas, **no** VAD / response / cancel / audio-done events | `text.input`, `observe.vad`, `observe.response`: the protocol has no such events. Scenarios that need them SKIP. |
| `zoom-voice-agent` | Zoom Voice Agent: JSON envelopes, base64 PCM16, server VAD and turn events, response lifecycle, function calls; the client cancels and truncates on barge-in (`client_cancel`) | `text.input`: the docs define no text-message item. |
| `pipecat` | Pipecat bot over a WebSocket: binary protobuf frames (`ProtobufFrameSerializer`), PCM16 both ways, optional RTVI messages for VAD and agent text; streams silence between the user's audio | `observe.response` (an interruption frame comes on every user turn, not only when a reply is cut), `text.input`, `agent.tools` (the bot runs its own functions); without RTVI also `observe.vad` and `observe.agent_text` |
| `external` + `bridges/livekit_bridge.py` | LiveKit Agents over WebRTC: the bridge (Python, LiveKit's SDK) joins a new room per session as the caller, publishes a microphone track (silence between the user's audio), subscribes to the agent's audio, reads `lk.transcription` text streams and `lk.agent.state`. A bridge, not a Go adapter: WebRTC audio is Opus, and Go's Opus needs cgo and libopus | `observe.vad`, `observe.response` (the agent publishes its state, not VAD or reply events), `agent.tools` (the agent runs its own functions); `input.commit` and `response.cancel` are no-ops, as on a call |
| `external` | any program speaking the reference protocol as JSON lines on stdio ([external-adapter.md](external-adapter.md)) | whatever the bridge does not declare |
| `generic-asr-http` | batch speech-to-text over HTTP: multipart `file` + optional `model`, JSON `text` | everything realtime; `commit` triggers the request |
| `generic-tts-http` | batch text-to-speech over HTTP: JSON `input`/`model`/`voice`, WAV or raw PCM back | everything realtime; each `send_text` is one request |
| `generic-text-http` | text in, text out over HTTP: simple JSON or a `body_template`, output at a dotted `response_path` | everything audio; used for translation |

## Measuring agent audio

For a full-duplex target that streams silence between responses (GPT-Live
does), set `output_vad_threshold` in the target config (or `--output-vad`)
so `agent.audio.started/stopped` come from energy rather than frame
presence. `agent.audio.stopped` fires after a 300 ms gap (`silence_gap`),
so at any pause; use the `wait_quiet` step for "the reply is over". A gap
longer than the target's pause between an interrupted reply and the next
merges the two: `benchmarks/voice-agent-latency.yaml` uses 200 ms, which
on GPT-Live separates them without splitting replies at word gaps.

Injected network faults never stall the sender, so the generator's own
pacing lag stays honest. Audio conditions (`transform:` resampling,
G.711, seeded noise) are declared on the input, not baked into fixtures,
and the artifact keeps the audio as transmitted.

## Testing

```bash
make test-race        # L0 + L1, all hermetic
make fixtures         # regenerate synthetic WAVs (needs ffmpeg)
```
