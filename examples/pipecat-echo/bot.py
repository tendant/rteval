# /// script
# requires-python = ">=3.10"
# dependencies = ["pipecat-ai[websocket,silero]>=1.18,<2"]
# ///
"""A real Pipecat bot that costs nothing to run, for trying rteval on
Pipecat before connecting your own bot.

It uses Pipecat's own WebSocket server transport with
ProtobufFrameSerializer, Silero VAD and RTVI (on by default in
PipelineTask). In place of STT, LLM and TTS, a step answers every user turn
with "I heard you." and 3 s of tone, and stops when the user starts
speaking, as a Pipecat bot does. Turns end on VAD silence alone, not
Pipecat's default smart turn model.

usage:
  uv run examples/pipecat-echo/bot.py [port]        # default port 8765
  rteval bench voice-agent-smoke --targets my-pipecat-bot
"""

import asyncio
import math
import struct
import sys

from pipecat.audio.vad.silero import SileroVADAnalyzer
from pipecat.frames.frames import (
    OutputAudioRawFrame,
    TTSStartedFrame,
    TTSStoppedFrame,
    TTSTextFrame,
    UserStartedSpeakingFrame,
    UserStoppedSpeakingFrame,
    VADUserStartedSpeakingFrame,
    VADUserStoppedSpeakingFrame,
)
from pipecat.pipeline.pipeline import Pipeline
from pipecat.pipeline.runner import PipelineRunner
from pipecat.pipeline.task import PipelineParams, PipelineTask
from pipecat.processors.audio.vad_processor import VADProcessor
from pipecat.processors.frame_processor import FrameDirection, FrameProcessor
from pipecat.serializers.protobuf import ProtobufFrameSerializer
from pipecat.transports.websocket.server import (
    SingleClientWebsocketServerParams,
    SingleClientWebsocketServerTransport,
)

RATE = 16000


def tone(seconds: float) -> bytes:
    n = int(RATE * seconds)
    return b"".join(struct.pack("<h", int(12000 * math.sin(2 * math.pi * 440 * i / RATE))) for i in range(n))


REPLY = tone(3.0)
CHUNK = RATE * 2 // 50  # 20 ms


class Echo(FrameProcessor):
    async def process_frame(self, frame, direction: FrameDirection):
        await super().process_frame(frame, direction)
        if isinstance(frame, VADUserStartedSpeakingFrame):
            await self.push_frame(frame, direction)
            await self.broadcast_frame(UserStartedSpeakingFrame)
            await self.broadcast_interruption()
            return
        if isinstance(frame, VADUserStoppedSpeakingFrame):
            await self.push_frame(frame, direction)
            await self.broadcast_frame(UserStoppedSpeakingFrame)
            await self.push_frame(TTSStartedFrame())
            text = TTSTextFrame("I heard you.", text_type="sentence")
            text.will_be_spoken = True  # as a TTS service marks the text it speaks
            for n, i in enumerate(range(0, len(REPLY), CHUNK)):
                await self.push_frame(OutputAudioRawFrame(audio=REPLY[i : i + CHUNK], sample_rate=RATE, num_channels=1))
                if n == 0:
                    await self.push_frame(text)
            await self.push_frame(TTSStoppedFrame())
            return
        await self.push_frame(frame, direction)


async def main(port: int):
    transport = SingleClientWebsocketServerTransport(
        params=SingleClientWebsocketServerParams(
            audio_in_enabled=True,
            audio_out_enabled=True,
            audio_in_sample_rate=RATE,
            audio_out_sample_rate=RATE,
            serializer=ProtobufFrameSerializer(),
        ),
        host="127.0.0.1",
        port=port,
    )
    pipeline = Pipeline([transport.input(), VADProcessor(vad_analyzer=SileroVADAnalyzer()), Echo(), transport.output()])
    task = PipelineTask(pipeline, params=PipelineParams(audio_in_sample_rate=RATE, audio_out_sample_rate=RATE))
    await PipelineRunner(handle_sigint=True).run(task)


if __name__ == "__main__":
    asyncio.run(main(int(sys.argv[1]) if len(sys.argv) > 1 else 8765))
