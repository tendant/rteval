# What to benchmark in voice agent providers

What matters most when comparing voice agent providers, ranked by how much
it affects a caller and the choice of provider, with what rteval covers
today. Written 2026-12-04, after the GPT-Live vs Zoom benchmark
(`results/README.md`, 2026-11-03 and 2026-12-04).

The current benchmark (`benchmarks/voice-agent-latency.yaml`) measures
response latency and barge-in latency. Those say whether an agent feels
quick. They do not say whether it hears people correctly, gets the task
right, or stays up.

## Summary

| # | Area | What it answers | rteval today |
|---|---|---|---|
| 1 | Turn-taking | Does it speak and stop at the right moments? | Response and barge-in latency benchmarked; cutting the user off and false stops not tested |
| 2 | Task success | Does it do the right thing? | Machinery done (tools, state, judge, simulated user); run against mocks only |
| 3 | Hearing | Does it still work on phone lines, in noise, with accents? | Audio transforms used for ASR; voice agent bench uses clean TTS only |
| 4 | Reliability | Does it answer every time, over long calls? | Failures counted as lower bounds; no failure-rate figure or long sessions |
| 5 | Load | Does latency hold at many concurrent sessions? | Load runner done; never run against a real provider |
| 6 | Output and cost | Does it sound right, and what does it cost? | Billed audio recorded; not in the bench report |

## 1. Turn-taking

Callers notice this first, and it is where providers differ most.

- **Response latency** (`user.audio.ended` → `agent.audio.started`):
  benchmarked. Report p90/p95 next to the median: Zoom's 3/10 sessions
  over 2 s on 2026-11-03 matter more than its median. Keep end-of-turn
  detection and generation as separate figures where the target reports
  VAD events.
- **Cutting the user off.** The user pauses mid-sentence ("I'd like to
  book… um… a table for four") and the agent starts answering. This is
  the most common complaint about voice agents. *Not tested.* Needs
  fixtures with 600–1200 ms pauses inside one turn and an oracle that
  fails when agent audio starts before the user's turn ends; the figure
  to compare is the cut-off rate per pause length.
- **Stopping for the wrong reason.** The agent should keep talking
  through "uh-huh", "right", a cough or background noise. `barge-in-basic`
  only checks a real interruption; a provider tuned to yield fast may
  also yield to every "mm-hm". *Not tested.* The figure is the false-stop
  rate.
- **Barge-in latency** (`user.audio.started` → `agent.audio.stopped`):
  benchmarked. The figure depends on client behaviour: Zoom's ~300 ms
  holds only for a client that drops unplayed audio on `speech_started`
  (about 0.9 s was queued at each stop, 2026-12-04). The benchmark must
  state which client behaviour it assumes. GPT-Live still needs a run
  with playback timing to see how much of its 1.5 s is queued audio.

## 2. Task success

A fast agent that books the wrong date loses to a slower one that gets
it right.

- **Tool calls:** the right tool, the right arguments, no extra calls,
  sensible behaviour when a tool fails or times out.
- **Spoken details:** names, numbers, dates, amounts, email addresses.
  The `$520.35` fixture bug (2026-09-19) shows how easily these slip.
- **Corrections during a conversation:** "no, Thursday, not Tuesday."
- **Following instructions:** short replies, staying in scope, no
  invented answers.

rteval has what this needs: scenario `tools:`, the `tool_calls`, `state`
and `judge` oracles, the deterministic user simulator, and
`scenarios/golden/dialog/booking-correction.yaml`. All of it runs against
mocks only. No real provider has been benchmarked on task success; this
is the largest gap for anyone choosing a provider.

## 3. Hearing

Phone audio (8 kHz, G.711), background noise, accents, fast or quiet
speakers. The ASR scenarios already apply `send_audio.transform: {sample_rate,
codec: g711u, snr_db}`; the voice agent benchmark sends clean TTS audio
only. Re-running the turn-taking and task scenarios with phone-quality
and noisy variants shows which provider degrades worse, which matters
more than either one's clean-audio figure.

## 4. Reliability

- **Session failure rate:** no answer, errors, dropped connections. One
  GPT-Live session in ten never answered on 2026-11-03; in production
  that matters more than its median latency. Report it as its own
  figure, not only as a lower-bound latency.
- **Connect time:** recorded (`session.created` → `session.connected`);
  Zoom took 1.3 s, GPT-Live 0.6 s.
- **Long sessions:** 10+ minute calls, watching for drift, growing
  latency and silent disconnects. *Not tested.*
- **Repeat runs across days and times of day:** September and November
  runs show drift. `rteval compare` already tests medians between runs.

## 5. Load

How latency grows at 10, 25 and 50 concurrent sessions, and where rate
limits start. `runner/load` exists and validates its own pacing; it has
not been pointed at a real provider. It is expensive, so it belongs at
the end, for providers already shortlisted.

## 6. Output and cost

- **Speech quality:** naturalness, numbers read correctly, no clicks or
  truncated words. Mostly needs a model judge or a person, so it is lower
  priority for an automated benchmark.
- **Cost per minute:** `usage_audio_seconds` is recorded per run; adding
  it to the bench report is close to free.

## Testing levels

Three benchmark files, run the same way. Each level adds to the one
before; every one runs free against the mocks first (`make bench
BENCH=… TARGETS=mock`).

| Level | File | Sessions per target | Time | Answers |
|---|---|---|---|---|
| 1. Smoke | `benchmarks/voice-agent-smoke.yaml` | 1 per scenario | ~2 min | Does the adapter connect, hear, answer and yield? |
| 2. Latency | `benchmarks/voice-agent-latency.yaml` (exists) | 10 × 2 scenarios | ~15 min | How fast does it answer and stop? |
| 3. Full | `benchmarks/voice-agent-full.yaml` | 10 × ~7 scenarios | ~1 h | Areas 1–4 above: turn-taking, task, hearing, failures |

```sh
make bench      BENCH=benchmarks/voice-agent-smoke.yaml  TARGETS=zoom-va PAID=1   # not archived
make bench-paid PAID_BENCH=benchmarks/voice-agent-latency.yaml PAID_TARGETS=openai-live,zoom-va
make bench-paid PAID_BENCH=benchmarks/voice-agent-full.yaml    PAID_TARGETS=openai-live,zoom-va
```

Run level 1 after any adapter or target change, level 2 to compare
speed, and level 3 before a decision. Load (area 5) and long sessions
stay separate runs, for shortlisted providers only.

## Implementation plan

Each step is one PR, with a golden against the mock and a smoke run
against one real target. Already there and not repeated here: p95 and
PASS counts in the bench report, SKIP for a target lacking a scenario's
capabilities, audio transforms.

**B1 — Smoke level.** `benchmarks/voice-agent-smoke.yaml`:
`basic-conversation` and `barge-in-basic`, `repeat: 1`, `warmup: 0`, the
same `measure` settings as the latency bench. *Done:* one command checks
a new target end to end.

**B2 — Cutting the user off.** Fixture `pause-in-turn.wav`: "I'd like to
book a table" + 1 s silence + "for four people at seven." Scenario
`pause-in-turn`: the agent must not start before the user's audio ends.
Needs `gte` on the latency oracle (today `lt`/`lte` only), so the check
is `latency: {from: user.audio.ended, to: agent.audio.started,
occurrence: first, gte: 0ms}`; it also reports response latency after a
paused turn. Mock: a knob that ends the turn on the first silence, to
prove the FAIL. *Done:* golden PASS and FAIL cases; PASS rate per target
in the bench.

**B3 — Stopping for the wrong reason.** Fixtures `uh-huh.wav`,
`mm-hm.wav` and a 300 ms cough-like noise burst. Scenario `backchannel`:
as `barge-in-basic`, but the second utterance is a backchannel; the
agent must keep talking. New oracle `agent_speech`: agent speech time in
a window after an event (`after: user.audio.started, occurrence: latest,
window: 3s, gte: 2s`), built from `agent.audio.started/stopped`, so
sentence pauses do not count as stopping. Metric
`talk_after_backchannel_ms`. *Done:* golden against a mock that yields
to any sound (FAIL) and one with a minimum barge-in length (PASS).

**B4 — Task success.** `scenarios/real/booking-voice.yaml`: the booking
correction (`booking-correction`) spoken, with audio fixtures for the
request, the correction and "yes". Scored by `tool_calls` arguments and
`state` where the target declares `agent.tools` (Zoom), and by the
agent's read-back in its transcript plus `judge` otherwise. GPT-Live has
delegation only, with no tool name or arguments, so its tool scenario
is SKIPped and reported as unsupported, a finding in itself. *Done:* 10
sessions on Zoom with PASS rate and argument accuracy.

**B5 — Hearing.** Phone (`codec: g711u`, 8 kHz) and noisy (`snr_db: 10`)
variants of `basic-conversation` and `pause-in-turn`, as separate
scenario files using the existing `send_audio.transform`. *Done:* the
bench shows each provider's clean vs phone vs noisy figures.

**B6 — Failures and cost in the report.** Per target: sessions that
never answered (censored) and ERRORs as a rate, and billed audio per
session minute from `usage_audio_seconds`. An ERROR stays a
benchmark-invalidating event; a no-answer is a result. *Done:* both in
the text and HTML bench reports.

**B7 — Full level.** `benchmarks/voice-agent-full.yaml` from B2–B5, run
once against GPT-Live and Zoom, findings in `results/README.md`.

Order: B1 → B2 → B3 → B6 → B4 → B5 → B7. B1–B3 are cheap and cover the
area callers notice most; B4 needs the most fixture and scenario work.
Later, separately: long sessions (10+ min, latency drift across turns)
and a load run at 10/25/50 concurrent sessions.
