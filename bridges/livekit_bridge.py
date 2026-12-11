#!/usr/bin/env python3
# /// script
# requires-python = ">=3.10"
# dependencies = ["livekit>=1.0", "livekit-api>=1.0"]
# ///
"""Tests a LiveKit agent as a caller: rteval's external adapter protocol (v1)
on stdin/stdout, a LiveKit room on the other side.

Per session the bridge joins a new room as a caller, publishes the caller's
audio as a microphone track, and waits for the agent to join and publish
its audio. The agent is dispatched by name (config agent_name, explicit
dispatch) or, without a name, by LiveKit's automatic dispatch to every new
room. Between the caller's lines the bridge streams silence, as a live
microphone does, so the agent's VAD ends turns as it would on a call.

It reports what LiveKit agents publish in the room:

  * the agent's audio,
  * what the agent says (lk.transcription text streams) as agent.text,
  * what the agent heard (the same topic, on the caller's track) as
    asr.partial / asr.final,
  * the agent starting to think (lk.agent.state "thinking") as llm.started.

A text turn goes to the agent as a chat message (topic lk.chat).

targets.yaml:

  my-livekit-agent:
    adapter: external
    command: ["uv", "run", "--script", "bridges/livekit_bridge.py"]
    capabilities: [audio.input, audio.output, text.input, agent.realtime,
                   agent.interruption, observe.agent_text, asr.streaming]
    config:
      url: ws://localhost:7880
      api_key: ${LIVEKIT_API_KEY}
      api_secret: ${LIVEKIT_API_SECRET}
      agent_name: ""            # set for agents registered with agent_name
      output_vad_threshold: "0.01"

uv installs the two packages on first use; with python3 instead, install
them first: pip install livekit livekit-api. See docs/external-adapter.md.
"""

import asyncio
import base64
import json
import os
import sys
import threading
import uuid

PROTOCOL = 1
FRAME_MS = 10
CAPABILITIES = ["audio.input", "audio.output", "text.input", "agent.realtime",
                "agent.interruption", "observe.agent_text", "asr.streaming"]

out_lock = threading.Lock()


def send(msg):
    line = json.dumps(msg, separators=(",", ":"))
    with out_lock:
        sys.stdout.write(line + "\n")
        sys.stdout.flush()


def log(*args):
    print("livekit-bridge:", *args, file=sys.stderr, flush=True)


def fatal(code, message):
    send({"type": "error", "code": code, "message": message, "fatal": True})
    log(message)


try:
    from livekit import api, rtc
except ImportError:
    fatal("bridge", "the livekit and livekit-api packages are missing: run the bridge with "
          "uv run --script, or pip install livekit livekit-api")
    sys.exit(1)

STATE = "lk.agent.state"
TRANSCRIPTION = "lk.transcription"
TRACK_ID = "lk.transcribed_track_id"
FINAL = "lk.transcription_final"


class Bridge:
    def __init__(self, loop, start):
        self.loop = loop
        audio = start.get("audio") or {}
        self.rate = int(audio.get("sample_rate") or 16000)
        if int(audio.get("channels") or 1) != 1:
            raise ValueError("the bridge sends mono audio only")
        self.cfg = start.get("config") or {}
        self.room = rtc.Room(loop=loop)
        self.mic_sid = None
        self.agent = None
        self.agent_audio = asyncio.Event()
        # Set once session.started is out: nothing may come before it.
        self.started = asyncio.Event()
        self.pending = bytearray()
        self.closing = False
        self.seq = 0
        self.tasks = set()

    def spawn(self, coro):
        t = asyncio.ensure_future(coro)
        self.tasks.add(t)
        t.add_done_callback(self.tasks.discard)

    def event(self, name, **attrs):
        if not self.started.is_set():
            return
        self.seq += 1
        send({"type": "event", "name": name, "id": "evt_%d" % self.seq, "attributes": attrs})

    def token(self, room):
        key, secret = self.cfg.get("api_key", ""), self.cfg.get("api_secret", "")
        if not key or not secret:
            raise ValueError("config api_key and api_secret are needed to join a room")
        t = (api.AccessToken(key, secret)
             .with_identity("rteval-caller-" + uuid.uuid4().hex[:8])
             .with_name("rteval caller")
             .with_grants(api.VideoGrants(room_join=True, room=room)))
        name = self.cfg.get("agent_name", "")
        if name:
            t = t.with_room_config(api.RoomConfiguration(
                agents=[api.RoomAgentDispatch(agent_name=name)]))
        return t.to_jwt()

    async def open(self):
        url = self.cfg.get("url") or os.environ.get("LIVEKIT_URL", "")
        if not url:
            raise ValueError("config url is needed: the LiveKit server, e.g. ws://localhost:7880")
        room = self.cfg.get("room_prefix", "rteval-") + uuid.uuid4().hex[:10]
        r = self.room
        r.on("track_subscribed", self.on_track)
        r.on("participant_connected", self.on_participant)
        r.on("participant_disconnected", self.on_left)
        r.on("participant_attributes_changed", self.on_attributes)
        r.register_text_stream_handler(TRANSCRIPTION, self.on_transcription)
        await r.connect(url, self.token(room), rtc.RoomOptions(auto_subscribe=True))
        for p in r.remote_participants.values():
            self.on_participant(p)
        # A short queue: capture_frame then paces the microphone in real
        # time, and the caller's speech waits behind at most this much.
        self.source = rtc.AudioSource(self.rate, 1, queue_size_ms=50)
        track = rtc.LocalAudioTrack.create_audio_track("caller", self.source)
        pub = await r.local_participant.publish_track(
            track, rtc.TrackPublishOptions(source=rtc.TrackSource.SOURCE_MICROPHONE))
        self.mic_sid = pub.sid
        self.spawn(self.microphone())
        wait = float(self.cfg.get("ready_timeout", "12"))
        try:
            await asyncio.wait_for(self.agent_audio.wait(), wait)
        except asyncio.TimeoutError:
            hint = ("is an agent registered with agent_name %r?" % self.cfg["agent_name"]
                    if self.cfg.get("agent_name") else
                    "is an agent worker running? An agent registered with an agent_name "
                    "is only dispatched by name: set config agent_name")
            raise TimeoutError("no agent joined room %s and published audio within %gs: %s"
                               % (room, wait, hint))
        log("room %s, agent %s" % (room, self.agent.identity))
        return room

    def on_participant(self, p):
        if self.agent is None and p.kind == rtc.ParticipantKind.PARTICIPANT_KIND_AGENT:
            self.agent = p

    def on_left(self, p):
        if self.agent is not None and p.identity == self.agent.identity and not self.closing:
            fatal("transport", "the agent left the room")

    def on_track(self, track, pub, p):
        if track.kind != rtc.TrackKind.KIND_AUDIO:
            return
        if self.agent is None:
            self.on_participant(p)
        if self.agent is None or p.identity != self.agent.identity:
            return
        self.spawn(self.speaker(track))
        self.agent_audio.set()

    def on_attributes(self, changed, p):
        if self.agent is not None and p.identity == self.agent.identity and changed.get(STATE) == "thinking":
            self.event("llm.started", source="lk.agent.state")

    def on_transcription(self, reader, sender):
        self.spawn(self.transcription(reader))

    async def transcription(self, reader):
        text = await reader.read_all()
        attrs = dict(reader.info.attributes or {})
        if not text.strip():
            return
        if self.mic_sid and attrs.get(TRACK_ID) == self.mic_sid:
            final = attrs.get(FINAL) == "true"
            self.event("asr.final" if final else "asr.partial", text=text)
        elif self.started.is_set():
            send({"type": "agent.text", "text": text, "final": True})

    async def speaker(self, track):
        await self.started.wait()
        stream = rtc.AudioStream.from_track(track=track, sample_rate=self.rate, num_channels=1)
        async for ev in stream:
            send({"type": "audio", "data": base64.b64encode(bytes(ev.frame.data)).decode()})

    async def microphone(self):
        n = self.rate * FRAME_MS // 1000
        silence = bytes(2 * n)
        while not self.closing:
            chunk = bytes(self.pending[:2 * n])
            del self.pending[:2 * n]
            if len(chunk) < 2 * n:
                chunk += silence[len(chunk):]
            await self.source.capture_frame(rtc.AudioFrame(chunk, self.rate, 1, n))

    async def text(self, text):
        await self.room.local_participant.send_text(text, topic="lk.chat")

    async def close(self):
        self.closing = True
        for t in list(self.tasks):
            t.cancel()
        await self.room.disconnect()


def read_lines(loop, q):
    for line in sys.stdin:
        loop.call_soon_threadsafe(q.put_nowait, line)
    loop.call_soon_threadsafe(q.put_nowait, None)


async def main():
    loop = asyncio.get_running_loop()
    q = asyncio.Queue()
    threading.Thread(target=read_lines, args=(loop, q), daemon=True).start()
    bridge = None
    while True:
        line = await q.get()
        if line is None:
            break
        try:
            msg = json.loads(line)
        except ValueError:
            continue
        kind = msg.get("type")
        if kind == "session.start":
            if msg.get("protocol") != PROTOCOL:
                fatal("protocol", "protocol %r; this bridge speaks %d" % (msg.get("protocol"), PROTOCOL))
                return
            try:
                bridge = Bridge(loop, msg)
                room = await bridge.open()
            except Exception as e:
                fatal("connect", str(e) or type(e).__name__)
                if bridge is not None:
                    await bridge.close()
                return
            send({"type": "session.started", "protocol": PROTOCOL, "session_id": room,
                  "audio": {"codec": "pcm16", "sample_rate": bridge.rate, "channels": 1},
                  "capabilities": CAPABILITIES})
            bridge.started.set()
        elif bridge is None:
            continue
        elif kind == "audio":
            bridge.pending += base64.b64decode(msg.get("data", ""))
        elif kind == "input.text":
            await bridge.text(msg.get("text", ""))
        elif kind == "session.close":
            break
        # input.commit and response.cancel: a caller can do neither on a
        # LiveKit call; the agent's VAD ends turns, speech interrupts.
    if bridge is not None:
        await bridge.close()


if __name__ == "__main__":
    asyncio.run(main())
