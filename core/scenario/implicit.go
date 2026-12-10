package scenario

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tendant/rteval/core/capability"
)

// IsFixture reports whether path is a fixture a scenario can be derived
// from with no YAML: audio (.wav) or text (.txt).
func IsFixture(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".wav", ".txt":
		return true
	}
	return false
}

// FromFixture derives an implicit scenario from a dropped fixture and the
// target's capabilities, so a file can be tested with no YAML at all:
//
//   - name.wav                audio in. Against a batch recogniser: transcribe
//     it; against a realtime agent: speak it and wait for the reply.
//   - name.wav + name.txt     the .txt is the reference transcript: WER and
//     entity fidelity (numbers, amounts, IDs found in the reference) are
//     checked as well.
//   - name.txt (alone)        text in. Against a TTS engine: synthesise it;
//     against a translator: translate it; against a text-capable agent:
//     say it and wait for the reply; against an agent that only takes
//     audio: speak it with the run's voice.
//
// Budgets are deliberately generous defaults; write a YAML scenario when
// you need your own. The derived scenario carries its own path so relative
// fixture resolution works, and its name is the file's base name.
func FromFixture(path string, caps capability.Set) (*Scenario, error) {
	ext := strings.ToLower(filepath.Ext(path))
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	sc := &Scenario{Version: Version, Name: base, Tags: []string{"implicit"}, Path: path}
	fileRef := filepath.Base(path) // relative to the scenario's own directory

	switch ext {
	case ".wav":
		reference := ""
		if b, err := os.ReadFile(strings.TrimSuffix(path, filepath.Ext(path)) + ".txt"); err == nil {
			reference = strings.TrimSpace(string(b))
		}
		switch {
		case caps.Has(capability.ASRBatch):
			sc.Tags = append(sc.Tags, "asr")
			sc.Requires = capability.Requirement{All: []capability.Capability{capability.AudioInput, capability.ASRBatch}}
			sc.Steps = []Step{
				{Kind: StepSendAudio, SendAudio: &SendAudio{File: fileRef}},
				{Kind: StepCommit},
				{Kind: StepWaitFor, WaitFor: &WaitFor{Event: "asr.final", Timeout: Duration(60e9)}},
			}
			sc.Oracles = []Oracle{{Kind: "transcript", Params: map[string]any{"event": "asr.final"}}}
			if reference != "" {
				sc.Oracles = append(sc.Oracles, Oracle{Kind: "wer", Params: map[string]any{"reference": reference, "lt": 0.2}})
				if ents := Entities(reference); len(ents) > 0 {
					sc.Oracles = append(sc.Oracles, Oracle{Kind: "entities", Params: map[string]any{"expect": ents}})
				}
			}
			sc.Oracles = append(sc.Oracles, Oracle{Kind: "no_error"})
		case caps.Has(capability.AgentRealtime) && caps.Has(capability.AudioOutput):
			sc.Tags = append(sc.Tags, "agent")
			sc.Requires = capability.Requirement{All: []capability.Capability{capability.AudioInput, capability.AudioOutput, capability.AgentRealtime}}
			sc.Steps = []Step{
				{Kind: StepSendAudio, SendAudio: &SendAudio{File: fileRef, Realtime: true}},
				{Kind: StepWaitFor, WaitFor: &WaitFor{Event: "agent.audio.started", Timeout: Duration(10e9)}},
				{Kind: StepWaitQuiet, WaitQuiet: &WaitQuiet{Duration: Duration(1e9), Timeout: Duration(60e9)}},
			}
			sc.Oracles = []Oracle{
				{Kind: "latency", Params: map[string]any{"from": "user.audio.ended", "to": "agent.audio.started", "lt": "3s", "metric": "response_latency_ms"}},
				{Kind: "audio", Params: map[string]any{"min_duration": "300ms", "min_rms": 0.005}},
				{Kind: "transcript", Params: map[string]any{"event": "asr.partial", "optional": true}},
				{Kind: "no_error"},
			}
		default:
			return nil, fmt.Errorf("%s: the target can neither transcribe audio (asr.batch) nor converse (agent.realtime + audio.output)", path)
		}
	case ".txt":
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		text := strings.TrimSpace(string(b))
		if text == "" {
			return nil, fmt.Errorf("%s: empty", path)
		}
		switch {
		case caps.Has(capability.TTSBatch):
			sc.Tags = append(sc.Tags, "tts")
			sc.Requires = capability.Requirement{All: []capability.Capability{capability.TextInput, capability.AudioOutput}}
			sc.Steps = []Step{
				{Kind: StepSendText, SendText: &SendText{Text: text}},
				{Kind: StepWaitFor, WaitFor: &WaitFor{Event: "agent.audio.started", Timeout: Duration(30e9)}},
				{Kind: StepWaitQuiet, WaitQuiet: &WaitQuiet{Duration: Duration(1e9), Timeout: Duration(60e9)}},
			}
			sc.Oracles = []Oracle{
				{Kind: "latency", Params: map[string]any{"from": "user.text.sent", "to": "agent.audio.started", "lt": "10s", "metric": "tts_ttfa_ms"}},
				{Kind: "audio", Params: map[string]any{"min_duration": "300ms", "min_rms": 0.005, "max_clipping": 0.001}},
				{Kind: "no_error"},
			}
		case caps.Has(capability.TranslationText):
			sc.Tags = append(sc.Tags, "translation")
			sc.Requires = capability.Requirement{All: []capability.Capability{capability.TextInput, capability.TextOutput, capability.TranslationText}}
			sc.Steps = []Step{
				{Kind: StepSendText, SendText: &SendText{Text: text}},
				{Kind: StepWaitFor, WaitFor: &WaitFor{Event: "translation.completed", Timeout: Duration(60e9)}},
			}
			sc.Oracles = []Oracle{{Kind: "transcript", Params: map[string]any{"event": "translation.completed"}}}
			if ents := Entities(text); len(ents) > 0 {
				sc.Oracles = append(sc.Oracles, Oracle{Kind: "entities", Params: map[string]any{"event": "translation.completed", "expect": ents}})
			}
			sc.Oracles = append(sc.Oracles, Oracle{Kind: "no_error"})
		case caps.Has(capability.TextInput) && caps.Has(capability.AudioOutput):
			sc.Tags = append(sc.Tags, "agent")
			sc.Requires = capability.Requirement{All: []capability.Capability{capability.TextInput, capability.AudioOutput}}
			sc.Steps = []Step{
				{Kind: StepSendText, SendText: &SendText{Text: text}},
				{Kind: StepWaitFor, WaitFor: &WaitFor{Event: "agent.audio.started", Timeout: Duration(10e9)}},
				{Kind: StepWaitQuiet, WaitQuiet: &WaitQuiet{Duration: Duration(1e9), Timeout: Duration(60e9)}},
			}
			sc.Oracles = []Oracle{
				{Kind: "latency", Params: map[string]any{"from": "user.text.sent", "to": "agent.audio.started", "lt": "3s", "metric": "response_latency_ms"}},
				{Kind: "audio", Params: map[string]any{"min_duration": "300ms", "min_rms": 0.005}},
				{Kind: "no_error"},
			}
		case caps.Has(capability.AgentRealtime) && caps.Has(capability.AudioInput) && caps.Has(capability.AudioOutput):
			// An agent that only listens: the text is spoken to it.
			sc.Tags = append(sc.Tags, "agent")
			sc.Requires = capability.Requirement{All: []capability.Capability{capability.AudioInput, capability.AudioOutput, capability.AgentRealtime}}
			sc.Steps = []Step{
				{Kind: StepSendAudio, SendAudio: &SendAudio{Say: text, Realtime: true}},
				{Kind: StepWaitFor, WaitFor: &WaitFor{Event: "agent.audio.started", Timeout: Duration(10e9)}},
				{Kind: StepWaitQuiet, WaitQuiet: &WaitQuiet{Duration: Duration(1e9), Timeout: Duration(60e9)}},
			}
			sc.Oracles = []Oracle{
				{Kind: "latency", Params: map[string]any{"from": "user.audio.ended", "to": "agent.audio.started", "lt": "3s", "metric": "response_latency_ms"}},
				{Kind: "audio", Params: map[string]any{"min_duration": "300ms", "min_rms": 0.005}},
				{Kind: "no_error"},
			}
		default:
			return nil, fmt.Errorf("%s: the target does not take text (tts.batch, translation.text, text.input + audio.output, or a realtime agent with audio.input to speak it to)", path)
		}
	default:
		return nil, fmt.Errorf("%s: not a fixture (.wav or .txt)", path)
	}
	labelImplicit(sc)
	return sc, sc.Validate()
}

// labelImplicit says in plain words what a derived scenario looks for and
// what each of its checks expects, as a written scenario's behavior: and
// label: do.
func labelImplicit(sc *Scenario) {
	var behavior []string
	for i := range sc.Oracles {
		o := &sc.Oracles[i]
		if o.Params == nil {
			o.Params = map[string]any{}
		}
		var label string
		switch o.Kind {
		case "transcript":
			switch o.Params["event"] {
			case "asr.final":
				label, behavior = "What it heard", append(behavior, "Transcribes the recording")
			case "translation.completed":
				label, behavior = "The translation", append(behavior, "Translates the text")
			default:
				label = "What the agent heard"
			}
		case "wer":
			label = fmt.Sprintf("Word error rate under %v%%", o.Params["lt"].(float64)*100)
		case "entities":
			label = "The numbers and IDs are exact"
		case "latency":
			lt := o.Params["lt"]
			if o.Params["metric"] == "tts_ttfa_ms" {
				label, behavior = fmt.Sprintf("The first audio arrived within %v", lt), append(behavior, "Speaks the text")
			} else {
				label, behavior = fmt.Sprintf("The agent started answering within %v", lt), append(behavior, fmt.Sprintf("Answers within %v", lt))
			}
		case "audio":
			label = "The audio is long enough and not silent"
		case "no_error":
			label = "The target reported no errors"
		}
		if _, ok := o.Params["label"]; !ok && label != "" {
			o.Params["label"] = label
		}
	}
	if sc.Behavior == "" && len(behavior) > 0 {
		sc.Behavior = behavior[0]
	}
}

// entityPattern finds tokens worth checking exactly: anything containing a
// digit, with attached currency, separators and units.
var entityPattern = regexp.MustCompile(`[$€£¥]?\d[\d,.:/-]*\d%?|\b\d\b`)

// Entities extracts numbers, amounts, dates, times and identifiers from a
// reference text: the values a recogniser or translator must not alter
// (design §18).
func Entities(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range entityPattern.FindAllString(text, -1) {
		m = strings.TrimRight(m, ".,:")
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}
