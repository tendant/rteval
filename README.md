# rteval

**Test a voice agent the way a caller experiences it.**

rteval calls your agent with real speech and measures what a person on
the line would notice. Run the same tests against GPT-Live, Zoom or any
other agent and compare the results.

| A caller notices… | rteval checks | Benchmark |
|---|---|---|
| a slow answer | time from the end of your sentence to the agent's first audio | `voice-agent-latency` |
| an agent that talks over you | how fast it stops when you interrupt | `voice-agent-latency` |
| being cut off mid-thought | whether it waits through a 1 s pause | `voice-agent-full` |
| an agent that stops at "uh-huh" or a cough | whether it keeps talking | `voice-agent-full` |
| ignored corrections | whether it answers the new topic after an interruption | `voice-agent-full` |
| a misheard name or number | whether it captures a name, phone number, date and amount in clean, phone-line and noisy audio | `voice-agent-hearing` |
| the wrong booking | the actions it really took: one booking, right date, right time | `voice-agent-tasks` |

Each test runs many times and reports a median with a confidence
interval, so a difference between two agents is either real or labelled
"too few runs".

## Try it (2 minutes, free)

```bash
go install github.com/tendant/rteval/cmd/rteval@latest   # or, from a clone: make install

rteval mock &                                     # free mock agents on :9000, no keys
rteval bench voice-agent-smoke --targets mock,mock-live
rteval report runs/bench-*/                       # writes report.html, a self-contained page
```

The mock agents are there to show what passing and failing look like.
`rteval run barge-in-basic --target mock-slow-stop` fails on purpose:

```
FAIL  barge-in-basic -> mock-slow-stop (9.74s)  runs/20261210T170515.712Z-e0ec71
  FAIL  latency(user.audio.started -> agent.audio.stopped, latest)  498.3ms  498.3ms is not < 300.0ms
  ok    no_error
```

The agent kept talking for 498 ms after the user interrupted, and the
limit is 300 ms. Everything it heard and said is in that `runs/` folder.

## Test your own agent

1. **Connect it.** Run `rteval init` to get a `targets.yaml`, then add
   your agent to it in one of three ways:
   - It speaks the GPT-Live or Zoom Voice Agent protocol: copy the
     `openai-live` or `zoom-va` entry and change the endpoint.
   - Anything else: write a small **bridge**, a program in any language
     that passes audio between rteval (JSON lines on stdin/stdout) and
     your agent. [`python/examples/toy_agent_bridge.py`](python/examples/toy_agent_bridge.py)
     is a complete example in plain Python. See
     [external-adapter.md](docs/external-adapter.md).

     ```yaml
     my-agent:
       adapter: external
       command: ["python3", "bridges/my_agent.py"]
       capabilities: [audio.input, audio.output, agent.realtime, agent.interruption]
       config: {api_key: "${MY_AGENT_KEY}"}
     ```
   - Your agent can serve rteval's own reference protocol over a
     WebSocket: `adapter: canonical`.
2. **Check the connection.** `rteval conform --target my-agent` checks a
   bridge, then `rteval bench voice-agent-smoke --targets my-agent` runs
   one call per test.
3. **Run everything.** `rteval bench voice-agent-full --targets my-agent`.
   A test that needs something your agent does not offer (tool calls, for
   example) is SKIPped, not failed.
4. **Catch regressions.** Keep the result and compare the next one:
   `rteval compare --baseline <old> --candidate <new>` lists what changed
   and exits 1 when a latency or error rate gets worse.

## Compare providers

Put API keys in `.env` (`cp .env.example .env`; `OPENAI_API_KEY`,
`ZOOM_API_KEY`). Targets that bill per use are refused unless you pass
`--paid`:

```bash
rteval bench voice-agent-full --targets openai-live-tools,zoom-va --paid --judge judge-openai
rteval report runs/bench-voice-agent-full-*/
```

The last full run (2026-12-08, 10 calls per test) gave:

| | Zoom | GPT-Live |
|---|---|---|
| response latency, median | 1.99 s | 1.31 s |
| stops when interrupted, median | 480 ms | 1.59 s |
| keeps talking through "uh-huh" | 0/10 | 9/10 |
| books the right time, once | 10/10 | 9/10 |
| hears every detail: clean / phone / noisy | 10 / 10 / 10 | 9 / 10 / 9 |
| answers the interruption's new topic | 10/10 | 9/10 |

GPT-Live answers sooner, Zoom stops sooner, and Zoom treats "uh-huh" as
an interruption. The full table and the reasons behind each failure are
in [results/README.md](results/README.md).

## Reading results

Each test ends in one of four outcomes:

- **PASS**: every check held.
- **FAIL**: the agent did something wrong. The line under it says which
  check failed and by how much.
- **SKIP**: the agent cannot do what the test needs (for example, it has
  no tool calls). This is not a failure.
- **ERROR**: the test itself could not run (the connection dropped, a key
  is missing). Fix it and run again. Errors are not counted against the
  agent.

The exit code follows the same order: `0` all PASS or SKIP, `1` a FAIL,
`2` an ERROR, `3` a usage mistake. Every call leaves a folder under
`runs/` with the audio both ways, a timeline of events and the checks'
results. `rteval report <folder>` turns any of them into an HTML page.

## Write your own tests

A test is a YAML file. The user's lines can be plain text, spoken with
[Piper](https://github.com/OHF-Voice/piper1-gpl) (`pip install piper-tts`)
or any text-to-speech target:

```yaml
version: v1
name: interrupt-and-redirect
description: Stops within 300 ms when interrupted
requires:
  all: [audio.input, audio.output, agent.realtime, agent.interruption]
steps:
  - send_audio: {say: "Tell me about the history of San Francisco.", realtime: true}
  - wait_for: {event: agent.audio.started, timeout: 5s}
  - sleep: 1s
  - send_audio: {say: "Actually, make that New York instead.", realtime: true}
oracles:
  - latency: {from: user.audio.started, to: agent.audio.stopped, lt: 300ms, occurrence: latest}
  - no_error
```

`rteval list` shows every built-in test, and `rteval init --scenarios`
copies them out to edit. [docs/scenarios.md](docs/scenarios.md) covers
every step and check: simulated users that hold a conversation, tools
the agent can call, phone-line and noise conditions, network faults, and
an LLM judge.

## More

rteval also tests speech-to-text, text-to-speech and translation services
over HTTP, and runs load tests with many simultaneous calls. Both are in
[docs/usage.md](docs/usage.md).

- [docs/usage.md](docs/usage.md): a full walkthrough of every command
- [docs/scenarios.md](docs/scenarios.md): writing tests
- [docs/external-adapter.md](docs/external-adapter.md): connecting any agent
- [docs/architecture.md](docs/architecture.md): how it is built, adapters, measuring agent audio
- [CONTEXT.md](CONTEXT.md): the terms used in tests, code and reports
- [docs/benchmark-priorities.md](docs/benchmark-priorities.md): what the benchmarks cover and why
- [docs/implementation-plan.md](docs/implementation-plan.md): status

## License

MIT: see [`LICENSE`](LICENSE).
