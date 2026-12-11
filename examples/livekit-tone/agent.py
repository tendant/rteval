# /// script
# requires-python = ">=3.10"
# dependencies = ["livekit-agents[silero]>=1.9,<2"]
# ///
"""A real LiveKit agent that costs nothing to run, for trying rteval on
LiveKit before connecting your own agent.

It runs a LiveKit Agents AgentSession (Silero VAD, LiveKit's turn handling,
interruptions, room I/O) with stand-in STT, LLM and TTS that call no
service: every user turn is answered with a fixed sentence, spoken as a
2 s tone. Everything else is LiveKit's defaults, so rteval sees what it
would see from an agent with default settings.

usage (with a local server: brew install livekit; livekit-server --dev):
  uv run examples/livekit-tone/agent.py start
  rteval bench voice-agent-smoke --targets my-livekit-agent

On defaults barge-in-basic fails: LiveKit Agents ignore interruptions for
the first 3 s the agent speaks in a session. Try the settings the hint
names:
  AEC_WARMUP=0 uv run examples/livekit-tone/agent.py start
  AEC_WARMUP=0 MIN_INTERRUPTION=0.05 uv run examples/livekit-tone/agent.py start

LIVEKIT_URL, LIVEKIT_API_KEY and LIVEKIT_API_SECRET default to
livekit-server --dev's. AGENT_NAME registers the agent with a name (then
set LIVEKIT_AGENT_NAME for rteval).
"""

import math
import os
import struct
import uuid

from livekit import agents
from livekit.agents import Agent, AgentSession, WorkerOptions, cli, llm, stt, tts
from livekit.agents.types import DEFAULT_API_CONNECT_OPTIONS
from livekit.plugins import silero

REPLY = "I heard you; this is the tone agent."
RATE = 24000


class FakeSTT(stt.STT):
    """Hears "hello there" in every turn."""

    def __init__(self):
        super().__init__(capabilities=stt.STTCapabilities(streaming=False, interim_results=False))

    async def _recognize_impl(self, buffer, *, language=None, conn_options):
        return stt.SpeechEvent(
            type=stt.SpeechEventType.FINAL_TRANSCRIPT,
            alternatives=[stt.SpeechData(language="en", text="hello there")],
        )


class FakeStream(llm.LLMStream):
    async def _run(self):
        self._event_ch.send_nowait(
            llm.ChatChunk(id=str(uuid.uuid4()), delta=llm.ChoiceDelta(role="assistant", content=REPLY))
        )


class FakeLLM(llm.LLM):
    """Answers every turn with REPLY."""

    def chat(self, *, chat_ctx, tools=None, conn_options=DEFAULT_API_CONNECT_OPTIONS, **kw):
        return FakeStream(self, chat_ctx=chat_ctx, tools=tools or [], conn_options=conn_options)


TONE = b"".join(struct.pack("<h", int(8000 * math.sin(2 * math.pi * 440 * i / RATE))) for i in range(RATE * 2))


class ToneStream(tts.ChunkedStream):
    async def _run(self, output_emitter):
        output_emitter.initialize(request_id=str(uuid.uuid4()), sample_rate=RATE, num_channels=1, mime_type="audio/pcm")
        output_emitter.push(TONE)
        output_emitter.flush()


class ToneTTS(tts.TTS):
    """Speaks any text as 2 s of 440 Hz tone."""

    def __init__(self):
        super().__init__(capabilities=tts.TTSCapabilities(streaming=False), sample_rate=RATE, num_channels=1)

    def synthesize(self, text, *, conn_options=DEFAULT_API_CONNECT_OPTIONS):
        return ToneStream(tts=self, input_text=text, conn_options=conn_options)


async def entrypoint(ctx: agents.JobContext):
    opts = {}
    if "AEC_WARMUP" in os.environ:
        opts["aec_warmup_duration"] = float(os.environ["AEC_WARMUP"])
    if "MIN_INTERRUPTION" in os.environ:
        opts["turn_handling"] = {"interruption": {"min_duration": float(os.environ["MIN_INTERRUPTION"])}}
    session = AgentSession(stt=FakeSTT(), llm=FakeLLM(), tts=ToneTTS(), vad=silero.VAD.load(), **opts)
    await session.start(room=ctx.room, agent=Agent(instructions="Answer briefly."))


if __name__ == "__main__":
    os.environ.setdefault("LIVEKIT_URL", "ws://localhost:7880")
    os.environ.setdefault("LIVEKIT_API_KEY", "devkey")
    os.environ.setdefault("LIVEKIT_API_SECRET", "secret")
    cli.run_app(WorkerOptions(entrypoint_fnc=entrypoint, agent_name=os.environ.get("AGENT_NAME", "")))
