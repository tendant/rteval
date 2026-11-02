// Package capability defines the behaviour vocabulary targets expose and
// scenarios require (design §7). Capabilities describe behaviour, not brands.
package capability

import (
	"fmt"
	"sort"
)

// Capability is a single behavioural capability, e.g. "agent.interruption".
type Capability string

// Initial stable vocabulary.
const (
	AudioInput  Capability = "audio.input"
	AudioOutput Capability = "audio.output"

	TextInput  Capability = "text.input"
	TextOutput Capability = "text.output"

	ASRBatch     Capability = "asr.batch"
	ASRStreaming Capability = "asr.streaming"

	TTSBatch     Capability = "tts.batch"
	TTSStreaming Capability = "tts.streaming"

	TranslationText   Capability = "translation.text"
	TranslationSpeech Capability = "translation.speech"

	AgentRealtime     Capability = "agent.realtime"
	AgentInterruption Capability = "agent.interruption"
	AgentTools        Capability = "agent.tools"

	// Introspection: the target reports these lifecycle events on the
	// timeline. Scenarios that assert on vad.* or agent.response.* events
	// must require them; a full-duplex service that exposes neither still
	// supports barge-in, it just cannot be observed at that granularity.
	ObserveVAD      Capability = "observe.vad"
	ObserveResponse Capability = "observe.response"
	// ObserveAgentText: the target reports what the agent says as text
	// (agent.text). A simulated user (the converse step) reacts to it.
	ObserveAgentText Capability = "observe.agent_text"

	TransportHTTP      Capability = "transport.http"
	TransportWebSocket Capability = "transport.websocket"
	TransportWebRTC    Capability = "transport.webrtc"
	TransportGRPC      Capability = "transport.grpc"
)

// Known is the set of capabilities the framework understands. Scenarios
// and adapters referencing an unknown capability fail validation.
var Known = NewSet(
	AudioInput, AudioOutput,
	TextInput, TextOutput,
	ASRBatch, ASRStreaming,
	TTSBatch, TTSStreaming,
	TranslationText, TranslationSpeech,
	AgentRealtime, AgentInterruption, AgentTools,
	ObserveVAD, ObserveResponse, ObserveAgentText,
	TransportHTTP, TransportWebSocket, TransportWebRTC, TransportGRPC,
)

// Set is an unordered set of capabilities.
type Set map[Capability]struct{}

// NewSet builds a Set from the given capabilities.
func NewSet(caps ...Capability) Set {
	s := make(Set, len(caps))
	for _, c := range caps {
		s[c] = struct{}{}
	}
	return s
}

// Has reports whether c is in the set.
func (s Set) Has(c Capability) bool {
	_, ok := s[c]
	return ok
}

// Sorted returns the capabilities in lexical order, for stable output.
func (s Set) Sorted() []Capability {
	out := make([]Capability, 0, len(s))
	for c := range s {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Requirement is what a scenario declares it needs from a target.
// All entries must be present; at least one of Any must be present if Any
// is non-empty.
type Requirement struct {
	All []Capability `yaml:"all,omitempty" json:"all,omitempty"`
	Any []Capability `yaml:"any,omitempty" json:"any,omitempty"`
}

// Validate reports the first unknown capability in the requirement.
func (r Requirement) Validate() error {
	for _, c := range append(append([]Capability{}, r.All...), r.Any...) {
		if !Known.Has(c) {
			return fmt.Errorf("unknown capability %q", c)
		}
	}
	return nil
}

// Decision is the result of checking a requirement against a target.
type Decision struct {
	// Run is true when the scenario may execute on the target.
	Run bool
	// Missing lists the capabilities that caused a SKIP: every absent All
	// entry, and every Any entry when none of Any was present.
	Missing []Capability
}

// Check decides RUN or SKIP for a requirement against a target's set.
// A missing capability is a SKIP, never a target failure (design §4.2).
func Check(req Requirement, have Set) Decision {
	var missing []Capability
	for _, c := range req.All {
		if !have.Has(c) {
			missing = append(missing, c)
		}
	}
	if len(req.Any) > 0 {
		anyOK := false
		for _, c := range req.Any {
			if have.Has(c) {
				anyOK = true
				break
			}
		}
		if !anyOK {
			missing = append(missing, req.Any...)
		}
	}
	return Decision{Run: len(missing) == 0, Missing: missing}
}
