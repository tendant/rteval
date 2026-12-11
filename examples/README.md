# Example agents

Two real agents on real frameworks that cost nothing to run, for trying
rteval on Pipecat or LiveKit before connecting your own agent. In place
of speech-to-text, an LLM and TTS, each answers every turn with a fixed
sentence spoken as a tone. Everything else (transport, VAD, turn taking,
interruptions) is the framework's own.

Run them from the repository root, where `targets.yaml` has the
`my-pipecat-bot` and `my-livekit-agent` entries. [uv](https://docs.astral.sh/uv/)
installs each one's packages on first use.

## Pipecat: `pipecat-echo`

Pipecat's WebSocket server transport with `ProtobufFrameSerializer`,
Silero VAD and RTVI. Answers with 3 s of tone; turns end on VAD silence.

```bash
uv run examples/pipecat-echo/bot.py                 # listens on ws://localhost:8765
rteval bench voice-agent-smoke --targets my-pipecat-bot
```

Expect basic-conversation to pass at about 250–300 ms. Barge-in lands
around the 300 ms budget (Silero's 0.2 s start plus Pipecat's
interruption), so it may fail with a hint naming the setting.

## LiveKit: `livekit-tone`

A LiveKit Agents `AgentSession` with Silero VAD and LiveKit's default turn
handling. Needs a LiveKit server; locally that is
`brew install livekit` and then `livekit-server --dev`.

```bash
livekit-server --dev &
uv run examples/livekit-tone/agent.py start
rteval bench voice-agent-smoke --targets my-livekit-agent
```

Expect basic-conversation to pass at about 850 ms and barge-in to fail:
on defaults LiveKit Agents ignore interruptions for the first 3 s the
agent speaks in a session. The hint under the failure names the
settings; try them:

```bash
AEC_WARMUP=0 uv run examples/livekit-tone/agent.py start                       # about 760 ms
AEC_WARMUP=0 MIN_INTERRUPTION=0.05 uv run examples/livekit-tone/agent.py start  # about 310-350 ms
```

The first time it may print errors about LiveKit Cloud's turn detector
and adaptive interruption (401 without Cloud credentials); the agent falls
back to its local turn detector and VAD-based interruption.
