// Package wire holds the subset of OpenAI's GPT-Live WebSocket protocol
// that the adapter and the in-repo imitation (testtarget.LiveServer) use.
//
// Source: developers.openai.com/api/docs/guides/voice-websockets?api=live
// and the Live WebSocket reference, as of 2026-09. Every message is a JSON
// text frame; audio travels base64-encoded inside messages. There are no
// VAD, response-lifecycle, cancel, or audio-done events: the model is full
// duplex and decides when to speak and stop.
package wire

import "encoding/json"

// Endpoint is the production WebSocket URL (no query parameters).
const Endpoint = "wss://api.openai.com/v1/live/sessions"

// Client event types.
const (
	SessionStart       = "session.start"
	SessionUpdate      = "session.update"
	SessionClose       = "session.close"
	InputAudioAppend   = "session.input_audio.append"
	InputAudioMute     = "session.input_audio.mute"
	InputAudioUnmute   = "session.input_audio.unmute"
	InstructionsAppend = "session.instructions.append"
	CommentaryAppend   = "session.commentary.append" // client-delegation result the model says aloud
	ThinkingAppend     = "session.thinking.append"   // client-delegation result as silent context
)

// Server event types.
const (
	SessionStarted        = "session.started"
	SessionUpdated        = "session.updated"
	SessionClosed         = "session.closed"
	OutputAudioDelta      = "session.output_audio.delta"
	InputTranscriptDelta  = "session.input_transcript.delta"
	OutputTranscriptDelta = "session.output_transcript.delta"
	UsageUpdated          = "session.usage.updated"
	DelegationCreated     = "session.delegation.created" // the model asks the client for backend work
	Error                 = "error"
	Info                  = "info"
)

// Event is the envelope for every message in either direction. Fields are
// populated per Type.
type Event struct {
	Type          string `json:"type"`
	EventID       string `json:"event_id,omitempty"`
	ClientEventID string `json:"client_event_id,omitempty"`

	Session *Session `json:"session,omitempty"` // session.start(ed)/update(d)/closed

	Audio string `json:"audio,omitempty"` // input_audio.append: base64 raw audio
	Delta string `json:"delta,omitempty"` // output_audio.delta (base64) / transcript deltas (text)

	// Transcript timing, milliseconds from session start.
	StartMs *float64 `json:"start_ms,omitempty"`
	EndMs   *float64 `json:"end_ms,omitempty"`

	Content string `json:"content,omitempty"` // instructions/commentary/thinking.append
	// DelegationID scopes an append to a client delegation; a JSON null
	// means session-wide, so it is a pointer and only set by appends.
	DelegationID *string `json:"delegation_id,omitempty"`

	// session.delegation.created
	Delegation *Delegation `json:"delegation,omitempty"`
	OffsetMs   *float64    `json:"offset_ms,omitempty"`

	Reason string     `json:"reason,omitempty"` // session.closed
	Usage  *Usage     `json:"usage,omitempty"`  // session.closed / usage.updated
	Error  *ErrorBody `json:"error,omitempty"`

	Code    string `json:"code,omitempty"`    // info
	Message string `json:"message,omitempty"` // info
}

// Session is the configuration sent in session.start and echoed, resolved,
// in session.started.
type Session struct {
	ID           string      `json:"id,omitempty"`
	Model        string      `json:"model,omitempty"`
	Status       string      `json:"status,omitempty"`
	ExpiresAt    float64     `json:"expires_at,omitempty"`
	Instructions string      `json:"instructions,omitempty"`
	Audio        *Audio      `json:"audio,omitempty"`
	Delegation   *Delegation `json:"delegation,omitempty"`
	Store        *bool       `json:"store,omitempty"`
}

// Audio configures the session's single audio format and output voice.
type Audio struct {
	Format *Format `json:"format,omitempty"`
	Output *Output `json:"output,omitempty"`
}

// Format is {"type":"audio/pcm","rate":16000|24000} or G.711 variants.
type Format struct {
	Type string `json:"type"`
	Rate int    `json:"rate,omitempty"`
}

// Output selects the voice.
type Output struct {
	Voice string `json:"voice,omitempty"`
}

// Delegation is the backend mode in session config ({"type":"client"}) and,
// in session.delegation.created, the delegation item (id, type, target).
type Delegation struct {
	Type   string `json:"type"`
	ID     string `json:"id,omitempty"`
	Target string `json:"target,omitempty"`
}

// Usage is cumulative audio usage.
type Usage struct {
	Seconds float64 `json:"seconds"`
}

// ErrorBody is the payload of an error event.
type ErrorBody struct {
	Type          string `json:"type,omitempty"`
	Code          string `json:"code,omitempty"`
	Message       string `json:"message,omitempty"`
	Param         string `json:"param,omitempty"`
	ClientEventID string `json:"client_event_id,omitempty"`
}

// Encode marshals an event.
func Encode(e Event) []byte {
	b, _ := json.Marshal(e)
	return b
}

// Decode unmarshals an event.
func Decode(b []byte) (Event, error) {
	var e Event
	err := json.Unmarshal(b, &e)
	return e, err
}
