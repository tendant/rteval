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
| 3. Full | `benchmarks/voice-agent-full.yaml` | 10 × ~10 scenarios | ~1 h | Areas 1–4 above: turn-taking, task, hearing, failures |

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
a new target end to end. **Done 2026-12-04.**

**B2 — Cutting the user off.** Fixture `pause-in-turn.wav`: "I'd like to
book a table" + 1 s silence + "for four people at seven." Scenario
`scenarios/turn-taking/pause-in-turn.yaml`: no `agent.audio.started`
between the user's audio starting and ending (`count` with a new
`between` window; a latency check cannot see an answer that starts
before the turn ends), plus `pause_response_latency_ms` with a budget
that only catches no answer. The PASS rate is Full Duplex Bench's
"pause handling". Not a golden: the mocks end a turn after 300 ms of
silence and cut in by design; `TestTurnTaking` runs the default mock
(FAIL on the cut-in check only) and `vad_silence=1500ms` (PASS) on both
mock protocols. **Done 2026-12-04.**

**B3 — Stopping for the wrong reason.** Fixtures `uh-huh.wav` and
`cough.wav` (300 ms of seeded pink noise, as loud as speech). Scenarios
`scenarios/turn-taking/backchannel.yaml` and `noise-burst.yaml`: as
`barge-in-basic`, but the second sound is "uh-huh" or the cough, and
the agent must keep talking. New oracle `agent_speech`: how long the
reply playing when the sound starts goes on within a window (`after:
user.audio.started, occurrence: latest, window: 3s, gte: 2s`). Only that
reply counts: intervals continue it while gaps stay under `max_gap`
(700 ms, longer than sentence pauses) and the target reports no new
`agent.response.started`, so an agent that stops and then answers the
"uh-huh" is not credited with the new reply. Metrics
`talk_after_backchannel_ms` and `talk_after_noise_ms`; the PASS rate is
Full Duplex Bench's "backchannel handling". Mock knob `min_barge_in`:
yield only to speech that lasts that long (it also replaces the Zoom
mock's immediate cancel on `speech_started`). `TestTurnTaking` checks the
default mocks FAIL on `agent_speech` only and `min_barge_in=800ms` PASSes.
Note for Zoom: the service cancels its reply on `speech_started` itself
(2026-11-03), and the adapter cancels too unless `client_cancel: "false"`,
so a Zoom FAIL here is the service's own VAD treating the sound as an
interruption. **Done 2026-12-04.**

For B2 and B3, consider Full Duplex Bench's public audio samples in
place of our TTS fixtures, so the rates compare with published ones;
check their licence first.

**B4 — Task success.** `scenarios/real/booking-voice.yaml`: the booking
correction spoken (request, correction, "yes" as audio fixtures), with a
policy in the scenario's `instructions:` (read back and confirm before
acting) and argument formats in the tool's `descriptions:`, as τ-Voice
gives each domain. Pass is the final state: one booking, date and time,
one check each, so the report shows each argument's accuracy. Without a
`state_url` the runner writes the calls it answered as the state.
`benchmarks/voice-agent-tasks.yaml` runs it 10 times. Zoom: 9/10, the
miss a phrase the scripted user lacked (results/README.md, 2026-12-05).
**Done 2026-12-05.**

**B4b — Tools for GPT-Live through delegation.** GPT-Live does not call
tools itself: it delegates to a backend (`session.delegation.created`,
recorded today as a `delegation` tool call with no name or arguments).
Artificial Analysis scores it on τ-Voice this way, with Sierra's
defaults and instructions to hand tool calls to the backend model. So
GPT-Live is not SKIPped: the runner plays the backend, an LLM given the
scenario's tools and the conversation so far, which makes the real tool
calls against the scenario's world and returns the result to GPT-Live
as commentary. *Done:* the B4 scenario scored the same way on both
providers.

`openai-live-tools` in `targets.yaml` sets the backend (`backend_url`,
`backend_model`, default `gpt-4o-mini`). GPT-Live with tools: booking
9/10, hearing 28/30, every miss a phone number misheard by GPT-Live
(results/README.md, 2026-12-07). **Done 2026-12-07.**

At scale (τ-Voice runs 150 tasks) B4 needs an LLM-driven simulated
caller, which is still pending; until then it is a few scripted dialogs.

**B5 — Hearing.** `scenarios/hearing/`: a caller gives a name, a phone
number, a date and an amount, captured through a tool call (one check
per detail), in clean, phone (`codec: g711u`) and noisy (`snr_db: 10`,
`noise_tail` so the noise outlasts the user) audio. `variant_of:` ties
the variants together and the HTML report scores each detail per
condition and in all of them, as τ-Entity does. Phone and noisy
variants of `pause-in-turn` show whether audio changes cutting in.
`benchmarks/voice-agent-hearing.yaml` runs all six. Zoom heard every
detail in every condition, so the test needs harder audio and details
to separate providers (results/README.md, 2026-12-06). **Done
2026-12-06.**

**B6 — Failures and cost in the report.** Per target, over every
session: errors (runs that went wrong; they still invalidate a
benchmark), no answer (an agent event a check waited for never came:
censored, or `missing_to_event` in older runs; a result about the target),
and billed audio from `usage_audio_seconds`, per session and, where run
directories give session length, per minute of session. The text bench
report prints it under the targets; the HTML report puts it at the top
of Run health. No prices: billed audio times a provider's rate is the
cost. **Done 2026-12-04.**

**B7 — Full level.** `benchmarks/voice-agent-full.yaml`: B1's two latency
scenarios, B2–B5, and interruption handling (Full Duplex Bench's "user
interruption handling"): barge-in latency only says how fast the agent
stops, not whether its next answer takes up the new topic.
`scenarios/turn-taking/interruption-topic.yaml` interrupts as
`barge-in-basic` does ("Actually, make that New York instead") and a
blocking judge decides whether the answer after the interruption is
about New York; `conversation-correction` makes the same correction
between turns. `rteval bench --judge` picks the judge. A deciding
oracle that SKIPs (a blocking judge without `--judge`) now SKIPs the
scenario rather than letting it PASS. `TestInterruptionTopic` checks
PASS, FAIL and SKIP on the three mock protocols. *Done:* run once
against GPT-Live (`openai-live-tools`) and Zoom, findings in
`results/README.md`.
Run 2026-12-07: both 10/10 on interruption handling, the full table in
results/README.md. **Done 2026-12-07.**

Order: B1 → B2 → B3 → B6 → B4 → B5 → B4b → B7. B1–B3 are cheap and cover the
area callers notice most; B4 needs the most fixture and scenario work.
Later, separately: long sessions (10+ min, latency drift across turns)
and a load run at 10/25/50 concurrent sessions.

## Comparison with Artificial Analysis

Their speech-to-speech methodology
(<https://artificialanalysis.ai/methodology/speech-to-speech-benchmarking>,
read 2026-12-04) weights four parts equally: speech reasoning (Big Bench
Audio, 1,000 spoken questions, LLM-judged), agentic tasks (τ-Voice 2.0:
airline, retail and telecom, 50 tasks each, pass on final database
state, 3 trials), human preference (Arena), and task success from the
Arena conversations. τ-Entity checks spoken-detail capture across
clean, noisy and effects audio. Full Duplex Bench (pause, backchannel,
turn-taking and interruption handling) was in the index until v2.0.

- **Latency is where rteval is ahead.** Their one speed figure is time
  to first audio, averaged over the reasoning questions, with no stated
  start and end points, end-of-turn detection, barge-in, percentiles or
  network. Keep latency as rteval's main strength.
- **Adopted here:** Full Duplex Bench's rates for B2 and B3, τ-Voice's
  final-state scoring for B4, delegation to a backend for GPT-Live
  (B4b), τ-Entity's all-conditions scoring for B5, interruption
  handling in B7.
- **Not adopted:** speech reasoning measures model intelligence; cite
  their published scores rather than re-running it. Their Arena needs
  human participants.
- **Variance:** they rerun calls that fail for infrastructure reasons.
  That suits pass rates; for latency, rteval keeps treating an ERROR as
  invalidating the benchmark.
