// Package timeline is the canonical observation model (design §14, §15).
//
// A timeline is an append-only sequence of records: events (instantaneous),
// spans (with duration), and samples (time-series measurements). Every record
// carries t_ns, nanoseconds since the run's t0 on the runner's monotonic
// clock, and a wall-clock time used only for correlation.
package timeline

import "time"

// Kind is the record type.
type Kind string

const (
	KindEvent  Kind = "event"
	KindSpan   Kind = "span"
	KindSample Kind = "sample"
)

// Canonical event names (design §14.2). Ownership: the runner records
// session.*, user.*, agent.audio.* and, because it executes tools as the
// world, tool.started/completed/failed, and, because it plays the user in
// a conversation, user.reply; adapters record the rest, including
// tool.requested and agent.text.
const (
	SessionCreated     = "session.created"
	SessionConnected   = "session.connected"
	SessionReconnected = "session.reconnected"
	SessionClosed      = "session.closed"

	UserAudioStarted = "user.audio.started"
	UserAudioEnded   = "user.audio.ended"
	UserTextSent     = "user.text.sent"
	// UserReply is the simulated user choosing a reply to an agent turn
	// (design §8 converse): attrs id, turn, agent_text.
	UserReply = "user.reply"

	VADSpeechStarted = "vad.speech.started"
	VADSpeechEnded   = "vad.speech.ended"
	VADEOT           = "vad.eot"

	ASRPartial = "asr.partial"
	ASRFinal   = "asr.final"

	TranslationStarted   = "translation.started"
	TranslationCompleted = "translation.completed"

	AgentResponseStarted   = "agent.response.started"
	AgentResponseCancelled = "agent.response.cancelled"
	AgentResponseCompleted = "agent.response.completed"
	// AgentText is text the agent produced: a transcript of its speech or
	// its text output, as the target reports it (attrs text, final).
	AgentText = "agent.text"

	LLMStarted    = "llm.started"
	LLMFirstToken = "llm.first_token"
	LLMCompleted  = "llm.completed"

	ToolRequested = "tool.requested"
	ToolStarted   = "tool.started"
	ToolCompleted = "tool.completed"
	ToolFailed    = "tool.failed"
	// DelegationAnswered is the runner's backend sending a delegating
	// agent its answer to say (attrs id, the delegation).
	DelegationAnswered = "delegation.answered"

	TTSStarted    = "tts.started"
	TTSFirstAudio = "tts.first_audio"
	TTSCompleted  = "tts.completed"

	AgentAudioStarted = "agent.audio.started"
	AgentAudioStopped = "agent.audio.stopped"

	Error = "error"
)

// Record is one timeline entry. Fields not relevant to a Kind are omitted
// from JSON.
type Record struct {
	Kind Kind   `json:"kind"`
	Name string `json:"name"`

	// TNs is nanoseconds since the run's t0 (runner monotonic clock).
	TNs int64 `json:"t_ns"`
	// EndTNs is set for spans only.
	EndTNs int64 `json:"end_t_ns,omitempty"`
	// Wall is wall-clock time, for correlation only. Never subtract two
	// wall clocks from different machines and call it latency.
	Wall time.Time `json:"wall"`

	SessionID     string `json:"session_id,omitempty"`
	InteractionID string `json:"interaction_id,omitempty"`
	SpanID        string `json:"span_id,omitempty"`
	ParentSpanID  string `json:"parent_span_id,omitempty"`

	// Value and Unit are set for samples only.
	Value *float64 `json:"value,omitempty"`
	Unit  string   `json:"unit,omitempty"`

	// Attributes are canonical, vendor-neutral key/values.
	Attributes map[string]any `json:"attributes,omitempty"`
	// Adapter holds opaque vendor diagnostic metadata (design §13). Core
	// evaluators must ignore it.
	Adapter map[string]any `json:"adapter,omitempty"`
}

// Duration returns the span duration; zero for non-spans.
func (r Record) Duration() time.Duration {
	if r.Kind != KindSpan {
		return 0
	}
	return time.Duration(r.EndTNs - r.TNs)
}

// Option mutates a record before it is appended.
type Option func(*Record)

// WithSession sets the session id.
func WithSession(id string) Option { return func(r *Record) { r.SessionID = id } }

// WithInteraction sets the interaction id.
func WithInteraction(id string) Option { return func(r *Record) { r.InteractionID = id } }

// WithSpan sets the span id (and optionally parent).
func WithSpan(id, parent string) Option {
	return func(r *Record) { r.SpanID = id; r.ParentSpanID = parent }
}

// WithAttr sets one canonical attribute.
func WithAttr(k string, v any) Option {
	return func(r *Record) {
		if r.Attributes == nil {
			r.Attributes = map[string]any{}
		}
		r.Attributes[k] = v
	}
}

// WithAdapter sets one opaque adapter diagnostic value.
func WithAdapter(k string, v any) Option {
	return func(r *Record) {
		if r.Adapter == nil {
			r.Adapter = map[string]any{}
		}
		r.Adapter[k] = v
	}
}

// WithUnit sets the unit of a sample.
func WithUnit(u string) Option { return func(r *Record) { r.Unit = u } }

// KnownEvents is the canonical event vocabulary. Scenarios may only wait
// for or assert on these names; adapters must translate vendor events
// into them.
var KnownEvents = map[string]bool{
	SessionCreated: true, SessionConnected: true, SessionReconnected: true, SessionClosed: true,
	UserAudioStarted: true, UserAudioEnded: true, UserTextSent: true, UserReply: true,
	VADSpeechStarted: true, VADSpeechEnded: true, VADEOT: true,
	ASRPartial: true, ASRFinal: true,
	TranslationStarted: true, TranslationCompleted: true,
	AgentResponseStarted: true, AgentResponseCancelled: true, AgentResponseCompleted: true, AgentText: true,
	LLMStarted: true, LLMFirstToken: true, LLMCompleted: true,
	ToolRequested: true, ToolStarted: true, ToolCompleted: true, ToolFailed: true, DelegationAnswered: true,
	TTSStarted: true, TTSFirstAudio: true, TTSCompleted: true,
	AgentAudioStarted: true, AgentAudioStopped: true,
	Error: true,
}
