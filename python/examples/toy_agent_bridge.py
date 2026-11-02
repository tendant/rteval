#!/usr/bin/env python3
"""A toy voice agent behind the rteval external adapter protocol (v1).

This is an example bridge: what a team writes to put a service rteval has
no adapter for under test. A real bridge would forward audio to its service
and translate the service's responses into protocol messages; this one
plays a toy agent itself so the protocol can be exercised with nothing but
the Python standard library:

  * energy VAD on incoming audio (vad.speech.started / ended / eot),
  * a spoken reply (a tone) after end of turn, with its text (agent.text),
  * barge-in: user speech during a reply stops it (agent.response.cancelled).

Protocol: one JSON object per line on stdin (from rteval) and stdout (to
rteval); stderr is free for logs (rteval keeps it as bridge.log). Audio is
PCM16 little-endian, base64 in {"type": "audio", "data": ...}. See
docs/external-adapter.md.

targets.yaml:

  toy-agent:
    adapter: external
    command: ["python3", "python/examples/toy_agent_bridge.py"]
    capabilities: [audio.input, audio.output, text.input, agent.realtime,
                   agent.interruption, observe.vad, observe.response,
                   observe.agent_text]
"""

import array
import base64
import json
import math
import os
import sys
import threading
import time

PROTOCOL = 1
CAPABILITIES = [
    "audio.input", "audio.output", "text.input", "agent.realtime",
    "agent.interruption", "observe.vad", "observe.response", "observe.agent_text",
]

VAD_THRESHOLD = 0.02      # RMS (full scale 1.0) above which a frame is speech
VAD_SILENCE = 0.3         # seconds after the last speech frame -> end of turn
RESPONSE_DELAY = 0.15     # end of turn -> first reply audio
RESPONSE_DURATION = 1.5   # seconds of reply audio
STOP_LATENCY = 0.08       # user speech during a reply -> reply stops
FRAME = 0.02              # reply pacing
TONE_HZ = 660.0
REPLY_TEXT = "I am a toy agent; I heard you."

_out = threading.Lock()


def send(msg):
    line = json.dumps(msg, separators=(",", ":"))
    with _out:
        sys.stdout.write(line + "\n")
        sys.stdout.flush()


def log(*args):
    print("toy-agent:", *args, file=sys.stderr, flush=True)


def rms(pcm):
    samples = array.array("h")
    samples.frombytes(pcm[: len(pcm) - len(pcm) % 2])
    if sys.byteorder == "big":
        samples.byteswap()
    if not samples:
        return 0.0
    return math.sqrt(sum(s * s for s in samples) / len(samples)) / 32768.0


def tone(rate, channels, seconds):
    n = int(rate * seconds)
    samples = array.array("h", (int(0.3 * 32767 * math.sin(2 * math.pi * TONE_HZ * i / rate)) for i in range(n)))
    if channels > 1:
        samples = array.array("h", (s for s in samples for _ in range(channels)))
    if sys.byteorder == "big":
        samples.byteswap()
    return samples.tobytes()


class Agent:
    def __init__(self, rate, channels):
        self.rate, self.channels = rate, channels
        self.frame = tone(rate, channels, FRAME)
        self.lock = threading.Lock()
        self.speaking = False
        self.eot_timer = None
        self.stop_timer = None
        self.reply = None          # (thread, cancel event) while replying
        self.utterance = 0
        self.event_seq = 0

    def event(self, name, **attrs):
        with self.lock:
            self.event_seq += 1
            attrs["utterance"] = self.utterance
            seq = self.event_seq
        send({"type": "event", "name": name, "id": "evt_%d" % seq, "attributes": attrs})

    # --- input ---

    def audio(self, pcm):
        if rms(pcm) < VAD_THRESHOLD:
            return
        started = False
        with self.lock:
            if not self.speaking:
                self.speaking = True
                self.utterance += 1
                started = True
            if self.eot_timer:
                self.eot_timer.cancel()
            self.eot_timer = threading.Timer(VAD_SILENCE, self.end_of_speech)
            self.eot_timer.start()
            if self.reply and not self.stop_timer:
                self.stop_timer = threading.Timer(STOP_LATENCY, self.cancel, args=("barge_in",))
                self.stop_timer.start()
        if started:
            self.event("vad.speech.started")

    def end_of_speech(self):
        with self.lock:
            if not self.speaking:
                return
            self.speaking = False
        self.event("vad.speech.ended")
        self.end_of_turn()

    def text(self, text):
        with self.lock:
            self.utterance += 1
        self.event("asr.final", text=text)
        self.end_of_turn()

    def commit(self):
        with self.lock:
            speaking = self.speaking
            if self.eot_timer:
                self.eot_timer.cancel()
        if speaking:
            self.end_of_speech()

    # --- output ---

    def end_of_turn(self):
        self.event("vad.eot")
        self.cancel("new_input")
        stop = threading.Event()
        t = threading.Thread(target=self.respond, args=(stop,), daemon=True)
        with self.lock:
            self.reply = (t, stop)
        t.start()

    def respond(self, stop):
        if stop.wait(RESPONSE_DELAY):
            return
        self.event("agent.response.started")
        send({"type": "agent.text", "text": REPLY_TEXT, "final": True})
        start = time.monotonic()
        n = 0
        while n * FRAME < RESPONSE_DURATION:
            if stop.wait(max(0.0, start + n * FRAME - time.monotonic())):
                return
            send({"type": "audio", "data": base64.b64encode(self.frame).decode()})
            n += 1
        with self.lock:
            if not self.reply or self.reply[1] is not stop:
                return
            self.reply = None
            if self.stop_timer:
                self.stop_timer.cancel()
                self.stop_timer = None
        send({"type": "audio.end"})
        self.event("agent.response.completed")

    def cancel(self, reason):
        with self.lock:
            reply, self.reply = self.reply, None
            if self.stop_timer:
                self.stop_timer.cancel()
                self.stop_timer = None
        if not reply:
            return
        thread, stop = reply
        stop.set()
        if thread is not threading.current_thread():
            thread.join()
        send({"type": "audio.end"})
        self.event("agent.response.cancelled", reason=reason)

    def close(self):
        with self.lock:
            if self.eot_timer:
                self.eot_timer.cancel()
        self.cancel("closed")


def main():
    global STOP_LATENCY, RESPONSE_DELAY
    import argparse
    ap = argparse.ArgumentParser(description="toy voice agent bridge (rteval external protocol v1)")
    ap.add_argument("--stop-latency", type=float, default=STOP_LATENCY, help="seconds from user speech to reply stopping")
    ap.add_argument("--response-delay", type=float, default=RESPONSE_DELAY, help="seconds from end of turn to reply audio")
    args = ap.parse_args()
    STOP_LATENCY, RESPONSE_DELAY = args.stop_latency, args.response_delay
    agent = None
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            msg = json.loads(line)
        except ValueError as e:
            log("bad line:", e)
            continue
        kind = msg.get("type")
        if agent is None:
            if kind != "session.start":
                log("expected session.start, got", kind)
                return 2
            if msg.get("protocol") != PROTOCOL:
                send({"type": "error", "code": "protocol", "fatal": True,
                      "message": "this bridge speaks protocol %d, got %r" % (PROTOCOL, msg.get("protocol"))})
                return 2
            audio = msg.get("audio") or {}
            rate, channels = audio.get("sample_rate", 16000), audio.get("channels", 1)
            agent = Agent(rate, channels)
            send({"type": "session.started", "protocol": PROTOCOL, "session_id": "toy-%d" % os.getpid(),
                  "audio": {"codec": "pcm16", "sample_rate": rate, "channels": channels},
                  "capabilities": CAPABILITIES})
            log("session started at %d Hz" % rate)
            continue
        if kind == "audio":
            agent.audio(base64.b64decode(msg.get("data", "")))
        elif kind == "input.text":
            agent.text(msg.get("text", ""))
        elif kind == "input.commit":
            agent.commit()
        elif kind == "response.cancel":
            agent.cancel("client")
        elif kind == "session.close":
            break
        else:
            # The protocol requires bridges to ignore what they do not know.
            log("ignoring message type", kind)
    if agent:
        agent.close()
    log("session closed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
