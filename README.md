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

You need [Go](https://go.dev/dl/) 1.25 or newer.

```bash
go install github.com/tendant/rteval/cmd/rteval@latest   # into $(go env GOPATH)/bin
                                                          # it carries its tests: runs from any directory

rteval mock &                                     # free mock agents on :9000, no keys
rteval bench voice-agent-smoke --targets mock,mock-live
rteval report runs/bench-*/                       # writes report.html, a self-contained page
```

If your shell says `rteval: command not found`, add Go's bin directory
to your PATH: `export PATH="$PATH:$(go env GOPATH)/bin"`. The
phone-line tests in `voice-agent-hearing` and `voice-agent-full` also
need [ffmpeg](https://ffmpeg.org/download.html) on your PATH (`brew
install ffmpeg`, `apt install ffmpeg`); without it they end in ERROR,
and every other test still runs. To update
later, run the same `go install` again. To work on rteval itself, clone
the repository and run `make install` in it; `make sandbox` sets up a
git-ignored `sandbox/` laid out like an agent repository (the Pipecat
example bot, `targets.yaml`, the gate workflow) to try rteval as a user
would.

The mock agents are there to show what passing and failing look like.
`rteval run barge-in-basic --target mock-slow-stop` fails on purpose:

```
FAIL  barge-in-basic on mock-slow-stop: Stops within 300 ms when interrupted
  FAIL  The agent stopped talking within 300 ms of the interruption starting: 498 ms
        took 498.1 ms; the limit is under 300 ms
  ok    The agent was talking when the user interrupted, and stopped after
  ok    The target reported no errors
      details in runs/20261210T171400.477Z-b4e810, 9.7s
```

Everything the agent heard and said is in that `runs/` folder. Add `-v`
to see each check as the test declares it. A benchmark prints a summary
first, with each test, how many sessions passed per agent, the median
time and whether one agent is clearly faster:

```
smoke: mock vs mock-slow, 4 session(s) per test per agent (1m11s)

basic-conversation: Answers within 2 s of the user finishing
  mock       4/4 PASS   response latency 434 ms
  mock-slow  4/4 PASS   response latency 683 ms   249 ms slower than mock
```

To see a real framework instead of a mock, [examples/](examples/) has
a Pipecat bot and a LiveKit agent that cost nothing to run. When a test
fails on Pipecat or LiveKit, rteval adds a hint naming the framework
setting behind it.

## Test your own agent

1. **Connect it.** Run `rteval init`. It asks what your agent is built on
   and adds it to `targets.yaml` as `my-agent`, then prints the next
   commands for that kind of agent. (It also writes an `.env.example` for
   keys. Without a terminal, pass the answer: `rteval init --agent pipecat
   --endpoint ws://localhost:8765`.) The answers:
   - A [Pipecat](https://github.com/pipecat-ai/pipecat) bot with a
     WebSocket transport and `ProtobufFrameSerializer`: give its URL.
   - A [LiveKit](https://docs.livekit.io/agents/) agent: give the LiveKit
     server's URL; keys, and the agent's name if it registers with one,
     go in `.env`. The bundled bridge joins a room per session as the
     caller (it needs [uv](https://docs.astral.sh/uv/), or `pip install
     livekit livekit-api` and `python3`).
   - GPT-Live or Zoom Voice Agent, hosted by them: put the key in `.env`
     and use the `openai-live` or `zoom-va` entry.
   - Its own WebSocket server speaking rteval's reference protocol
     (`adapter: canonical`): give its URL.
   - Anything else: a small **bridge**, a program in any language that
     passes audio between rteval (JSON lines on stdin/stdout) and your
     agent. init writes `bridges/my_agent_bridge.py`, a copy of the plain
     Python [toy agent](bridges/toy_agent_bridge.py) that already passes
     `rteval conform --target my-agent`; replace the toy agent with calls
     to yours. See [external-adapter.md](docs/external-adapter.md).
2. **Check the connection.** `rteval conform --target my-agent` checks a
   bridge, then `rteval bench voice-agent-smoke --targets my-agent` runs
   one call per test.
3. **Run everything.** `rteval bench voice-agent-full --targets my-agent`.
   A test that needs something your agent does not offer (tool calls, for
   example) is SKIPped, not failed.
4. **Catch regressions.** `rteval gate voice-agent-latency --target
   my-agent --baseline <earlier gate output>` exits 1 when the agent got
   slower or passes tests less often, beyond noise. `rteval gate
   --workflow` writes a GitHub Actions workflow that gates every pull
   request against main (`--paired` runs main's agent alongside, in the
   same job). See [usage.md](docs/usage.md#gate-your-agents-releases).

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
behavior: Stops within 300 ms when interrupted
requires:
  all: [audio.input, audio.output, agent.realtime, agent.interruption]
steps:
  - send_audio: {say: "Tell me about the history of San Francisco.", realtime: true}
  - wait_for: {event: agent.audio.started, timeout: 5s}
  - sleep: 1s
  - send_audio: {say: "Actually, make that New York instead.", realtime: true}
oracles:
  - latency:
      label: The agent stopped talking within 300 ms of the interruption
      from: user.audio.started
      to: agent.audio.stopped
      lt: 300ms
      occurrence: latest
  - no_error
```

`behavior:` and each check's `label:` are what the results print.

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
