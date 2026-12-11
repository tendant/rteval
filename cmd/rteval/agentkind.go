package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// agentKind is an answer to init's question "what is your agent built on?":
// what init adds to targets.yaml for it and what it says to do next.
type agentKind struct {
	key      string // the --agent value
	choice   string // the menu line
	endpoint string // the default endpoint to ask about; "" asks for none
	ask      string // the endpoint question; default "its WebSocket URL"
	// entry is the my-agent target, given the endpoint; "" adds none.
	entry func(endpoint string) string
	next  string // the "test your agent" steps
}

// myAgent is the target init adds; myBridge is the bridge copy a bridge
// agent starts from.
const (
	myAgent  = "my-agent"
	myBridge = "bridges/my_agent_bridge.py"
)

var agentKinds = []agentKind{
	{
		key:      "pipecat",
		choice:   "Pipecat (a WebSocket transport with ProtobufFrameSerializer)",
		endpoint: "ws://localhost:8765",
		entry: func(ep string) string {
			return `
  # Your Pipecat bot, added by rteval init. Set rtvi to "false" if the
  # pipeline has no RTVIProcessor (PipelineTask adds one by default).
  my-agent:
    adapter: pipecat
    transport: websocket
    endpoint: ` + ep + `
    config:
      rtvi: "true"
      audio_rate: "16000"
`
		},
		next: `  start your bot, then
  rteval bench voice-agent-smoke --targets my-agent          # a first check of your bot
  rteval bench voice-agent-full --targets my-agent           # every voice agent test
`,
	},
	{
		key:      "livekit",
		choice:   "LiveKit (an agent built on LiveKit Agents, in a LiveKit room)",
		endpoint: "ws://localhost:7880",
		ask:      "the LiveKit server's URL",
		entry: func(ep string) string {
			return `
  # Your LiveKit agent, added by rteval init. The bridge joins a new room
  # per session as the caller; LiveKit dispatches the agent to it. Keys and
  # the agent's name (if it registers with one) come from .env; the
  # defaults fit livekit-server --dev. uv installs the bridge's packages.
  my-agent:
    adapter: external
    command: ["uv", "run", "--script", "` + livekitBridge + `"]
    capabilities: [audio.input, audio.output, text.input, agent.realtime, agent.interruption, observe.agent_text, asr.streaming]
    config:
      url: ` + ep + `
      api_key: ${LIVEKIT_API_KEY:-devkey}
      api_secret: ${LIVEKIT_API_SECRET:-secret}
      agent_name: ${LIVEKIT_AGENT_NAME:-}
      output_vad_threshold: "0.01"
`
		},
		next: `  cp .env.example .env                                       # LiveKit Cloud: set LIVEKIT_API_KEY and
                                                             # LIVEKIT_API_SECRET; LIVEKIT_AGENT_NAME if
                                                             # your agent registers with an agent_name
  start your agent (and locally, livekit-server --dev), then
  rteval conform --target my-agent                           # joins a room and checks the agent answers
  rteval bench voice-agent-smoke --targets my-agent          # a first check of your agent
`,
	},
	{
		key:    "openai-live",
		choice: "OpenAI GPT-Live, hosted by OpenAI",
		next: `  cp .env.example .env                                       # set OPENAI_API_KEY
  rteval bench voice-agent-smoke --targets openai-live --paid
                                                             # edit openai-live in targets.yaml
                                                             # for your model, voice, instructions
`,
	},
	{
		key:    "zoom",
		choice: "Zoom Voice Agent, hosted by Zoom",
		next: `  cp .env.example .env                                       # set ZOOM_API_KEY
  rteval bench voice-agent-smoke --targets zoom-va --paid
                                                             # edit zoom-va in targets.yaml
                                                             # for your voice and instructions
`,
	},
	{
		key:      "canonical",
		choice:   "its own WebSocket server speaking rteval's reference protocol",
		endpoint: "ws://localhost:8080/",
		entry: func(ep string) string {
			return `
  # Your agent, added by rteval init: it speaks the reference protocol
  # (JSON control and binary PCM over a WebSocket; adapter/canonical/wire).
  my-agent:
    adapter: canonical
    transport: websocket
    endpoint: ` + ep + `
`
		},
		next: `  start your agent, then
  rteval run golden --target my-agent                        # what SKIPs shows what it does not report
  rteval bench voice-agent-smoke --targets my-agent          # a first check of your agent
`,
	},
	{
		key:    "bridge",
		choice: "something else: a small program (a bridge) connects rteval to it",
		entry: func(string) string {
			return `
  # Your agent, added by rteval init: rteval runs the bridge per session
  # and speaks JSON lines with it (docs/external-adapter.md). It starts as
  # a copy of the toy agent; declare only what your agent really reports.
  my-agent:
    adapter: external
    command: ["python3", "` + myBridge + `"]
    capabilities: [audio.input, audio.output, text.input, agent.realtime, agent.interruption, observe.vad, observe.response, observe.agent_text]
`
		},
		next: `  rteval conform --target my-agent                           # the bridge works as is: a toy agent
                                                             # (python3 needed)
  edit ` + myBridge + `                            # call your agent in place of the toy
  rteval conform --target my-agent                           # check it again
  rteval bench voice-agent-smoke --targets my-agent          # a first check of your agent
`,
	},
	{
		key:    "none",
		choice: "skip: try rteval on its mock agents first",
		next: `  edit targets.yaml                                          # a Pipecat bot: use my-pipecat-bot; LiveKit:
                                                             # my-livekit-agent; GPT-Live or Zoom's protocol:
                                                             # copy openai-live or zoom-va; anything else:
                                                             # copy toy-agent, start your bridge from ` + exampleBridge + `
                                                             # (or run rteval init --force again and answer the question)
  rteval conform --target toy-agent                          # checks a bridge (python3 needed for the example)
  rteval bench voice-agent-smoke --targets toy-agent         # then the smoke benchmark
`,
	},
}

func agentKeys() []string {
	keys := make([]string, len(agentKinds))
	for i, k := range agentKinds {
		keys[i] = k.key
	}
	return keys
}

func findAgentKind(key string) (agentKind, bool) {
	for _, k := range agentKinds {
		if k.key == key {
			return k, true
		}
	}
	return agentKind{}, false
}

// isTerminal reports whether f is a terminal, where init may ask: a
// character device other than the null device (which CI and go test give).
func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(fi, null)
}

// askAgent asks what the agent is built on and, if it has one, its
// endpoint. An empty answer takes the default: skip, or the endpoint shown.
func askAgent(in io.Reader, out io.Writer) (agentKind, string, error) {
	r := bufio.NewReader(in)
	fmt.Fprintln(out, "What is your agent built on?")
	for i, k := range agentKinds {
		fmt.Fprintf(out, "  %d  %s\n", i+1, k.choice)
	}
	var kind agentKind
	for {
		fmt.Fprintf(out, "choose 1-%d [%d]: ", len(agentKinds), len(agentKinds))
		line, err := r.ReadString('\n')
		line = strings.TrimSpace(line)
		if line == "" && err != nil {
			return agentKind{}, "", fmt.Errorf("no answer: %w", err)
		}
		if line == "" {
			line = strconv.Itoa(len(agentKinds))
		}
		n, convErr := strconv.Atoi(line)
		if k, ok := findAgentKind(line); ok {
			kind = k
			break
		}
		if convErr == nil && n >= 1 && n <= len(agentKinds) {
			kind = agentKinds[n-1]
			break
		}
		fmt.Fprintf(out, "answer a number from 1 to %d\n", len(agentKinds))
	}
	if kind.endpoint == "" {
		return kind, "", nil
	}
	for {
		ask := kind.ask
		if ask == "" {
			ask = "its WebSocket URL"
		}
		fmt.Fprintf(out, "%s [%s]: ", ask, kind.endpoint)
		line, err := r.ReadString('\n')
		line = strings.TrimSpace(line)
		if line == "" {
			if err != nil {
				return agentKind{}, "", fmt.Errorf("no answer: %w", err)
			}
			line = kind.endpoint
		}
		if e := checkEndpoint(line); e != nil {
			fmt.Fprintln(out, e)
			if err != nil {
				return agentKind{}, "", e
			}
			continue
		}
		return kind, line, nil
	}
}

func checkEndpoint(ep string) error {
	if !strings.HasPrefix(ep, "ws://") && !strings.HasPrefix(ep, "wss://") {
		return fmt.Errorf("%q is not a WebSocket URL: it starts with ws:// or wss://", ep)
	}
	if strings.ContainsAny(ep, " \t\"'#") {
		return fmt.Errorf("%q has a space, quote or #", ep)
	}
	return nil
}
