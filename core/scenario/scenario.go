// Package scenario parses and validates the declarative scenario DSL
// (design §8). A scenario describes behaviour only: it must contain no
// endpoints, credentials, model names, or vendor event names.
package scenario

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/timeline"
)

// Version is the only supported scenario schema version.
const Version = "v1"

// Scenario is one logical interaction and how to judge it.
type Scenario struct {
	Version string `yaml:"version" json:"version"`
	Name    string `yaml:"name" json:"name"`
	// Behavior names, in a few words, the good behaviour the scenario
	// looks for ("Keeps talking through \"uh-huh\""); Description says
	// what it tests and what the good and the problem behaviour look
	// like. Reports show both. Each oracle may also carry a `label:`
	// parameter, its expectation in plain words.
	Behavior string `yaml:"behavior,omitempty" json:"behavior,omitempty"`
	// VariantOf names the scenario this one is a condition of (the same
	// task in phone or noisy audio): the report scores the variants
	// together, a check counting only when it held in all of them.
	VariantOf   string                 `yaml:"variant_of,omitempty" json:"variant_of,omitempty"`
	Description string                 `yaml:"description,omitempty" json:"description,omitempty"`
	Tags        []string               `yaml:"tags,omitempty" json:"tags,omitempty"`
	Requires    capability.Requirement `yaml:"requires" json:"requires"`
	Steps       []Step                 `yaml:"steps" json:"steps"`
	Oracles     []Oracle               `yaml:"oracles,omitempty" json:"oracles,omitempty"`
	// Faults are injected on the runner side for the whole session
	// (design §26): network latency/jitter, client disconnect, slow reads.
	Faults []Fault `yaml:"faults,omitempty" json:"faults,omitempty"`
	// Tools are what the runner offers the agent and how it answers each
	// call (design §19). The runner plays the world: it records
	// tool.started/completed/failed and returns the declared result.
	Tools []Tool `yaml:"tools,omitempty" json:"tools,omitempty"`
	// Instructions are the agent's policy for this scenario, as τ-Voice
	// gives each domain one ("read the booking back before acting").
	// Adapters that take instructions append them to the target's own.
	Instructions string `yaml:"instructions,omitempty" json:"instructions,omitempty"`
	// User is the simulated user a converse step plays (design §8): a
	// first-match table of replies to agent turns. The runner plays the
	// user as it plays the world for tools.
	User *User `yaml:"user,omitempty" json:"user,omitempty"`

	// Path is where the scenario was loaded from; used to resolve fixtures.
	Path string `yaml:"-" json:"path,omitempty"`
}

// Tool is a tool the scenario offers and the runner answers.
type Tool struct {
	Name string `yaml:"name" json:"name"`
	// Arguments are example arguments; mock agents call with them.
	Arguments map[string]any `yaml:"arguments,omitempty" json:"arguments,omitempty"`
	// Description says what the tool does, and Descriptions what each
	// argument is and its format ("24-hour time, HH:MM"), as a real
	// tool's schema would: without them an agent sees only the example.
	Description  string            `yaml:"description,omitempty" json:"description,omitempty"`
	Descriptions map[string]string `yaml:"descriptions,omitempty" json:"descriptions,omitempty"`
	// Result is returned to the agent (any JSON value).
	Result any `yaml:"result,omitempty" json:"result,omitempty"`
	// Error, when set, is returned instead of Result and the call is
	// recorded as tool.failed.
	Error string `yaml:"error,omitempty" json:"error,omitempty"`
	// Delay simulates execution time before answering (tool-timeout tests).
	Delay Duration `yaml:"delay,omitempty" json:"delay,omitempty"`
}

// User is a deterministic simulated user: for each agent turn the first
// reply whose When matches the agent's text is sent. It is a lookup table,
// not a script: no branching beyond first match, no loops beyond turns.
type User struct {
	Replies []Reply `yaml:"replies" json:"replies"`
}

// Reply is one entry in the user's table.
type Reply struct {
	// ID names the reply in user.reply events and oracles.
	ID string `yaml:"id" json:"id"`
	// When selects agent turns; nil matches any turn (only allowed last).
	When *When `yaml:"when,omitempty" json:"when,omitempty"`
	// Say is what the user answers. Optional when End is set.
	Say *Say `yaml:"say,omitempty" json:"say,omitempty"`
	// Max limits how many times this reply may fire (0 = unlimited).
	Max int `yaml:"max,omitempty" json:"max,omitempty"`
	// End finishes the conversation after saying Say (if any).
	End bool `yaml:"end,omitempty" json:"end,omitempty"`
}

// When matches an agent turn.
type When struct {
	// AgentSays matches if the turn's text contains any of these phrases,
	// case-insensitively, with whitespace collapsed.
	AgentSays []string `yaml:"agent_says" json:"agent_says"`
}

// Say is a user utterance in one or both forms. The runner sends audio
// when the target takes audio input and the reply has some (a fixture, or
// Text spoken by a voice), otherwise Text when it takes text.
//
// The scalar form `say: Thanks. That is all.` is Text with Speak set.
type Say struct {
	Text string `yaml:"text,omitempty" json:"text,omitempty"`
	// Audio is a fixture path relative to the scenario file, sent in
	// realtime.
	Audio string `yaml:"audio,omitempty" json:"audio,omitempty"`
	// Speak turns Text into audio with the run's voice (--voice) instead
	// of a fixture. The voice is not named here: like the target, it is
	// the run's choice, so the scenario stays portable.
	Speak bool `yaml:"speak,omitempty" json:"speak,omitempty"`
	// Spoken is the synthesised audio, filled in before the run.
	Spoken string `yaml:"-" json:"spoken,omitempty"`
}

// UnmarshalYAML accepts the scalar form: the text, spoken.
func (s *Say) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*s = Say{Text: n.Value, Speak: true}
		return nil
	}
	type plain Say
	return n.Decode((*plain)(s))
}

func (u *User) validate() error {
	if len(u.Replies) == 0 {
		return fmt.Errorf("at least one reply is required")
	}
	seen := map[string]bool{}
	for i, r := range u.Replies {
		if r.ID == "" {
			return fmt.Errorf("replies[%d]: id is required", i)
		}
		if seen[r.ID] {
			return fmt.Errorf("replies[%d]: duplicate id %q", i, r.ID)
		}
		seen[r.ID] = true
		if r.When == nil && i != len(u.Replies)-1 {
			return fmt.Errorf("replies[%d] (%s): a reply without when matches every turn and must be last", i, r.ID)
		}
		if r.When != nil && len(r.When.AgentSays) == 0 {
			return fmt.Errorf("replies[%d] (%s): when.agent_says needs at least one phrase", i, r.ID)
		}
		if r.Say == nil && !r.End {
			return fmt.Errorf("replies[%d] (%s): say or end is required", i, r.ID)
		}
		if r.Say != nil && r.Say.Text == "" && r.Say.Audio == "" {
			return fmt.Errorf("replies[%d] (%s): say needs text and/or audio", i, r.ID)
		}
		if r.Say != nil && r.Say.Speak && (r.Say.Audio != "" || r.Say.Text == "") {
			return fmt.Errorf("replies[%d] (%s): a spoken reply needs text and no audio", i, r.ID)
		}
		if r.Max < 0 {
			return fmt.Errorf("replies[%d] (%s): max must not be negative", i, r.ID)
		}
	}
	return nil
}

// Fault is one injected fault; exactly one field is set.
type Fault struct {
	Network *NetworkFault `yaml:"network,omitempty" json:"network,omitempty"`
	Client  *ClientFault  `yaml:"client,omitempty" json:"client,omitempty"`
}

// NetworkFault delays traffic in both directions.
type NetworkFault struct {
	Latency Duration `yaml:"latency,omitempty" json:"latency,omitempty"`
	Jitter  Duration `yaml:"jitter,omitempty" json:"jitter,omitempty"`
	Seed    int64    `yaml:"seed,omitempty" json:"seed,omitempty"`
}

// ClientFault makes the runner misbehave as a client.
type ClientFault struct {
	DisconnectAfter Duration `yaml:"disconnect_after,omitempty" json:"disconnect_after,omitempty"`
	SlowReader      Duration `yaml:"slow_reader,omitempty" json:"slow_reader,omitempty"`
}

func (f Fault) validate() error {
	switch {
	case f.Network != nil && f.Client != nil, f.Network == nil && f.Client == nil:
		return fmt.Errorf("a fault is exactly one of network or client")
	case f.Network != nil:
		if f.Network.Latency < 0 || f.Network.Jitter < 0 || (f.Network.Latency == 0 && f.Network.Jitter == 0) {
			return fmt.Errorf("network fault needs a positive latency and/or jitter")
		}
	case f.Client != nil:
		if f.Client.DisconnectAfter < 0 || f.Client.SlowReader < 0 || (f.Client.DisconnectAfter == 0 && f.Client.SlowReader == 0) {
			return fmt.Errorf("client fault needs disconnect_after and/or slow_reader")
		}
	}
	return nil
}

// Step kinds.
const (
	StepSendAudio = "send_audio"
	StepSendText  = "send_text"
	StepWaitFor   = "wait_for"
	StepSleep     = "sleep"
	// StepCommit tells the target the current input is complete. Batch
	// targets (e.g. HTTP ASR) process on commit; realtime targets with
	// server VAD may treat it as an early end-of-turn or ignore it.
	StepCommit = "commit"
	// StepWaitQuiet blocks until no agent audio has been received for a
	// duration: the scenario-level notion of "the agent has finished its
	// turn", distinct from agent.audio.stopped, which fires on any pause.
	StepWaitQuiet = "wait_quiet"
	// StepConverse hands the turns to the scenario's simulated user until
	// a reply ends the conversation, an event occurs, or turns run out.
	StepConverse = "converse"
)

// StepKinds lists every step kind, for documentation checks.
var StepKinds = []string{StepSendAudio, StepSendText, StepCommit, StepWaitFor, StepWaitQuiet, StepSleep, StepConverse}

// Step is one scenario action. Exactly one of the pointer fields is set,
// matching Kind.
type Step struct {
	Kind      string     `json:"kind"`
	SendAudio *SendAudio `json:"send_audio,omitempty"`
	SendText  *SendText  `json:"send_text,omitempty"`
	WaitFor   *WaitFor   `json:"wait_for,omitempty"`
	WaitQuiet *WaitQuiet `json:"wait_quiet,omitempty"`
	Converse  *Converse  `json:"converse,omitempty"`
	Sleep     *Duration  `json:"sleep,omitempty"`
}

// SendAudio streams a fixture, or text spoken by a voice, to the target.
type SendAudio struct {
	// File is a path relative to the scenario file.
	File string `yaml:"file,omitempty" json:"file,omitempty"`
	// Say is text to speak instead of a file, in the run's voice
	// (--voice). It is synthesised once, before the session starts, and
	// cached.
	Say string `yaml:"say,omitempty" json:"say,omitempty"`
	// Spoken is the synthesised audio of Say, filled in before the run.
	Spoken string `yaml:"-" json:"spoken,omitempty"`
	// Realtime paces frames at media speed on the runner clock.
	Realtime bool `yaml:"realtime" json:"realtime"`
	// Frame is the pacing frame size (default 20ms).
	Frame Duration `yaml:"frame,omitempty" json:"frame,omitempty"`
	// Transform degrades the fixture before sending so results can be
	// sliced by condition (design §17, §27).
	Transform *Transform `yaml:"transform,omitempty" json:"transform,omitempty"`
}

// Transform is a degradation applied to a fixture, in order: resample,
// codec round trip, noise.
type Transform struct {
	// SampleRate resamples to this rate in Hz (>= 8000).
	SampleRate int `yaml:"sample_rate,omitempty" json:"sample_rate,omitempty"`
	// Codec round-trips through a lossy codec: g711u.
	Codec string `yaml:"codec,omitempty" json:"codec,omitempty"`
	// SNRDB mixes white noise at this signal-to-noise ratio in dB.
	SNRDB *float64 `yaml:"snr_db,omitempty" json:"snr_db,omitempty"`
	// Seed makes the noise deterministic (default 1).
	Seed int64 `yaml:"seed,omitempty" json:"seed,omitempty"`
	// NoiseTail keeps the noise going this long after the fixture ends
	// (needs snr_db): real background noise does not stop when the user
	// does. user.audio.ended still marks the end of the speech.
	NoiseTail Duration `yaml:"noise_tail,omitempty" json:"noise_tail,omitempty"`
}

// KnownCodecs lists the codec round trips the runner can perform.
var KnownCodecs = map[string]bool{"g711u": true}

func (t *Transform) validate() error {
	if t.SampleRate < 0 || (t.SampleRate > 0 && t.SampleRate < 8000) {
		return fmt.Errorf("transform.sample_rate must be >= 8000")
	}
	if t.Codec != "" && !KnownCodecs[t.Codec] {
		return fmt.Errorf("transform.codec %q is not supported", t.Codec)
	}
	if t.SNRDB != nil && (*t.SNRDB < -20 || *t.SNRDB > 60) {
		return fmt.Errorf("transform.snr_db must be within [-20, 60]")
	}
	if t.NoiseTail.D() > 0 && t.SNRDB == nil {
		return fmt.Errorf("transform.noise_tail needs snr_db")
	}
	if t.SampleRate == 0 && t.Codec == "" && t.SNRDB == nil {
		return fmt.Errorf("transform has no effect")
	}
	return nil
}

// SendText sends a text item.
type SendText struct {
	Text string `yaml:"text" json:"text"`
}

// WaitFor blocks until an event is recorded after the step began.
type WaitFor struct {
	Event   string   `yaml:"event" json:"event"`
	Timeout Duration `yaml:"timeout" json:"timeout"`
	// Count is the occurrence to wait for since the step's cursor (default 1).
	Count int `yaml:"count,omitempty" json:"count,omitempty"`
}

// WaitQuiet blocks until agent audio has been absent for Duration.
type WaitQuiet struct {
	Duration Duration `yaml:"duration" json:"duration"`
	Timeout  Duration `yaml:"timeout" json:"timeout"`
}

// Converse runs the user simulator: after each agent turn (agent audio
// quiet for Quiet), the first matching reply is sent.
type Converse struct {
	// Quiet is the silence that ends an agent turn. It is optional: how
	// long a target pauses mid-answer is a property of the target, set
	// with its turn_quiet config key; Quiet overrides that here.
	Quiet Duration `yaml:"quiet,omitempty" json:"quiet,omitempty"`
	// MaxTurns bounds the agent turns answered (default 10). Reaching it
	// is a FAIL when Until is set and has not occurred.
	MaxTurns int `yaml:"max_turns,omitempty" json:"max_turns,omitempty"`
	// Until, when set, ends the conversation as soon as this event occurs.
	Until string `yaml:"until,omitempty" json:"until,omitempty"`
	// Timeout bounds the whole conversation.
	Timeout Duration `yaml:"timeout" json:"timeout"`
}

// DefaultMaxTurns bounds a converse step without max_turns.
const DefaultMaxTurns = 10

// UnmarshalYAML decodes the `- kind: {...}` single-key mapping form, the
// `- sleep: 500ms` scalar-value form, and the bare `- commit` form.
func (s *Step) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		if n.Value != StepCommit {
			return fmt.Errorf("line %d: unknown step %q", n.Line, n.Value)
		}
		s.Kind = StepCommit
		return nil
	}
	kind, val, err := singleKey(n)
	if err != nil {
		return err
	}
	s.Kind = kind
	switch kind {
	case StepSendAudio:
		s.SendAudio = &SendAudio{}
		return val.Decode(s.SendAudio)
	case StepSendText:
		s.SendText = &SendText{}
		return val.Decode(s.SendText)
	case StepWaitFor:
		s.WaitFor = &WaitFor{}
		return val.Decode(s.WaitFor)
	case StepWaitQuiet:
		s.WaitQuiet = &WaitQuiet{}
		return val.Decode(s.WaitQuiet)
	case StepConverse:
		s.Converse = &Converse{}
		return val.Decode(s.Converse)
	case StepSleep:
		s.Sleep = new(Duration)
		return val.Decode(s.Sleep)
	}
	return fmt.Errorf("line %d: unknown step %q", n.Line, kind)
}

// Oracle is a named check with kind-specific parameters. Core does not know
// the parameter schema; evaluators decode it via Decode.
type Oracle struct {
	Kind   string         `json:"kind"`
	Params map[string]any `json:"params,omitempty"`
	node   *yaml.Node
}

// UnmarshalYAML decodes `- kind: {...}` and the bare `- kind` scalar form.
func (o *Oracle) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		o.Kind = n.Value
		return nil
	}
	kind, val, err := singleKey(n)
	if err != nil {
		return err
	}
	o.Kind = kind
	o.node = val
	if val.Kind == yaml.MappingNode {
		return val.Decode(&o.Params)
	}
	return fmt.Errorf("line %d: oracle %q parameters must be a mapping", n.Line, kind)
}

// Decode unmarshals the oracle's parameters into v. It works both for a
// freshly parsed scenario and for one reloaded from run.json (replay),
// where only Params survives.
func (o *Oracle) Decode(v any) error {
	if o.node != nil {
		return o.node.Decode(v)
	}
	if o.Params == nil {
		return nil
	}
	b, err := yaml.Marshal(o.Params)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(b, v)
}

func singleKey(n *yaml.Node) (string, *yaml.Node, error) {
	if n.Kind != yaml.MappingNode || len(n.Content) != 2 {
		return "", nil, fmt.Errorf("line %d: expected a single-key mapping like `- send_audio: {...}`", n.Line)
	}
	return n.Content[0].Value, n.Content[1], nil
}

// Load reads and validates a scenario file.
func Load(path string) (*Scenario, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s.Path = path
	return s, nil
}

// Parse parses and validates a scenario document.
func Parse(b []byte) (*Scenario, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(b, &root); err != nil {
		return nil, err
	}
	if err := rejectVendorKeys(&root); err != nil {
		return nil, err
	}
	var s Scenario
	if err := root.Decode(&s); err != nil {
		return nil, err
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

// vendorKeys are field names that indicate target configuration leaking
// into a scenario (design §8).
var vendorKeys = map[string]bool{
	"endpoint": true, "url": true, "api_key": true, "apikey": true, "token": true,
	"secret": true, "model": true, "voice": true, "provider": true, "adapter": true,
}

func rejectVendorKeys(n *yaml.Node) error {
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if err := rejectVendorKeys(c); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if vendorKeys[strings.ToLower(k.Value)] {
				return fmt.Errorf("line %d: key %q is target configuration and is not allowed in a scenario", k.Line, k.Value)
			}
			if err := rejectVendorKeys(n.Content[i+1]); err != nil {
				return err
			}
		}
	}
	return nil
}

// Validate checks structural rules that do not depend on a target.
func (s *Scenario) Validate() error {
	if s.Version != Version {
		return fmt.Errorf("unsupported scenario version %q (want %s)", s.Version, Version)
	}
	if s.Name == "" {
		return fmt.Errorf("name is required")
	}
	if err := s.Requires.Validate(); err != nil {
		return fmt.Errorf("requires: %w", err)
	}
	if len(s.Steps) == 0 {
		return fmt.Errorf("at least one step is required")
	}
	converse := false
	for i, st := range s.Steps {
		if err := st.validate(); err != nil {
			return fmt.Errorf("steps[%d] (%s): %w", i, st.Kind, err)
		}
		converse = converse || st.Kind == StepConverse
	}
	switch {
	case s.User != nil && !converse:
		return fmt.Errorf("user: declared but no converse step uses it")
	case s.User == nil && converse:
		return fmt.Errorf("converse step needs a user block")
	case s.User != nil:
		if err := s.User.validate(); err != nil {
			return fmt.Errorf("user: %w", err)
		}
	}
	for i, o := range s.Oracles {
		if o.Kind == "" {
			return fmt.Errorf("oracles[%d]: kind is required", i)
		}
	}
	for i, f := range s.Faults {
		if err := f.validate(); err != nil {
			return fmt.Errorf("faults[%d]: %w", i, err)
		}
	}
	seen := map[string]bool{}
	for i, t := range s.Tools {
		if t.Name == "" {
			return fmt.Errorf("tools[%d]: name is required", i)
		}
		if seen[t.Name] {
			return fmt.Errorf("tools[%d]: duplicate tool %q", i, t.Name)
		}
		seen[t.Name] = true
		if t.Delay < 0 {
			return fmt.Errorf("tools[%d]: delay must not be negative", i)
		}
	}
	return nil
}

func (st Step) validate() error {
	switch st.Kind {
	case StepSendAudio:
		if (st.SendAudio.File == "") == (st.SendAudio.Say == "") {
			return fmt.Errorf("send_audio needs exactly one of file or say")
		}
		if st.SendAudio.Frame < 0 {
			return fmt.Errorf("frame must be positive")
		}
		if st.SendAudio.Transform != nil {
			if err := st.SendAudio.Transform.validate(); err != nil {
				return err
			}
		}
	case StepSendText:
		if st.SendText.Text == "" {
			return fmt.Errorf("text is required")
		}
	case StepWaitFor:
		w := st.WaitFor
		if !timeline.KnownEvents[w.Event] {
			return fmt.Errorf("event %q is not a canonical event name", w.Event)
		}
		if w.Timeout <= 0 {
			return fmt.Errorf("timeout is required")
		}
		if w.Count < 0 {
			return fmt.Errorf("count must be positive")
		}
	case StepWaitQuiet:
		if st.WaitQuiet.Duration <= 0 {
			return fmt.Errorf("duration is required")
		}
		if st.WaitQuiet.Timeout <= 0 {
			return fmt.Errorf("timeout is required")
		}
	case StepConverse:
		c := st.Converse
		if c.Quiet < 0 {
			return fmt.Errorf("quiet must be positive")
		}
		if c.Timeout <= 0 {
			return fmt.Errorf("timeout is required")
		}
		if c.MaxTurns < 0 {
			return fmt.Errorf("max_turns must be positive")
		}
		if c.Until != "" && !timeline.KnownEvents[c.Until] {
			return fmt.Errorf("until: %q is not a canonical event name", c.Until)
		}
	case StepSleep:
		if *st.Sleep <= 0 {
			return fmt.Errorf("sleep must be positive")
		}
	case StepCommit:
	default:
		return fmt.Errorf("unknown step kind")
	}
	return nil
}
