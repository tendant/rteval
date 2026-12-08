# Results against real targets

Artifacts from runs against real services, kept for comparison over time.
Each run directory is a complete, replayable artifact (`rteval replay
results/<date>/<target>/<id>`): `run.json`, `timeline.jsonl`, `result.json`,
`metrics.json`, `media/` (input fixtures and captured agent audio).

Append new runs with `scripts/save-results.sh` after
`bin/rteval run ... --target <real target> --paid`.

Benchmarks (`bin/rteval bench ... --paid`) are archived whole under
`results/<date>/benchmarks/bench-<name>-<time>/`: `bench.json` (identity,
settings, client, targets, raw values, medians with intervals,
comparisons) and every measured session's artifact. For later analysis:

- `rteval compare --baseline results/A/benchmarks/bench-x --candidate results/B/benchmarks/bench-x`
  tests medians between two dates and warns if the benchmark changed;
- `rteval replay results/<date>/benchmarks/bench-x/<run>` re-judges one
  session; `--scenario` applies new oracles to all of them;
- `aggregates[].values` in `bench.json` holds every observation per
  metric for your own analysis (one per session, in run order per
  target; `settings.run_order` gives the interleaving).

## Findings log

### 2026-09-19 — first real runs (OpenAI GPT-Live `gpt-live-1`, `gpt-4o-transcribe`)

**Protocol.** Both adapters worked unchanged against the live services once
the account had credits: WebSocket upgrade with Bearer auth, `session.start`
→ `session.started`, base64 PCM16 at 16 kHz in both directions, transcript
deltas, `session.close` → `session.closed` with usage. Before credits were
added, both returned well-formed rejections that surfaced as ERROR with the
provider message intact.

**Fixtures.** Sine-tone fixtures are meaningless to a real model: GPT-Live
talked over them, never produced transcript deltas, and did not treat a tone
as an interruption. The agent goldens now use TTS-generated speech
(`fixtures/history-sf.wav`, `actually-new-york.wav`). Separately, the first
ASR fixture had been generated with a shell-expanded `$1` and actually said
"Transfer ,520.35"; three recognisers agreed on "520.35", which is how the
bug was found — the entity oracle flagged it while WER (0.143) passed.

**GPT-Live streams silence continuously** between replies (a 1 s reply
arrived inside ~10 s of near-digital-silence frames). `output_vad_threshold:
0.01` is required for this target; without it `agent.audio.started` fires at
connect and `agent.audio.stopped` only at close.

**GPT-Live does not yield on speech onset.** Barge-in latency
(`user.audio.started` → `agent.audio.stopped`, latest) over four runs of
`barge-in-basic`: **255 ms, 1762 ms, 2544 ms**, and one run where the reply
and the answer to the correction merged into one segment (a 700 ms silence
gap was too long; the default is now 300 ms). The server's own input
transcript timestamps show it had recognised "Actually" ~1.6 s before it
stopped speaking in the 2.5 s case. Typical behaviour: finish the current
sentence, then answer the correction. Against the golden's 300 ms budget
this is a FAIL, and that is the honest verdict; the variance is the reason
to run these scenarios repeatedly (V2).

**Response latency** (`user.audio.ended` → `agent.audio.started`, includes
the service's end-of-turn detection): **1180, 1302, 1245, 1309 ms** over
four `basic-conversation` runs. Budget set to 2 s.

**First repeated run** (`matrix --repeat 3 --paid`, summary in
`2026-09-19/summaries/`): `basic-conversation` 3/3 PASS, response latency
p50 1209 ms / p95 1217 ms — remarkably stable. `barge-in-basic` 0/3 PASS,
barge-in latency p50 2579 ms / p95 4629 ms, consistent with "finish the
sentence, then yield". 42 s of audio billed for the six sessions.

**Client delegation.** With the default `delegation: client`, a question
that needs lookup ("What is the weather like in San Francisco today?")
makes the model say "Let me check." and emit `session.delegation.created`,
which the adapter now records as `tool.requested`. Latency goldens use
self-contained questions and instruct the model never to delegate.

**Load generator.** Scheduler lag over realtime-paced 20 ms frames: max
1.6 ms, p95 1.1 ms (in-process, Apple Silicon).

**ASR.** `gpt-4o-transcribe` on the corrected fixture: WER 0.000, both
entities present; `whisper-1` drops the thousands comma ("$1520.35"),
which the alphanumeric entity comparison tolerates by design.

### 2026-09-19 — TTS (OpenAI `gpt-4o-mini-tts`, voice alloy, WAV)

`generic-tts-http` worked unchanged against `/v1/audio/speech`: 24 kHz mono
WAV, no clipping, and the captured clip transcribes back word-perfectly
through `gpt-4o-transcribe` ("The quick brown fox jumps over the lazy dog,
then rests in the shade."). Time to first audio for the 5.3 s clip: **3.0 s,
1.3 s, ~1.4 s** across three requests (non-streaming, so this is the whole
synthesis time; real-time factor 0.57 → 0.24). The engine pads **~600 ms of
low-level noise floor** before speech onset — for a voice agent that adds
directly to perceived response latency. The golden bounds leading silence at
1 s as a structural check; tighten it per product requirement.

### 2026-09-19 — Translation (OpenAI `gpt-4o-mini` via chat completions)

`generic-text-http` with a chat-completions `body_template` translated
"Transfer $1,520.35 to account 493817 by Friday." to "Überweisen Sie
$1.520,35 auf Konto 493817 bis Freitag." in 1.48 s. The entity oracle
accepts the German number formatting ("1.520,35") because it compares
alphanumerically; a locale-aware check would be a future refinement.

### 2026-09-19 — ASR under degraded conditions (`gpt-4o-transcribe`)

Same fixture and reference, transformed at send time (`send_audio.transform`;
the transmitted audio is what the artifact stores):

| condition | WER | entities | hypothesis |
|---|---|---|---|
| clean 16 kHz | 0.000 | ok | exact |
| 8 kHz G.711 μ-law (`asr-telephony`) | 0.000 | ok | exact |
| white noise 10 dB SNR (`asr-noisy`) | 0.000 | ok | exact |
| white noise −5 dB SNR | 0.000 | ok | exact |
| white noise 0 dB SNR | 0.143 | **1 of 2 missing** | "Transfer $1,**530**.35 to account 493817." |
| white noise −10 dB SNR | 1.000 | 2 of 2 missing | "Nečakaj!" |

The recogniser is robust to narrowband telephony and moderate noise on
clean synthetic speech; near 0 dB it starts substituting digits — an
amount off by ten dollars that WER (0.143 < 0.2) would have passed — and
below that it hallucinates in another language. The −5/0 dB inversion
shows single runs are noisy at the cliff; use `--repeat` there.

### 2026-11-02 — simulated user (OpenAI GPT-Live `gpt-live-1`)

`scenarios/real/conversation-correction` PASSed on the first run. The
agent answered the San Francisco question, the simulated user corrected
it to New York on turn 1, and on turn 2 the agent was on New York, so
the user thanked it and ended. 68 s of audio billed.

- **Output transcript deltas make a usable `agent.text`.** There were 157
  fragments over two answers. Joining them as is (no separator between
  non-final fragments) gave clean text. The earlier space-joined version
  would have split words such as "San Fran cisco".
- **Text runs ahead of audio.** The first fragment arrived about 300 ms
  before the first audio frame, and the last about 800 ms before the
  audio stopped. A turn ending on audio quiet therefore always has its
  full text.
- **Pauses between sentences run 300–700 ms** (`agent.audio.stopped` →
  next `agent.audio.started`, energy-gated at 0.01). A converse `quiet`
  of 800 ms, as in the mock goldens, is at the edge on this target and
  would sometimes split one answer into several turns. 1.5 s gives
  about twice the longest pause, and a reply came 1.5 s after each
  answer ended.
- Response latency to the first question was 1596 ms, a little above
  the 1.1–1.3 s measured in September.

### 2026-11-03 — GPT-Live vs Zoom Voice Agent (`voice-agent-latency`)

First benchmark of the Zoom Voice Agent, and the first run of the two
targets side by side: `rteval bench benchmarks/voice-agent-latency.yaml
--targets openai-live,zoom-va --paid`, 10 interleaved rounds after one
warmup, agent audio timed by playback (`playback: realtime`, gap
200 ms, VAD 0.01). The comparison is
[bench-voice-agent-latency-20261103T154530Z](2026-11-03/benchmarks/bench-voice-agent-latency-20261103T154530Z/).
The earlier run that day (`…145703Z`) was Zoom alone.

| | GPT-Live | Zoom |
|---|---|---|
| response latency, median [95%] | 1365 ms [1206, 1620] ¹ | 1803 ms [1656, 2473] |
| barge-in latency, median [95%] | 1504 ms [1386, 2065] | 304 ms [294, 340] |
| connect (session.created → connected) | 632 ms | 1297 ms |

¹ Re-analysed with the timed-out session counted (below). `bench.json`
as archived says 1321 ms over n=9.

- **GPT-Live answers faster and Zoom yields faster.** GPT-Live answers
  438 ms sooner [+183, +1224], and Zoom stops talking about 1.2 s sooner
  when interrupted. Both differences are clear of noise. Zoom's figure
  is mostly end-of-turn detection: its server VAD reports end of turn
  ~570 ms after the user's audio ends, then generation takes ~1.2 s.
  GPT-Live reports no VAD events, so it gets no breakdown.
- **Zoom's barge-in is the service's own.** `vad.speech.started`,
  `agent.response.cancelled` and the end of agent audio come within
  7 ms of one another, ~300 ms into the interruption. Half its sessions
  FAIL the golden's 300 ms budget by 9–140 ms: the budget sits right on
  Zoom's median.
- **GPT-Live still finishes its phrase before yielding, as in
  September.** The interruptions take effect: every transcript is cut
  mid-phrase ("San Francisco grew rapidly during") before the answer
  about New York. Uninterrupted replies run 3.7–4.9 s of continuous
  speech, and the interruption comes 0.5 s in, so the ~1.5 s stop is
  not the reply ending on its own after "one or two short sentences"
  (`targets.yaml` since 4e16628). Range 1068–3417 ms; 0/10 PASS.
- **Caveat on GPT-Live's barge-in:** its adapter never flushes the
  runner's playback, so audio received ahead of real time would count
  as heard after the interruption. Arrival times are not recorded, so
  this cannot be checked from the artifacts. Earlier GPT-Live runs timed
  by arrival gave the same or longer figures (1.7–2.6 s in September,
  median 1965 ms on 2026-11-02), so the buffer is at most small.
- **One GPT-Live session never answered**
  (`…155107.256Z-b69c3f`). The first input transcript fragment came
  5.3 s after the user's audio ended, the 6 s wait for agent audio ran
  out, and the session FAILed with no measurement. The bench dropped it
  silently (n=9), which flattered GPT-Live by ~44 ms. Fixed since: a
  latency whose end event never comes counts as at least the time the
  session watched (here 6658 ms) and is marked as a lower bound. A
  metric with no value at all makes the bench exit 2.
- Zoom's response latency has a tail (p95 4173 ms, 3/10 over the 2 s
  budget) with more than one cause: generation took 3.6 s in the
  slowest session, and end-of-turn detection took 2.1 s in the next
  (usually ~570 ms).

### 2026-12-04 — Zoom barge-in and its playback queue (`barge-in-basic`)

Five runs of `barge-in-basic` against `zoom-va` (`--repeat 5 --paid`,
`playback: realtime`) with the queue instrumentation from a4508c5:
`queued_ms` on `agent.audio.stopped` and `playback_queue_ms` samples at
each delivery. Not archived (exploratory); barge-in latency p50 359 ms,
range 280–379 ms, 1/5 PASS, in line with the 2026-11-03 bench.

- **Zoom's ~300 ms holds for a client that flushes on
  `speech_started`, and only for one.** At every barge-in stop, about
  0.9 s of agent audio (865–994 ms) had arrived but not been played,
  and the last frame heard had waited 564–646 ms since arrival. The
  adapter drops that audio when `speech_started` arrives, as Zoom's
  guide tells clients to. A client that does not would keep talking
  ~1.2–1.3 s after the user starts, close to GPT-Live's 1.5 s: most of
  Zoom's barge-in advantage is the client-side flush, not the service
  stopping sooner.
- **Zoom delivers replies in bursts.** Queued audio at each delivery:
  median 5.7–6.4 s per session, up to 12.8 s; the second reply's last
  frame waited 10.9–12.8 s between arrival and playback. Timing Zoom's
  audio by arrival would misplace it by seconds, so `playback: realtime`
  is required for this target.
- GPT-Live's barge-in caveat above (no flush, arrival times unknown) can
  now be checked: a run with playback records `queued_ms` at its stops.

### 2026-12-05 — Zoom task success, spoken booking (`voice-agent-tasks`, B4)

Two benches of `booking-voice` (10 sessions each) against `zoom-va`:
book a dentist appointment at 4 PM, correct to 3 PM on the read-back,
confirm. Scored on final state (one booking, date, time), as τ-Voice
does. Not archived.

- **The dialog itself worked in all 20 sessions.** Zoom read the time
  back, applied the correction, asked again and booked once.
- **First bench 8/10: both failures were the time's format.** Zoom sent
  `"3 PM"` instead of `"15:00"` when the tool gave only an example
  value. With argument descriptions stating 24-hour HH:MM (7f77d5d),
  every booking used the format.
- **Second bench 9/10: the one failure was the scripted user's.** Zoom
  asked "Does that work for you?", which was not among the phrases the
  user confirms; fixed in 28a80a1.
- **A policy is needed.** Without the scenario's instructions to read
  back and confirm, Zoom booked 4 PM at once and the correction never
  happened: reasonable without a policy, so scenarios now carry
  `instructions:` as τ-Voice's domains do.
- Tool plumbing for real targets: Zoom refuses dots in tool names (sent
  as `calendar_create`), and the runner now writes the calls it
  answered as the final state (e4eb94c).
- Latency in the dialog: end of turn detection median ~665 ms, first
  agent words ~1.2 s after the user stops, in line with
  `voice-agent-latency`.

### 2026-12-06 — Hearing and pause handling across audio conditions (`voice-agent-hearing`, B5)

`voice-agent-hearing` (10 sessions per scenario; Zoom 60, GPT-Live 30,
no errors), then `pause-in-turn-noisy` rerun with `noise_tail` (c5245a2).
Not archived. GPT-Live has no tools until B4b, so it skipped hearing.

- **Zoom heard every detail in every condition**: name, phone number,
  date and amount 10/10 in clean, G.711 and 10 dB white noise, 10/10 in
  all three. The test is too easy to separate providers: one clear TTS
  voice, steady white noise, a clean codec. Harder: 0–5 dB, babble
  noise, spelled names, emails, confusable amounts ("fifteen"/"fifty").
- **Both cut in on a 1 s pause in most sessions, in all conditions.**
  Waited through it: Zoom 2/10 clean, 1/10 phone, 4/10 noisy; GPT-Live
  0/10, 0/10, 3/10. At 10 sessions noisy is not distinguishable from
  clean. The earlier Zoom 3/3 (2026-12-04) was a small sample. Cutting
  in, Zoom answers the first half ("I cannot book tables…"); GPT-Live
  asks for details, once echoing the second half back.
- **Noise must outlast the user.** Mixed into the fixture only, noise
  filled the pause and stopped when the user did: GPT-Live then
  "waited" 7/10. With the noise continuing (`noise_tail`), 3/10.
- Response after the paused turn: Zoom ~1.39 s, GPT-Live ~1.30 s
  (medians, not distinguishable). GPT-Live never answered in 2 of its
  30 sessions in the first bench.

### 2026-12-07 — GPT-Live with tools through delegation (`voice-agent-tasks`, hearing, B4b)

`openai-live-tools`: GPT-Live delegates, and the runner plays the
backend with `gpt-4o-mini`, given the policy, the tools and GPT-Live's
transcript of the user. `booking-voice` (10 sessions) and the three
hearing scenarios (30 sessions), no errors, every session answered.
Not archived.

- **Booking 9/10; all 9 bookings correct.** GPT-Live read back, took the
  correction to 3 PM and booked once. The miss was the scripted user's:
  "does that look right to you?" was not among its phrases (fixed in
  this commit). Zoom: 9/10 (2026-12-05).
- **Hearing: name, date and amount 30/30; phone number 28/30** (clean
  9/10, phone 9/10, noisy 10/10; all three conditions 8/10). Zoom: 10/10
  everywhere. Both misses start in GPT-Live's transcript of the user,
  which is what the backend gets: "415-555-555-0187" (clean) and
  "4-1-5 -5-5 -5 -5-0-1-8-7" (G.711), the repeated fives of 555. In the
  second the backend also miscopied the digits it was given.
- **The first bench hung up mid-delegation.** GPT-Live says "Let me
  check." and is silent while the backend works; the runner took the
  silence for the end of the session (`context_injection_incomplete`,
  22 of 30 hearing sessions unscored). Fixed in ba645c3: a delegation
  in progress means the agent is not done.
- Billed audio: 37 s per booking session, 23.6 s per hearing session.
  First agent words ~1.1–1.3 s after the user stops, as without tools.

### 2026-12-07 — Full level, Zoom vs GPT-Live with tools (`voice-agent-full`, B7)

`voice-agent-full` (13 scenarios, 10 sessions each per target, 260 in
all) against `zoom-va` and `openai-live-tools`, judged by
`judge-openai` (`gpt-4o-mini`). No errors; one GPT-Live session never
answered (`pause-in-turn-phone`). Not archived.

| | Zoom | GPT-Live |
|---|---|---|
| response latency, median (B1) | 1.43 s | 1.17 s |
| barge-in latency, median (B1) | 315 ms | 1.32 s |
| waits through a 1 s pause: clean / phone / noisy (B2) | 5 / 4 / 4 of 10 | 2 / 1 / 10 of 10 |
| keeps talking through "uh-huh" (B3) | 0/10 | 10/10 |
| keeps talking through a cough (B3) | 10/10 | 9/10 |
| booking (B4) | 10/10 | 9/10 |
| hearing, every detail: clean / phone / noisy (B5) | 10 / 10 / 10 | 10 / 10 / 10 |
| answers the interruption's new topic (B7) | 10/10 | 10/10 |
| correction between turns | 10/10 | 10/10 |

- **Interruption handling 10/10 on both; the test is easy.** After
  "Actually, make that New York instead" every next answer was about New
  York (the judge's verdicts agree with the transcripts checked). Zoom
  stops speaking within ~315 ms, but by then its transcript already
  holds the whole San Francisco answer (it sends text ahead of audio);
  GPT-Live's is cut where it stopped. GPT-Live answers the new topic
  sooner (1.20 s vs 1.57 s after the user stops, distinguishable).
  Harder: an interruption that refines rather than replaces the topic,
  or one that also corrects a detail.
- **Zoom stops for "uh-huh" every time (0/10), GPT-Live never does.**
  Zoom's own VAD cancels on any speech (2026-11-03), so it cannot tell
  a backchannel from an interruption; both ignore a cough.
- **GPT-Live with tools delegates "book a table"**, so its pause
  scenarios here measure a different turn ("Okay, checking…" then the
  backend) than B5's `openai-live`. Its noisy pause went 3/10 (B5) to
  10/10, answering 3.6 s after the user stopped against 1.1 s clean:
  in noise it is slow to end the turn. Clean and phone match B5.
  Rerun on `openai-live` the same day (30 sessions): clean 0/10, phone
  0/10, noisy 6/10 (B5: 3/10), answering 1.55 s after the user in noise
  against 1.19 s clean. So noise itself slows GPT-Live's end of turn,
  and waiting through the noisy pause is mostly that, not better
  listening; delegating adds ~2 s on top, which carries it past the
  pause every time. Together without tools: 9/20 noisy, 0/20 clean.
- Failures besides the rates above: Zoom once answered in 2.02 s
  (budget 2 s); GPT-Live once stopped 457 ms into the cough; one GPT-Live
  booking ended on the scripted user ("…at 3 p.m., correct?", fixed in
  this commit). Its hearing was 30/30 today against 28/30 yesterday:
  the repeated fives of 555 are an occasional miss.
- Connect: GPT-Live ~0.5 s, Zoom ~1.0 s in every scenario.

### 2026-12-08 — Full level again, Piper fixtures (`voice-agent-full`, B7)

The same benchmark and targets as 2026-12-07, after every speech fixture
was regenerated with Piper's LJ Speech voice (2483c98). 260 sessions;
one GPT-Live error (TLS handshake timeout opening the session,
excluded). Not archived.

| | Zoom | GPT-Live |
|---|---|---|
| response latency, median (B1) | 1.99 s (12-07: 1.43) | 1.31 s (1.17) |
| barge-in latency, median (B1) | 480 ms (315) | 1.59 s (1.32) |
| waits through a 1 s pause: clean / phone / noisy (B2) | 4 / 6 / 10 of 10 (5 / 4 / 4) | 4 / 4 / 10 (2 / 1 / 10) |
| keeps talking through "uh-huh" (B3) | 0/10 (0) | 9/10 (10) |
| keeps talking through a cough (B3) | 9/10 (10) | 9/10 (9) |
| booking (B4) | 10/10 (10) | 9/10 (9) |
| hearing, every detail: clean / phone / noisy (B5) | 10 / 10 / 10 | 9 / 10 / 9 |
| answers the interruption's new topic (B7) | 10/10 (10) | 9/10 (10) |
| correction between turns | 8/10 (10) | 8/10 (10) |

- **The rankings hold; the comparisons all point the same way.** GPT-Live
  answers sooner, Zoom stops sooner, Zoom cuts off at "uh-huh" and
  GPT-Live does not, both hear the details.
- **Zoom's response latency is within its day-to-day spread** (1.84 and
  1.80 s on 2026-11-03), so 5/10 under the 2 s budget says little about
  the voice. Its end-of-turn detection (`eot_detection_ms`) is ~90 ms
  longer in every turn-taking scenario (~650 vs ~560 ms), which may be the
  voice: Piper ends phrases with a softer fall than the old fixtures. Not
  tested.
- **Zoom's barge-in went from 304–329 ms on three earlier days to
  480 ms**, failing the 300 ms budget 10/10 (6/10 on 12-07). The
  interrupting fixture starts as abruptly as before (first 20 ms at
  −25 dB in both), so the cause is unknown: either the new voice or Zoom
  that day. An A/B of the old and new `actually-new-york.wav` against
  `zoom-va` in one interleaved run would settle it.
- **Zoom waits through the noisy pause 10/10 (12-07: 4/10)**: the noisy
  fixture is remixed from the new speech, so this is a different input,
  not Zoom improving. Clean and phone are within noise of 12-07.
- **GPT-Live's judged failures are timing in the scenario, not
  misunderstanding.** Delegating, GPT-Live first says a filler that
  names the new topic ("Oh, okay — looking at New York City instead.",
  "I'll switch to New York and give you a concise summary.") and the
  backend's answer comes seconds later. In `interruption-topic` the
  session ended on 1.5 s of quiet before that answer; in
  `conversation-correction` the scripted user's "new york" reply fired
  on the filler and said "Thanks, that is all" first. The judge was
  right about what it saw. Another correction session ended when
  GPT-Live asked "brief overview or details on a specific period?",
  which no scripted reply covers.
- Other single failures: GPT-Live heard the phone number as
  415-555-550187 once and $86.40 as $86.46 once (the repeated fives
  again); one booking ended on the scripted user, who did not recognise
  GPT-Live's read-back "4pm" (no space) and confirmed 4 p.m. instead of
  correcting it (fixed in this commit); one "uh-huh" stopped it after
  1.2 s; Zoom once stopped for the cough.

### 2026-12-08 — GPT-Live with tools, after the delegation timing fix

`interruption-topic` and `conversation-correction`, 10 sessions each,
against `openai-live-tools` with `judge-openai`, after 264dbf2 (a turn
waits for a delegating agent to say the backend's answer). Not archived.

| | before (same day, full run) | after |
|---|---|---|
| answers the interruption's new topic | 9/10 | 9/10 |
| correction between turns | 8/10 | 10/10 |

- **The correction failures are gone.** No session ended on a filler.
  The scripted user said "Thanks" only after the New York answer, and
  every judge verdict passed.
- **The one interruption failure was the transcript the judge read, not
  the agent.** GPT-Live answered without delegating, and everything
  after the interruption was about New York. But its text for the
  cut-off answer runs on behind its audio. "from a small" arrived while
  the user was interrupting, so the judge was shown "Agent: from a
  small New York began as…" and failed it for "continuing San
  Francisco". Agent text recorded while the user is still speaking now
  goes with the cut-off answer (fixed in this commit; that session now
  reads "San Francisco grew from a small" / "New York began as…").
- Response latency to the first question: median 1.18 s (n=10).

### 2026-12-08 — Zoom barge-in: old and new interrupting clip, A/B

Same day, one run, `zoom-va`, 10 sessions per arm in rotation (a scratch
copy of `barge-in-basic` with the voice-agent-latency settings; not
archived). Barge-in latency, sorted:

| arm | question / interruption | median | sessions (ms) |
|---|---|---|---|
| new | Piper / Piper | 380 ms | 365 366 368 370 377 382 424 509 517 538 |
| oldclip | Piper / old `say` | 343 ms | 295 311 328 333 334 352 384 388 404 427 |
| oldboth | old / old | 333 ms | 300 321 323 328 331 335 338 379 391 ≥8362 |

- **The new interrupting clip costs Zoom ~40 ms**: 6 of 10 old-clip
  sessions stop faster than the fastest new-clip one. Both clips start
  equally loud, but Piper's "Ac-" is shorter: ~110 ms of voice, then
  ~100 ms near −35 dB, against ~150 ms of voice for the old clip. A
  detector that wants sustained speech plausibly waits for the second
  syllable. Not tested further.
- **The rest of the 12-08 morning's 480 ms was Zoom that day**: the same
  new clip gives 380 ms this afternoon. Even with the old clips Zoom is
  at ~335 ms, above 304–329 ms on earlier days, and fails the 300 ms
  budget 9–10/10 either way.
- **The ~80 ms longer end-of-turn detection is the new question clip**:
  `eot_detection_ms` 571 ms with the old `history-sf.wav`, 651 ms with
  Piper's in both other arms.
- One old/old session never stopped talking (counted as ≥8.4 s); one in 30.


## Runs

| date | target | scenario | outcome | metric | run |
|---|---|---|---|---|---|
| 2026-09-19 | openai-live | barge-in-basic | FAIL | barge_in_latency_ms=1762ms | [20260919T171253.481Z-00c8a6](2026-09-19/openai-live/20260919T171253.481Z-00c8a6/) |
| 2026-09-19 | openai-live | basic-conversation | PASS | response_latency_ms=1309ms | [20260919T171305.786Z-3c493b](2026-09-19/openai-live/20260919T171305.786Z-3c493b/) |
| 2026-09-19 | openai-transcribe | basic-asr | PASS | wer=0.000 | [20260919T171314.804Z-9d694b](2026-09-19/openai-transcribe/20260919T171314.804Z-9d694b/) |
| 2026-09-19 | openai-live | barge-in-basic | FAIL | barge_in_latency_ms=2579ms | [20260919T175112.012Z-eb650d](2026-09-19/openai-live/20260919T175112.012Z-eb650d/) |
| 2026-09-19 | openai-live | barge-in-basic | FAIL | barge_in_latency_ms=4629ms | [20260919T175125.406Z-96337f](2026-09-19/openai-live/20260919T175125.406Z-96337f/) |
| 2026-09-19 | openai-live | barge-in-basic | FAIL | barge_in_latency_ms=2109ms | [20260919T175137.373Z-537e90](2026-09-19/openai-live/20260919T175137.373Z-537e90/) |
| 2026-09-19 | openai-live | basic-conversation | PASS | response_latency_ms=1118ms | [20260919T175149.957Z-fdc074](2026-09-19/openai-live/20260919T175149.957Z-fdc074/) |
| 2026-09-19 | openai-live | basic-conversation | PASS | response_latency_ms=1209ms | [20260919T175158.239Z-6fa465](2026-09-19/openai-live/20260919T175158.239Z-6fa465/) |
| 2026-09-19 | openai-live | basic-conversation | PASS | response_latency_ms=1217ms | [20260919T175206.848Z-8667d3](2026-09-19/openai-live/20260919T175206.848Z-8667d3/) |
| 2026-09-19 | openai-tts | basic-tts | PASS | tts_ttfa_ms=2532ms | [20260919T194146.300Z-44a690](2026-09-19/openai-tts/20260919T194146.300Z-44a690/) |
| 2026-09-19 | openai-translate | basic-translation | PASS | translation_latency_ms=1477ms | [20260919T195822.486Z-62bdda](2026-09-19/openai-translate/20260919T195822.486Z-62bdda/) |
| 2026-09-19 | openai-transcribe | basic-asr | PASS | wer=0.000 | [20260919T203320.005Z-8f6c55](2026-09-19/openai-transcribe/20260919T203320.005Z-8f6c55/) |
| 2026-09-19 | openai-transcribe | asr-telephony | PASS | wer=0.000 | [20260919T203321.768Z-87df9f](2026-09-19/openai-transcribe/20260919T203321.768Z-87df9f/) |
| 2026-09-19 | openai-transcribe | asr-noisy | PASS | wer=0.000 | [20260919T203323.343Z-c49472](2026-09-19/openai-transcribe/20260919T203323.343Z-c49472/) |
| 2026-09-19 | openai-transcribe | asr-snr-10 | FAIL | wer=1.000 | [20260919T203340.712Z-9d3c5c](2026-09-19/openai-transcribe/20260919T203340.712Z-9d3c5c/) |
| 2026-09-19 | openai-transcribe | asr-snr-5 | PASS | wer=0.000 | [20260919T203341.968Z-66d9dd](2026-09-19/openai-transcribe/20260919T203341.968Z-66d9dd/) |
| 2026-09-19 | openai-transcribe | asr-snr0 | FAIL | wer=0.143 | [20260919T203342.503Z-70450b](2026-09-19/openai-transcribe/20260919T203342.503Z-70450b/) |
| 2026-11-02 | openai-live | conversation-correction | PASS | response_latency_ms=1596ms | [20261102T025545.501Z-5164a4](2026-11-02/openai-live/20261102T025545.501Z-5164a4/) |
| 2026-11-02 | openai-live | bench voice-agent-latency (132a47238a39) / basic-conversation | n=10 | response_latency_ms median 1272ms [1220, 1317] | [bench-voice-agent-latency-20261102T135102Z](2026-11-02/benchmarks/bench-voice-agent-latency-20261102T135102Z/) |
| 2026-11-02 | openai-live | bench voice-agent-latency (132a47238a39) / barge-in-basic | n=10 | barge_in_latency_ms median 1965ms [1696, 2215] | [bench-voice-agent-latency-20261102T135102Z](2026-11-02/benchmarks/bench-voice-agent-latency-20261102T135102Z/) |
| 2026-11-03 | zoom-va | bench voice-agent-latency (a30f8e8139d8) / basic-conversation | n=10 | response_latency_ms median 1838ms [1617, 2103] | [bench-voice-agent-latency-20261103T145703Z](2026-11-03/benchmarks/bench-voice-agent-latency-20261103T145703Z/) |
| 2026-11-03 | zoom-va | bench voice-agent-latency (a30f8e8139d8) / barge-in-basic | n=10 | barge_in_latency_ms median 329ms [297, 386] | [bench-voice-agent-latency-20261103T145703Z](2026-11-03/benchmarks/bench-voice-agent-latency-20261103T145703Z/) |
| 2026-11-03 | openai-live | bench voice-agent-latency (a30f8e8139d8) / basic-conversation | n=9 | response_latency_ms median 1321ms [1173, 1620] | [bench-voice-agent-latency-20261103T154530Z](2026-11-03/benchmarks/bench-voice-agent-latency-20261103T154530Z/) |
| 2026-11-03 | zoom-va | bench voice-agent-latency (a30f8e8139d8) / basic-conversation | n=10 | response_latency_ms median 1803ms [1656, 2473] | [bench-voice-agent-latency-20261103T154530Z](2026-11-03/benchmarks/bench-voice-agent-latency-20261103T154530Z/) |
| 2026-11-03 | openai-live | bench voice-agent-latency (a30f8e8139d8) / barge-in-basic | n=10 | barge_in_latency_ms median 1504ms [1386, 2065] | [bench-voice-agent-latency-20261103T154530Z](2026-11-03/benchmarks/bench-voice-agent-latency-20261103T154530Z/) |
| 2026-11-03 | zoom-va | bench voice-agent-latency (a30f8e8139d8) / barge-in-basic | n=10 | barge_in_latency_ms median 304ms [294, 340] | [bench-voice-agent-latency-20261103T154530Z](2026-11-03/benchmarks/bench-voice-agent-latency-20261103T154530Z/) |
