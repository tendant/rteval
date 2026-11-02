# External adapter protocol (version 1)

A **bridge** puts a service rteval has no adapter for under test. It is a
program in any language that translates between this protocol and the
service. rteval launches the bridge once per session and talks to it over
stdin and stdout; the bridge talks to the service however it likes.

The protocol is the reference protocol of the in-repo mock
(`adapter/canonical/wire`): canonical event names, no vendor vocabulary.
A bridge that runs as a long-lived service can speak the same messages over
a WebSocket instead (`adapter: canonical`, `endpoint: ws://…`), with audio
as binary frames rather than `audio` messages.

The example bridge, `python/examples/toy_agent_bridge.py`, uses the Python
standard library only and passes the agent goldens.

## Target

```yaml
my-agent:
  adapter: external
  command: ["python3", "bridges/my_agent.py", "--region", "eu"]
  capabilities: [audio.input, audio.output, agent.realtime, agent.interruption, observe.agent_text]
  config:
    api_key: ${MY_AGENT_KEY}
    sample_rate: "16000"       # optional, default 16000
```

- `command` is run from rteval's working directory with rteval's
  environment. It is taken literally (no `${VAR}`) because it is saved in
  every artifact. Put secrets in `config`: it is passed to the bridge and
  redacted in `run.json`.
- `capabilities` is what the bridge offers. rteval decides which scenarios
  SKIP from this list before it launches anything, so it is required.
- Check a bridge with `rteval conform --target my-agent`, then run the
  goldens: `rteval run scenarios/golden --target my-agent`.

## Framing

- One JSON object per line, UTF-8, in both directions. Lines end with `\n`.
- Audio is PCM16 little-endian in the negotiated format, base64 in an
  `audio` message: `{"type": "audio", "data": "<base64>"}`. There are no
  other audio codecs in version 1.
- **stderr** is free for logs. rteval saves it as `bridge.log` in the run's
  artifact and quotes its last lines when the bridge fails.
- Bridges **must ignore** message types and fields they do not know.

## Lifecycle

1. rteval starts the process and sends `session.start`.
2. Within 15 s the bridge answers `session.started`. Nothing may come
   before it.
3. Messages flow both ways until rteval sends `session.close`. rteval then
   closes stdin.
4. The bridge exits with status 0 within 2 s, or it is killed.

A bridge that exits early, or closes stdout, ends the session with a
transport error (the run is a FAIL with the bridge's stderr in the reason).

## rteval → bridge

| type | fields | meaning |
|---|---|---|
| `session.start` | `protocol` (1), `audio` {`codec`: "pcm16", `sample_rate`, `channels`}, `config` {…}, `tools` [{`name`, `arguments`}] | open the session; `config` is the target's config; `tools` are what the scenario offers the agent |
| `audio` | `data` | user audio, paced in real time when the scenario says so |
| `input.text` | `text` | a user text turn |
| `input.commit` | | the current input is complete (push-to-talk end of turn) |
| `response.cancel` | | the client asks the agent to stop |
| `tool.result` | `call_id`, `name`, `result` or `error` | rteval's answer to a `tool.call` |
| `session.close` | | end the session and exit |

## bridge → rteval

| type | fields | meaning |
|---|---|---|
| `session.started` | `protocol` (must be 1), `session_id`, `audio` {…}, `capabilities` [...] | accepted; `audio` may change the format rteval decodes; `capabilities`, if listed, must include everything the targets file declares |
| `audio` | `data` | agent audio |
| `audio.end` | | the current agent audio is finished (optional: rteval also detects silence) |
| `agent.text` | `text`, `final` | what the agent says. Streaming fragments are `final: false` and are joined as is; a whole segment is `final: true` |
| `event` | `name` (canonical), `id`, `attributes` {…} | a target-reported event (below) |
| `tool.call` | `call_id`, `name`, `arguments` | the agent asks to run a tool (needs `agent.tools`) |
| `error` | `code`, `message`, `fatal` | a target error; `fatal: true` ends the session |

### Events

`event.name` must be a canonical name, or rteval records an
`unknown_event` error. These are the ones a bridge reports, each gated by a
capability:

| capability | events |
|---|---|
| `observe.vad` | `vad.speech.started`, `vad.speech.ended`, `vad.eot` |
| `observe.response` | `agent.response.started`, `agent.response.completed`, `agent.response.cancelled` |
| `asr.streaming` | `asr.partial`, `asr.final` (`text`) |
| | `llm.*`, `tts.*`, `translation.*` where the service exposes them |

Do **not** send events rteval records itself: `session.*`, `user.*`,
`agent.audio.started/stopped`, `tool.started/completed/failed`. A
`tool.call` becomes `tool.requested` without an event.

## Time

rteval stamps every message when it arrives, on its own clock. Latencies
are therefore measured as a client sees them, including the bridge's own
overhead. Timestamps from the bridge or the service may go in event
`attributes` for diagnosis; no oracle uses them.

## Faults

Scenario faults apply to the stdio link as they apply to a WebSocket:
network latency and jitter delay messages in both directions (order
preserved), a slow reader delays rteval's reads, and a client disconnect
kills the bridge. A bridge needs no fault support of its own.

## Versioning

`protocol` is an integer. Additions that old bridges can ignore (new
optional fields, new message types) keep the version. Anything else
increments it, and rteval refuses a bridge that echoes a different
version.
