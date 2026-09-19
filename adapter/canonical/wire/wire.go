// Package wire defines the reference realtime protocol spoken by the
// in-repo mock target (testtarget) and consumed by adapter/canonical.
//
// It is deliberately close to the canonical model so the adapter is thin,
// but it is still a *wire* protocol: control and events are JSON text
// frames, audio is raw PCM16 binary frames. Nothing in core imports it.
package wire

import "encoding/json"

// Client -> server message types.
const (
	SessionStart   = "session.start"
	InputText      = "input.text"
	InputCommit    = "input.commit"
	ResponseCancel = "response.cancel"
	SessionClose   = "session.close"
)

// Server -> client message types.
const (
	SessionStarted = "session.started"
	Event          = "event"
	Transcript     = "transcript"
	AudioEnd       = "audio.end"
	Error          = "error"
)

// AudioFormat is negotiated at session start.
type AudioFormat struct {
	Codec      string `json:"codec"` // "pcm16"
	SampleRate int    `json:"sample_rate"`
	Channels   int    `json:"channels"`
}

// Message is the envelope for every text frame. Fields are populated per
// Type; unused ones are omitted.
type Message struct {
	Type string `json:"type"`

	// session.start / session.started
	Audio     *AudioFormat `json:"audio,omitempty"`
	SessionID string       `json:"session_id,omitempty"`

	// event
	Name       string         `json:"name,omitempty"`
	ID         string         `json:"id,omitempty"`
	Attributes map[string]any `json:"attributes,omitempty"`

	// input.text / transcript
	Text  string `json:"text,omitempty"`
	Final bool   `json:"final,omitempty"`

	// error
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Fatal   bool   `json:"fatal,omitempty"`
}

// Encode marshals a message.
func Encode(m Message) []byte {
	b, _ := json.Marshal(m)
	return b
}

// Decode unmarshals a message.
func Decode(b []byte) (Message, error) {
	var m Message
	err := json.Unmarshal(b, &m)
	return m, err
}
