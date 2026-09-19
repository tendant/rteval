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
	Version  string                 `yaml:"version" json:"version"`
	Name     string                 `yaml:"name" json:"name"`
	Tags     []string               `yaml:"tags,omitempty" json:"tags,omitempty"`
	Requires capability.Requirement `yaml:"requires" json:"requires"`
	Steps    []Step                 `yaml:"steps" json:"steps"`
	Oracles  []Oracle               `yaml:"oracles,omitempty" json:"oracles,omitempty"`
	// Faults are injected on the runner side for the whole session
	// (design §26): network latency/jitter, client disconnect, slow reads.
	Faults []Fault `yaml:"faults,omitempty" json:"faults,omitempty"`
	// Tools are what the runner offers the agent and how it answers each
	// call (design §19). The runner plays the world: it records
	// tool.started/completed/failed and returns the declared result.
	Tools []Tool `yaml:"tools,omitempty" json:"tools,omitempty"`

	// Path is where the scenario was loaded from; used to resolve fixtures.
	Path string `yaml:"-" json:"path,omitempty"`
}

// Tool is a tool the scenario offers and the runner answers.
type Tool struct {
	Name string `yaml:"name" json:"name"`
	// Arguments are example arguments; mock agents call with them.
	Arguments map[string]any `yaml:"arguments,omitempty" json:"arguments,omitempty"`
	// Result is returned to the agent (any JSON value).
	Result any `yaml:"result,omitempty" json:"result,omitempty"`
	// Error, when set, is returned instead of Result and the call is
	// recorded as tool.failed.
	Error string `yaml:"error,omitempty" json:"error,omitempty"`
	// Delay simulates execution time before answering (tool-timeout tests).
	Delay Duration `yaml:"delay,omitempty" json:"delay,omitempty"`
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
)

// Step is one scenario action. Exactly one of the pointer fields is set,
// matching Kind.
type Step struct {
	Kind      string     `json:"kind"`
	SendAudio *SendAudio `json:"send_audio,omitempty"`
	SendText  *SendText  `json:"send_text,omitempty"`
	WaitFor   *WaitFor   `json:"wait_for,omitempty"`
	WaitQuiet *WaitQuiet `json:"wait_quiet,omitempty"`
	Sleep     *Duration  `json:"sleep,omitempty"`
}

// SendAudio streams a fixture to the target.
type SendAudio struct {
	// File is a path relative to the scenario file.
	File string `yaml:"file" json:"file"`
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
	for i, st := range s.Steps {
		if err := st.validate(); err != nil {
			return fmt.Errorf("steps[%d] (%s): %w", i, st.Kind, err)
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
		if st.SendAudio.File == "" {
			return fmt.Errorf("file is required")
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
