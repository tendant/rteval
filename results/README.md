# Results against real targets

Artifacts from runs against real services, kept for comparison over time.
Each run directory is a complete, replayable artifact (`rteval replay
results/<date>/<target>/<id>`): `run.json`, `timeline.jsonl`, `result.json`,
`metrics.json`, `media/` (input fixtures and captured agent audio).

Append new runs with `scripts/save-results.sh` after
`bin/rteval run ... --target <real target> --paid`.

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

## Runs

| date | target | scenario | outcome | metric | run |
|---|---|---|---|---|---|
| 2026-09-19 | openai-live | barge-in-basic | FAIL | barge_in_latency_ms=1762ms | [20260919T171253.481Z-00c8a6](2026-09-19/openai-live/20260919T171253.481Z-00c8a6/) |
| 2026-09-19 | openai-live | basic-conversation | PASS | response_latency_ms=1309ms | [20260919T171305.786Z-3c493b](2026-09-19/openai-live/20260919T171305.786Z-3c493b/) |
| 2026-09-19 | openai-transcribe | basic-asr | PASS | wer=0.000 | [20260919T171314.804Z-9d694b](2026-09-19/openai-transcribe/20260919T171314.804Z-9d694b/) |
